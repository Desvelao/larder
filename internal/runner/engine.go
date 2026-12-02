// Package runner executes validated backup plans. It is the only privileged
// part of the system: the only one that mounts drives or runs rsync and dumps.
package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"server-backup/internal/docker"
	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

// Containers is the part of the Docker API the runner uses.
type Containers interface {
	Inspect(ctx context.Context, name string) (docker.Container, error)
	Exec(ctx context.Context, id string, argv, env []string, stdout io.Writer) error
	ExecAs(ctx context.Context, id, user string, argv, env []string, stdout io.Writer) error
	// Stop and Start serve the container hooks.
	Stop(ctx context.Context, id string, grace int) error
	Start(ctx context.Context, id string) error
	ExecInput(ctx context.Context, id string, argv, env []string, stdin io.Reader) error
	// Create, Remove and ListLabelled manage restore test containers.
	Create(ctx context.Context, spec docker.Spec) (string, error)
	Remove(ctx context.Context, id string) error
	ListLabelled(ctx context.Context, label string) ([]string, error)
	// List describes every container, for the health page.
	List(ctx context.Context) ([]docker.Summary, error)
}

// Config describes where the engine works.
type Config struct {
	DataDir string // sources must be under this folder or SourceDirs
	// SourceDirs are the other folders sources may come from (SOURCE_DIRS).
	SourceDirs []string
	ConfigDir  string // holds plans/, runs/ and trusted-devices.yaml
	// BWLimitKBps slows copies down; only used to watch progress in development.
	BWLimitKBps int
	// PollInterval is how often a run checks that its drive is still there.
	PollInterval time.Duration
	// RestoreDir is the only folder on the server that restores write to.
	RestoreDir string
	// RestoreOwner ("uid:gid") owns restored files; empty leaves the runner's.
	RestoreOwner string
	// ScratchTimeout bounds how long a test database may take to start.
	ScratchTimeout time.Duration
	// AutoPoll is how often plug-and-go looks for newly connected drives, and
	// AutoCooldown how soon it may start again for the same drive.
	AutoPoll     time.Duration
	AutoCooldown time.Duration
	// HookTimeout bounds one hook, and HookRetry is how long a restarted runner
	// keeps trying to reverse the hooks of an interrupted run.
	HookTimeout time.Duration
	HookRetry   time.Duration
	// DumpDir is where scheduled dumps are written, and SchedulePoll how often
	// the schedule is looked at.
	DumpDir      string
	SchedulePoll time.Duration
	// DockerSocket is told to custom step scripts.
	DockerSocket string
	// DumpTimeout bounds one scheduled dump, which holds the global lock.
	DumpTimeout time.Duration
	// StepTypesDir holds the custom step types. StepTypeOwners may own its
	// files besides root and the runner's user.
	StepTypesDir   string
	StepTypeOwners []int
	// EstimateTimeout bounds a custom step's estimate script, and ScriptGrace is
	// how long a stopped script has before it is killed.
	EstimateTimeout time.Duration
	ScriptGrace     time.Duration
	// HostServersFile lists the database servers on the host.
	HostServersFile string
	// Network overrides the check for a network, for tests.
	Network func() bool
}

// Engine owns the drives and runs one backup at a time.
type Engine struct {
	cfg    Config
	drives drive.Manager // unlocks stored-key drives when mounting
	// rawDrives is the backend itself.
	rawDrives drive.Manager
	docker    Containers
	trust     *trust.Store

	// driveMu serialises mount decisions and ejects.
	driveMu sync.Mutex
	ejected map[string]*ejection
	// syncFS flushes a file system; tests replace it.
	syncFS func(path string) error
	// use is read-locked by dry runs; eject takes it exclusively.
	use       sync.RWMutex
	estimates map[int]context.CancelFunc
	estimateN int

	mu      sync.Mutex
	active  *activeRun
	last    *runnerapi.Run
	ejectng bool
	job     *activeJob
	lastJob *runnerapi.Job
	closing bool // Shutdown has begun: nothing new starts
	// locks counts the holders of the global lock, for Shutdown to wait for.
	locks    sync.WaitGroup
	held     int // how many hold it now, guarded by mu
	healthMu sync.Mutex
	health   map[string]*healthEntry

	auto  autoWatch
	sched scheduler

	// recovered is closed once hooks left by a crash have been dealt with.
	recovered    chan struct{}
	stopRecovery context.CancelFunc
}

