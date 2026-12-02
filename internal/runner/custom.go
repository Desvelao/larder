package runner

// Custom steps run the scripts of a step type installed on the server. A script
// gets its input through environment variables only, never on a command line,
// and reports back with "::name value" lines on standard output.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

// undoCustom is the Undo type of a custom action.
const undoCustom = "custom_undo"

const (
	maxScriptLine  = 4 << 10 // longer output lines are cut
	maxScriptLines = 2000    // lines one script may add to the log
	maxErrorLines  = 3       // lines of stderr quoted in the error
)

// scriptReport is what a script said about its work.
type scriptReport struct {
	bytes          uint64
	added, updated int
	detail, note   string
}

// script describes one execution.
type script struct {
	def  *plan.StepType
	file string
	env  []string
	logf func(string)
	// progress and current may be nil.
	progress func(uint64)
	current  func(string)
}

// scriptEnv is the whole environment of a script, apart from HOME.
func (e *Engine) scriptEnv(step string, params map[string]string, extra ...string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"), "TZ=" + os.Getenv("TZ"), "LANG=C.UTF-8",
		"SB_DATA_DIR=" + e.cfg.DataDir, "SB_SOURCE_DIRS=" + strings.Join(e.cfg.SourceDirs, ","),
		"SB_STEP=" + step,
	}
	if e.cfg.DockerSocket != "" {
		env = append(env, "DOCKER_SOCKET="+e.cfg.DockerSocket)
	}
	for name, value := range params {
		env = append(env, "SB_PARAM_"+strings.ToUpper(name)+"="+value)
	}
	return append(env, extra...)
}

// runScript executes a script in its own process group and makes sure nothing
// of it is left running afterwards.
func (e *Engine) runScript(ctx context.Context, s script) (scriptReport, error) {
	var report scriptReport
	home, err := os.MkdirTemp("", "sb-script-")
	if err != nil {
		return report, err
	}
	defer os.RemoveAll(home)

	limited := ctx
	if s.def.Timeout > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, s.def.Timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(limited, filepath.Join(s.def.Dir, s.file))
	cmd.Dir = s.def.Dir
	cmd.Env = append(s.env, "HOME="+home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = e.cfg.ScriptGrace

	var mu sync.Mutex // stdout and stderr arrive at the same time
	var lines int
	var errLines []string
	logLine := func(line string) {
		switch lines++; {
		case lines <= maxScriptLines:
			s.logf(line)
		case lines == maxScriptLines+1:
			s.logf("further output of the script is not logged")
		}
	}
	stdout := &boundedLines{fn: func(line string) {
		mu.Lock()
		defer mu.Unlock()
		if !report.read(line, s) {
			logLine(line)
		}
	}}
	stderr := &boundedLines{fn: func(line string) {
		mu.Lock()
		defer mu.Unlock()
		if errLines = append(errLines, line); len(errLines) > maxErrorLines {
			errLines = errLines[1:]
		}
		logLine(line)
	}}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Start(); err != nil {
		return report, fmt.Errorf("cannot start %s: %w", s.file, err)
	}
	err = cmd.Wait()
	// Children that ignored the signal, or were left in the background.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	stdout.flush()
	stderr.flush()
	switch {
	case ctx.Err() != nil:
		return report, ctx.Err()
	case limited.Err() != nil:
		return report, fmt.Errorf("%s did not finish within %s", s.file, s.def.Timeout)
	case errors.Is(err, exec.ErrWaitDelay):
		// It succeeded but left something holding its output open.
		return report, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		msg := fmt.Sprintf("%s failed (%v)", s.file, exit)
		if len(errLines) > 0 {
			msg += ": " + strings.Join(errLines, "; ")
		}
		return report, errors.New(msg)
	}
	return report, err
}

// read takes a "::name value" line and reports whether it was one.
func (r *scriptReport) read(line string, s script) bool {
	rest, ok := strings.CutPrefix(line, "::")
	if !ok {
		return false
	}
	name, value, _ := strings.Cut(rest, " ")
	value = strings.TrimSpace(value)
	n, err := strconv.ParseUint(value, 10, 62)
	number := err == nil
	switch {
	case name == "progress" && number:
		if s.progress != nil {
			s.progress(n)
		}
	case name == "file":
		if s.current != nil {
			s.current(value)
		}
	case name == "bytes" && number:
		r.bytes = n
	case name == "added" && number && n < 1<<31:
		r.added = int(n)
	case name == "updated" && number && n < 1<<31:
		r.updated = int(n)
	case name == "detail":
		r.detail = value
	case name == "note":
		r.note = value
	default:
		return false
	}
	return true
}

// boundedLines splits output into lines without ever holding a long one.
type boundedLines struct {
	buf []byte
	cut bool // the rest of the current line is being dropped
	fn  func(string)
}

func (w *boundedLines) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		part, rest, ended := bytes.Cut(p, []byte{'\n'})
		p = rest
		if !w.cut {
			room := maxScriptLine - len(w.buf)
			w.buf = append(w.buf, part[:min(room, len(part))]...)
			if len(part) > room {
				w.flush()
				w.cut = true
			}
		}
		if ended {
			if !w.cut {
				w.fn(strings.TrimSuffix(string(w.buf), "\r"))
				w.buf = w.buf[:0]
			}
			w.cut = false
		}
	}
	return n, nil
}