type ejection struct {
	info runnerapi.Ejected
	gone bool
}

// New prepares an engine and marks runs cut short by a restart.
func New(cfg Config, drives drive.Manager, containers Containers) (*Engine, error) {
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 500 * time.Millisecond
	}
	if cfg.RestoreDir == "" {
		cfg.RestoreDir = filepath.Join(cfg.DataDir, "restored")
	}
	if cfg.AutoPoll == 0 {
		cfg.AutoPoll = 2 * time.Second
	}
	if cfg.AutoCooldown == 0 {
		cfg.AutoCooldown = 5 * time.Minute
	}
	if cfg.ScratchTimeout == 0 {
		cfg.ScratchTimeout = 3 * time.Minute
	}
	if cfg.HookTimeout == 0 {
		cfg.HookTimeout = 3 * time.Minute
	}
	if cfg.HookRetry == 0 {
		cfg.HookRetry = 10 * time.Minute
	}
	if cfg.DumpDir == "" {
		cfg.DumpDir = filepath.Join(cfg.DataDir, "dumps")
	}
	if cfg.DumpTimeout == 0 {
		cfg.DumpTimeout = 6 * time.Hour
	}
	if cfg.SchedulePoll == 0 {
		cfg.SchedulePoll = 30 * time.Second
	}
	if cfg.StepTypesDir == "" {
		cfg.StepTypesDir = filepath.Join(cfg.ConfigDir, "step-types")
	}
	if cfg.EstimateTimeout == 0 {
		cfg.EstimateTimeout = 2 * time.Minute
	}
	if cfg.ScriptGrace == 0 {
		cfg.ScriptGrace = 10 * time.Second
	}
	if cfg.HostServersFile == "" {
		cfg.HostServersFile = plan.DefaultHostServersFile
	}
	if cfg.Network == nil {
		cfg.Network = hasNetwork
	}
	e := &Engine{
		health: map[string]*healthEntry{},
		syncFS: syncFilesystem,
		cfg:    cfg, drives: drives, docker: containers,
		trust:     trust.Open(filepath.Join(cfg.ConfigDir, "trusted-devices.yaml")),
		ejected:   map[string]*ejection{},
		estimates: map[int]context.CancelFunc{},
	}
	e.rawDrives, e.drives = drives, unlocking{drives, e}
	e.sched.ctx, e.sched.cancel = context.WithCancel(context.Background())
	if err := os.MkdirAll(e.runsDir(), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(e.jobsDir(), 0o755); err != nil {
		return nil, err
	}
	// Jobs first: recovering runs may keep the lock while it restores apps.
	if err := e.recoverJobs(); err != nil {
		return nil, err
	}
	return e, e.recoverRuns()
}

func (e *Engine) runsDir() string { return filepath.Join(e.cfg.ConfigDir, "runs") }

func apiErr(code, format string, args ...any) *runnerapi.Error {
	return &runnerapi.Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// env adapts the engine to plan.Env.
type env struct {
	ctx     context.Context
	e       *Engine
	trusted []trust.Drive
}

func (v env) DataDir() string      { return v.e.cfg.DataDir }
func (v env) SourceDirs() []string { return v.e.cfg.SourceDirs }

// sourceRoots are the folders plan sources may come from.
func (e *Engine) sourceRoots() []string {
	return append([]string{e.cfg.DataDir}, e.cfg.SourceDirs...)
}

func (v env) IsTrustedDrive(name string) bool {
	for _, d := range v.trusted {
		if d.Name == name {
			return true
		}
	}
	return false
}

// SecretDirs are folders no plan or dump may read.
func (v env) SecretDirs() []string { return []string{v.e.keysDir()} }

func (v env) ContainerProtected(name string) (bool, error) {
	ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
	defer cancel()
	c, err := v.e.docker.Inspect(ctx, name)
	if err != nil {
		return false, err
	}
	_, ok := c.Labels[plan.ProtectedLabel]
	return ok, nil
}

func (v env) ContainerExists(name string) (bool, error) {
	ctx, cancel := context.WithTimeout(v.ctx, 10*time.Second)
	defer cancel()
	_, err := v.e.docker.Inspect(ctx, name)
	if errors.Is(err, docker.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Render makes a plan from a template, checking each value against this
// machine, and validates the result. Nothing is saved.
func (e *Engine) Render(ctx context.Context, template []byte, values map[string]string) (runnerapi.RenderResult, error) {
	trusted, err := e.trust.List()
	if err != nil {
		return runnerapi.RenderResult{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	machine := env{ctx, e, trusted}
	out := runnerapi.RenderResult{Rendered: plan.Render(template, values, machine)}
	if out.YAML != "" {
		res := plan.Validate([]byte(out.YAML), machine)
		out.Validation = &res
	}
	return out, nil
}

// Validate checks a plan document against the current machine.
func (e *Engine) Validate(ctx context.Context, data []byte) (plan.Result, error) {
	trusted, err := e.trust.List()
	if err != nil {
		return plan.Result{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	return plan.Validate(data, env{ctx, e, trusted}), nil
}

// loadPlan reads the plan file itself; callers only ever name it.
func (e *Engine) loadPlan(ctx context.Context, id string) (plan.Result, error) {
	if !plan.IDPattern.MatchString(id) {
		return plan.Result{}, apiErr(runnerapi.CodeBadRequest, "invalid plan id")
	}
	f, err := os.Open(filepath.Join(e.cfg.ConfigDir, "plans", id+".yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return plan.Result{}, apiErr(runnerapi.CodeNotFound, "plan %q does not exist", id)
	}
	if err != nil {
		return plan.Result{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	defer f.Close()
	data, err := readLimited(f, plan.MaxSize+1)
	if err != nil {
		return plan.Result{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	return e.Validate(ctx, data)
}

// Status reports drives and the current run. Trusted drives are mounted so
// their free space can be shown; unknown drives are never mounted.
func (e *Engine) Status(ctx context.Context) runnerapi.Status {
	s := runnerapi.Status{Drives: []runnerapi.DriveState{}, Trusted: []runnerapi.TrustedState{},
		Ejected: []runnerapi.Ejected{}, Errors: []string{}, DataDir: e.cfg.DataDir,
		SourceDirs: append([]string{}, e.cfg.SourceDirs...)}
	trusted, err := e.trust.List()
	if err != nil {
		s.Errors = append(s.Errors, err.Error())
	}
	e.driveStatus(ctx, &s, trusted)
	// Nothing below needs the drives, and Docker may be slow to answer.
	s.Run = e.currentRun()
	s.Job = e.currentJob()
	s.Auto = e.autoStates()
	s.Dumps = []runnerapi.DumpState{}
	if d, err := e.Dumps(ctx); err == nil {
		s.Dumps = d.Dumps
		if len(d.Errors) > 0 {
			s.DumpsError = d.Errors[0].Message
		}
	}
	return s
}

// cloneErrors explains drives left out because they share a UUID.
func cloneErrors(clones []drive.Drive) []string {
	labels := map[string][]string{}
	var uuids []string
	for _, d := range clones {
		if labels[d.UUID] == nil {
			uuids = append(uuids, d.UUID)
		}
		label := d.Label
		if label == "" {
			label = "no label"
		}
		labels[d.UUID] = append(labels[d.UUID], label)
	}
	var out []string
	for _, u := range uuids {
		out = append(out, fmt.Sprintf("%d connected drives (%s) have the same identity %s: one is probably a copy of the other, so neither is used. Unplug one.",
			len(labels[u]), strings.Join(labels[u], ", "), u))
	}
	return out
}

// driveStatus fills in the connected, ejected and trusted drives.
func (e *Engine) driveStatus(ctx context.Context, s *runnerapi.Status, trusted []trust.Drive) {
	e.driveMu.Lock()
	defer e.driveMu.Unlock()
	list, err := e.drives.List(ctx)
	if err != nil {
		s.Errors = append(s.Errors, err.Error())
	}
	if clones, err := e.drives.Clones(ctx); err == nil {
		s.Errors = append(s.Errors, cloneErrors(clones)...)
	}
	present := map[string]bool{}
	for _, d := range list {
		present[d.UUID] = true
	}
	if err == nil {
		e.noteConnected(present)
	}
	for _, d := range list {
		st := runnerapi.DriveState{Drive: d, TrustedName: nameOf(trusted, d.UUID)}
		_, stored := e.readKey(d.UUID)
		if st.TrustedName != "" && e.ejected[d.UUID] == nil && (!d.Locked || stored) {
			m, err := e.drives.Mount(ctx, d.UUID)
			if err == nil {
				st.Drive = m
				st.Total, st.Free, err = e.drives.Usage(ctx, m)
			}
			if err != nil {
				st.Error = err.Error()
			}
		}
		if e.ejected[d.UUID] == nil {
			st.Health = e.cachedHealth(d)
			s.Drives = append(s.Drives, st)
		}
	}
	for _, ej := range e.ejected {
		s.Ejected = append(s.Ejected, ej.info)
	}
	if err == nil {
		e.forgetHealth(present)
	}
	sort.Slice(s.Ejected, func(i, j int) bool { return s.Ejected[i].At.After(s.Ejected[j].At) })
	for _, t := range trusted {
		s.Trusted = append(s.Trusted, runnerapi.TrustedState{Drive: t, Connected: present[t.UUID] && e.ejected[t.UUID] == nil})
	}
}

// noteConnected follows ejected drives: one that has disappeared and is back
// was plugged in again and may be used. Callers hold e.driveMu.
func (e *Engine) noteConnected(present map[string]bool) {
	for uuid, ej := range e.ejected {
		switch {
		case !present[uuid]:
			ej.gone = true
		case ej.gone:
			delete(e.ejected, uuid)
		}
	}
}

func nameOf(list []trust.Drive, uuid string) string {
	for _, d := range list {
		if d.UUID == uuid {
			return d.Name
		}
	}
	return ""
}

// Trust adds a connected drive to the trusted list. Nothing is written to it.
// A drive that reports it is failing is only trusted if acceptRisk is set.
func (e *Engine) Trust(ctx context.Context, uuid, name string, acceptRisk bool) error {
	d, err := drive.Find(ctx, e.drives, uuid)
	if err != nil {
		return apiErr(runnerapi.CodeNoDrive, "%v", err)
	}
	e.mu.Lock()
	changing := e.ejectng
	e.mu.Unlock()
	if changing {
		return apiErr(runnerapi.CodeBusy, "wait until the drive being ejected or formatted is done")
	}
	if d.Encrypted {
		return apiErr(runnerapi.CodeBadRequest, "this drive is encrypted; trust it with its recovery key")
	}
	if h := e.readHealth(ctx, d); h.Status == drive.HealthFailing && !acceptRisk {
		return apiErr(runnerapi.CodeDriveFailing, "this drive may be failing: %s. Use another drive, or confirm that you accept the risk", strings.Join(h.Reasons, "; "))
	}
	err = e.trust.Add(trust.Drive{
		Name: name, UUID: d.UUID, Label: d.Label, Size: d.Size, Filesystem: d.Filesystem,
		Added: time.Now().Format("2006-01-02"),
	})
	if err != nil {
		return apiErr(runnerapi.CodeBadRequest, "%v", err)
	}
	return nil
}

// SetDrive records where a trusted drive is and when to remind about it.
func (e *Engine) SetDrive(r runnerapi.DriveSettings) error {
	if err := e.trust.Settings(r.Name, r.Location, r.RemindAfterDays, time.Now().Format("2006-01-02")); err != nil {
		return apiErr(runnerapi.CodeBadRequest, "%v", err)
	}
	return nil
}

// RemoveDrive forgets a trusted drive without touching its files.
// A stored key goes with the entry: the recovery key still opens the drive.
func (e *Engine) RemoveDrive(name string) error {
	return e.changeTrust(func() error {
		list, err := e.trust.List()
		if err != nil {
			return err
		}
		if err := e.trust.Remove(name); err != nil {
			return err
		}
		for _, d := range list {
			if d.Name == name {
				return e.removeKey(d.UUID)
			}
		}
		return nil
	})
}

// RenameDrive changes a trusted drive's name.
func (e *Engine) RenameDrive(old, name string) error {
	return e.changeTrust(func() error { return e.trust.Rename(old, name) })
}

func (e *Engine) changeTrust(fn func() error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy() {
		return apiErr(runnerapi.CodeBusy, "wait until the running backup or restore has finished")
	}
	if err := fn(); err != nil {
		return apiErr(runnerapi.CodeBadRequest, "%v", err)
	}
	return nil
}

// Eject flushes, unmounts and powers off a drive.
func (e *Engine) Eject(ctx context.Context, uuid string) error {
	e.mu.Lock()
	if e.busy() || e.ejectng {
		e.mu.Unlock()
		return apiErr(runnerapi.CodeBusy, "a drive cannot be ejected while a backup or restore is running")
	}
	e.ejectng = true
	for _, cancel := range e.estimates {
		cancel()
	}
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.ejectng = false
		e.mu.Unlock()
	}()
	e.use.Lock()
	defer e.use.Unlock()

	e.driveMu.Lock()
	defer e.driveMu.Unlock()
	d, err := drive.Find(ctx, e.drives, uuid)
	if err != nil {
		return apiErr(runnerapi.CodeNoDrive, "%v", err)
	}
	trusted, _ := e.trust.List()
	if err := e.drives.Eject(ctx, uuid); err != nil {
		return apiErr(runnerapi.CodeInternal, "%v", err)
	}
	e.ejected[uuid] = &ejection{info: runnerapi.Ejected{UUID: uuid, Label: d.Label, Name: nameOf(trusted, uuid), At: time.Now()}}
	return nil
}

// selectDrive picks the connected drive a plan may write to.
func (e *Engine) selectDrive(ctx context.Context, p *plan.Plan, wanted string) (trust.Drive, error) {
	trusted, err := e.trust.List()
	if err != nil {
		return trust.Drive{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	list, err := e.drives.List(ctx)
	if err != nil {
		return trust.Drive{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	connected := map[string]bool{}
	for _, d := range list {
		connected[d.UUID] = true
	}
	e.driveMu.Lock()
	for uuid, ej := range e.ejected {
		if !ej.gone && connected[uuid] {
			delete(connected, uuid)
		}
	}
	e.driveMu.Unlock()
	for _, name := range p.Target.TrustedDrives {
		if wanted != "" && name != wanted {
			continue
		}
		for _, t := range trusted {
			if t.Name == name && connected[t.UUID] {
				return t, nil
			}
		}
	}
	var others []string
	unknown := false
	for uuid := range connected {
		if n := nameOf(trusted, uuid); n != "" {
			others = append(others, n)
		} else {
			unknown = true
		}
	}
	sort.Strings(others)
	want := strings.Join(p.Target.TrustedDrives, ", ")
	switch {
	case len(others) > 0:
		return trust.Drive{}, apiErr(runnerapi.CodeDriveNotInPlan, "connected drive %s is not the one requested; this plan writes to %s", strings.Join(others, ", "), want)
	case unknown:
		return trust.Drive{}, apiErr(runnerapi.CodeUntrustedDrive, "the connected drive is not trusted; nothing was written to it")
	}
	if clones, err := e.drives.Clones(ctx); err == nil {
		for _, c := range clones {
			if n := nameOf(trusted, c.UUID); n != "" && slices.Contains(p.Target.TrustedDrives, n) {
				return trust.Drive{}, apiErr(runnerapi.CodeNoDrive, "drive %s: %v", n, drive.ErrClone)
			}
		}
	}
	return trust.Drive{}, apiErr(runnerapi.CodeNoDrive, "no backup drive is connected; plug in %s", want)
}

var errShuttingDown = &runnerapi.Error{Code: runnerapi.CodeBusy, Message: "the runner is shutting down"}

// globalLock is held by whatever may write to a drive or a dump.
type globalLock struct {
	release func()
}

func (l *globalLock) Close() { l.release() }

// occupied reports whether something holds the global lock.
func (e *Engine) occupied() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.held > 0 || e.busy() || e.ejectng
}

// lockFile takes the global lock. The file lock keeps a second runner process
// from backing up at the same time.
func (e *Engine) lockFile() (*globalLock, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return nil, errShuttingDown
	}
	f, err := os.OpenFile(filepath.Join(e.runsDir(), ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, apiErr(runnerapi.CodeBusy, "a backup, restore or database dump is already running")
	}
	e.locks.Add(1)
	e.held++
	return &globalLock{sync.OnceFunc(func() {
		e.mu.Lock()
		f.Close()
		e.held--
		e.mu.Unlock()
		e.locks.Done()
	})}, nil
}