// flush passes on a line that did not end.
func (w *boundedLines) flush() {
	if len(w.buf) > 0 {
		w.fn(string(w.buf))
		w.buf = w.buf[:0]
	}
}

func (e *Engine) stateDir() string { return filepath.Join(e.cfg.ConfigDir, "step-state") }

// removeState drops a run's script state once nothing is left to undo.
func (e *Engine) removeState(r *runnerapi.Run) {
	if r == nil || !runIDPattern.MatchString(r.ID) {
		return
	}
	for _, u := range r.PendingUndo {
		if u.Type == undoCustom {
			return
		}
	}
	_ = os.RemoveAll(filepath.Join(e.stateDir(), r.ID))
}

func (e *Engine) customStep(ctx context.Context, a *activeRun, p *plan.Plan, i int, s plan.Step, d drive.Drive, dumps *[]artifact) (stepResult, error) {
	var res stepResult
	prefix := fmt.Sprintf("[%d/%d]", i+1, len(p.Steps))
	if s.Def == nil {
		return res, fmt.Errorf("step type %q is not loaded", s.Type)
	}
	e.mu.Lock()
	runID := a.run.ID
	e.mu.Unlock()
	state := filepath.Join(runID, strconv.Itoa(i+1))
	if err := os.MkdirAll(filepath.Join(e.stateDir(), state), 0o700); err != nil {
		return res, err
	}
	env := func(extra ...string) []string {
		return e.scriptEnv(s.Name, s.Params, append(extra, "SB_RUN_ID="+runID, "SB_STATE_DIR="+filepath.Join(e.stateDir(), state))...)
	}
	job := script{
		def: s.Def, file: s.Def.Run,
		logf:     func(m string) { a.logf("%s %s", prefix, m) },
		progress: func(n uint64) { e.progress(a, i, n) },
		current:  func(f string) { e.update(a, func(r *runnerapi.Run) { r.CurrentFile = f }) },
	}

	if s.Kind == plan.KindAction {
		a.logf("%s %s", prefix, s.Type)
		if s.Def.HasUndo {
			params, err := json.Marshal(s.Params)
			if err != nil {
				return res, err
			}
			// Recorded first, so a script that fails half way is undone too.
			u := runnerapi.Undo{Type: undoCustom, StepType: s.Def.ID, Step: s.Name, Params: string(params), State: state}
			if err := e.addUndo(a, u); err != nil {
				return res, err
			}
		}
		job.env = env()
		if job.def.Timeout == 0 {
			def := *job.def
			def.Timeout = e.cfg.HookTimeout
			job.def = &def
		}
		report, err := e.runScript(ctx, job)
		res.detail = report.detail
		if res.detail == "" {
			res.detail = "done"
		}
		return res, err
	}

	dir, _, err := driveDir(d.MountPoint, true, copyDest(p, s)...)
	if err != nil {
		return res, err
	}
	rel := strings.TrimPrefix(dir, d.MountPoint+"/")
	a.logf("%s %s → %s/", prefix, s.Type, rel)

	if s.Kind == plan.KindFolder {
		job.env = env("SB_DEST=" + dir)
		report, err := e.runScript(ctx, job)
		if serr := e.flush(dir); err == nil {
			err = serr
		}
		res.added, res.updated, res.bytes, res.detail = report.added, report.updated, report.bytes, report.detail
		if res.detail == "" {
			res.detail = fmt.Sprintf("%d added, %d updated, %s", res.added, res.updated, FormatBytes(res.bytes))
		}
		return res, err
	}

	base, ext := plan.ArtifactName(s)
	reportUnfinished(dir, base, ext, func(f string, args ...any) { a.logf(prefix+" "+f, args...) })
	var report scriptReport
	art, err := newArtifact(ctx, dir, base, ext, func(tmp string) error {
		job.env = env("SB_OUTPUT=" + tmp)
		var err error
		if report, err = e.runScript(ctx, job); err != nil {
			return err
		}
		info, err := os.Lstat(tmp)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return errors.New("the script did not write a file to $SB_OUTPUT")
		}
		f, err := os.Open(tmp)
		if err != nil {
			return err
		}
		defer f.Close()
		return f.Sync()
	})
	if err != nil {
		return res, err
	}
	art.step = i
	*dumps = append(*dumps, art)
	res.added, res.bytes = 1, art.size
	res.detail = fmt.Sprintf("%s, %s", filepath.Base(art.path), FormatBytes(art.size))
	if report.detail != "" {
		res.detail += ", " + report.detail
	}
	return res, nil
}

// estimateCustom asks a step type's estimate script what a run would do.
func (e *Engine) estimateCustom(ctx context.Context, est *runnerapi.StepEstimate, s plan.Step, dir string, exists bool) error {
	if s.Def == nil {
		return fmt.Errorf("step type %q is not loaded", s.Type)
	}
	if s.Kind == plan.KindFile {
		est.Files, est.Added = 1, 1
	}
	if s.Def.Estimate == "" {
		if s.Kind == plan.KindFile && exists {
			base, ext := plan.ArtifactName(s)
			if size, ok := previousArtifact(dir, base, ext); ok {
				est.Bytes = size + size/5
				return nil
			}
		}
		est.Note = "size unknown: this step type cannot estimate it"
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, e.cfg.EstimateTimeout)
	defer cancel()
	report, err := e.runScript(ctx, script{
		def: s.Def, file: s.Def.Estimate, logf: func(string) {},
		env: e.scriptEnv(s.Name, s.Params, "SB_DEST="+dir, "SB_DRY_RUN=1"),
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s did not finish within %s", s.Def.Estimate, e.cfg.EstimateTimeout.Round(time.Second))
	}
	if err != nil {
		return err
	}
	est.Bytes, est.Note = report.bytes, report.note
	if s.Kind == plan.KindFolder {
		est.Added, est.Updated = report.added, report.updated
		est.Files = est.Added + est.Updated
		est.Truncated = est.Files > 0 // scripts report counts, not paths
	}
	return nil
}

// reverseCustom runs the undo script of an action, as installed now.
func (e *Engine) reverseCustom(ctx context.Context, u runnerapi.Undo, logf func(string, ...any)) error {
	def, err := e.stepTypes().Load(u.StepType)
	if err == nil && def.Undo == "" {
		err = errors.New("it has no undo script any more")
	}
	var params map[string]string
	if err == nil {
		err = json.Unmarshal([]byte(u.Params), &params)
	}
	if err == nil && !filepath.IsLocal(u.State) {
		err = errors.New("its recorded state folder is invalid")
	}
	if err == nil {
		state := filepath.Join(e.stateDir(), u.State)
		if err = os.MkdirAll(state, 0o700); err == nil {
			runID, _, _ := strings.Cut(u.State, string(filepath.Separator))
			// The caller's deadline bounds an undo, whatever the type says.
			undo := *def
			undo.Timeout = 0
			_, err = e.runScript(ctx, script{
				def: &undo, file: undo.Undo,
				env:  e.scriptEnv(u.Step, params, "SB_RUN_ID="+runID, "SB_STATE_DIR="+state),
				logf: func(m string) { logf("undo of %q: %s", u.Step, m) },
			})
		}
	}
	if err != nil {
		return fmt.Errorf("cannot undo step %q (%s%s): %w", u.Step, plan.CustomPrefix, u.StepType, err)
	}
	return nil
}

func (e *Engine) stepTypes() plan.StepTypes {
	return plan.StepTypes{Dir: e.cfg.StepTypesDir, Owners: e.cfg.StepTypeOwners}
}

// StepTypes lists the installed custom step types.
func (e *Engine) StepTypes() runnerapi.StepTypes {
	types, problems := e.stepTypes().List()
	return runnerapi.StepTypes{Types: types, Errors: problems, Network: e.cfg.Network(), Dir: e.cfg.StepTypesDir}
}

// hasNetwork reports whether any interface besides loopback is up.
func hasNetwork() bool {
	list, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, i := range list {
		if i.Flags&net.FlagLoopback == 0 && i.Flags&net.FlagUp != 0 {
			return true
		}
	}
	return false
}

func (v env) StepType(id string) (*plan.StepType, error) { return v.e.stepTypes().Load(id) }

func (v env) HasNetwork() bool { return v.e.cfg.Network() }
