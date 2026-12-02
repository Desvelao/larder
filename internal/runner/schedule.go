package runner

// Scheduled database dumps to the server's own disk. They use the same code as the
// dump steps of a plan, and the same global lock, so they never overlap a
// backup. Ejecting a drive stays possible meanwhile: no drive is involved.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

const dumpLogLines = 50

type scheduler struct {
	mu      sync.Mutex // guards the state files and running
	running string
	stop    context.CancelCauseFunc // cancels the running dump
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// dumpRecord is what is kept about one scheduled dump.
type dumpRecord struct {
	// Since is when the dump was first scheduled: nothing before it was missed.
	Since       time.Time  `json:"since"`
	LastRun     *time.Time `json:"lastRun,omitempty"`
	LastSuccess *time.Time `json:"lastSuccess,omitempty"`
	Status      string     `json:"status,omitempty"`
	Error       string     `json:"error,omitempty"`
	File        string     `json:"file,omitempty"`
	Size        uint64     `json:"size,omitempty"`
	Log         []string   `json:"log,omitempty"`
}

func (e *Engine) dumpsFile() string {
	return filepath.Join(e.cfg.ConfigDir, "schedules", "dumps.yaml")
}

func (e *Engine) dumpRecordFile(name string) string {
	return filepath.Join(e.cfg.ConfigDir, "dumpstate", name+".json")
}

// slot is the latest time at or before now at which d was to run, and the
// first one after it. Dates are stepped by calendar, so clock changes keep the
// time of day.
func slot(d plan.ScheduledDump, now time.Time) (previous, next time.Time) {
	hour, _ := strconv.Atoi(d.At[:2])
	minute, _ := strconv.Atoi(d.At[3:])
	at := func(days int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+days, hour, minute, 0, 0, now.Location())
	}
	period := 1
	offset := 0
	if i := slices.Index(plan.Weekdays, d.Every); i >= 0 {
		period = 7
		offset = -((int(now.Weekday()) - i + 7) % 7)
	}
	if at(offset).After(now) {
		offset -= period
	}
	return at(offset), at(offset + period)
}

// readDumps returns the schedule. A missing file schedules nothing.
func (e *Engine) readDumps() ([]byte, error) {
	f, err := os.Open(e.dumpsFile())
	if isMissing(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimited(f, plan.MaxSize+1)
}

// ValidateDumps checks a dumps file against this machine.
func (e *Engine) ValidateDumps(ctx context.Context, data []byte) (plan.DumpsResult, error) {
	trusted, err := e.trust.List()
	if err != nil {
		return plan.DumpsResult{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	return plan.ParseDumps(data, env{ctx, e, trusted}), nil
}

// scheduled loads the dumps that can run, and why any others cannot.
func (e *Engine) scheduled(ctx context.Context) (plan.DumpsResult, error) {
	data, err := e.readDumps()
	if err != nil {
		return plan.DumpsResult{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	return e.ValidateDumps(ctx, data)
}

// record reads the state of one dump. Callers hold e.sched.mu.
func (e *Engine) record(name string) dumpRecord {
	var r dumpRecord
	if data, err := os.ReadFile(e.dumpRecordFile(name)); err == nil {
		_ = json.Unmarshal(data, &r)
	}
	return r
}

func (e *Engine) saveRecord(name string, r dumpRecord) {
	path := e.dumpRecordFile(name)
	data, err := json.MarshalIndent(r, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = trust.WriteFileAtomic(path, data, 0o644)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot save the state of dump %s: %v\n", name, err)
	}
}

// Dumps reports every scheduled dump.
func (e *Engine) Dumps(ctx context.Context) (runnerapi.Dumps, error) {
	res, err := e.scheduled(ctx)
	if err != nil {
		return runnerapi.Dumps{}, err
	}
	out := runnerapi.Dumps{Dumps: []runnerapi.DumpState{}, Errors: res.Errors}
	now := time.Now()
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	for _, d := range res.Dumps {
		r := e.record(d.Name)
		_, next := slot(d, now)
		s := runnerapi.DumpState{ScheduledDump: d, Status: r.Status, LastRun: r.LastRun, LastSuccess: r.LastSuccess,
			NextRun: next, Error: r.Error, File: r.File, Size: r.Size, Log: r.Log, Since: r.Since}
		if r.Status == runnerapi.StatusRunning && e.sched.running != d.Name {
			s.Status, s.Error = runnerapi.StatusFailed, "The runner restarted during this dump."
		}
		out.Dumps = append(out.Dumps, s)
	}
	return out, nil
}

// scheduleTick starts the first dump that is due, if nothing else is running.
// One that was missed while the server was off is due once.
func (e *Engine) scheduleTick(ctx context.Context, now time.Time) {
	res, err := e.scheduled(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "scheduled dumps: %v\n", err)
		return
	}
	for _, d := range res.Dumps {
		e.sched.mu.Lock()
		r := e.record(d.Name)
		if r.Since.IsZero() {
			r.Since = now
			e.saveRecord(d.Name, r)
		}
		e.sched.mu.Unlock()
		previous, _ := slot(d, now)
		if !r.Since.Before(previous) || r.LastRun != nil && !r.LastRun.Before(previous) {
			continue
		}
		// If something else holds the lock, the dump stays due.
		if err := e.startDump(d, now); err != nil {
			return
		}
	}
}

// RunDump starts a scheduled dump now.
func (e *Engine) RunDump(ctx context.Context, name string) error {
	res, err := e.scheduled(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(res.Dumps, func(d plan.ScheduledDump) bool { return d.Name == name })
	if i < 0 {
		return apiErr(runnerapi.CodeNotFound, "there is no valid scheduled dump named %q", name)
	}
	return e.startDump(res.Dumps[i], time.Now())
}

func (e *Engine) startDump(d plan.ScheduledDump, now time.Time) error {
	lock, err := e.lockFile()
	if err != nil {
		return err
	}
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	if e.sched.ctx.Err() != nil {
		lock.Close()
		return apiErr(runnerapi.CodeBusy, "the runner is shutting down")
	}
	r := e.record(d.Name)
	if r.Since.IsZero() {
		r.Since = now
	}
	r.LastRun, r.Status, r.Error, r.Log = &now, runnerapi.StatusRunning, "", nil
	e.saveRecord(d.Name, r)
	e.sched.running = d.Name
	stoppable, stop := context.WithCancelCause(e.sched.ctx)
	e.sched.stop = stop
	e.sched.wg.Add(1)
	go func() {
		defer e.sched.wg.Done()
		defer lock.Close()
		logf := func(format string, args ...any) {
			r.Log = append(r.Log, time.Now().Format("15:04:05")+"  "+strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " "))
			if len(r.Log) > dumpLogLines {
				r.Log = r.Log[len(r.Log)-dumpLogLines:]
			}
		}
		defer stop(nil)
		ctx, cancel := context.WithTimeout(stoppable, e.cfg.DumpTimeout)
		defer cancel()
		art, err := e.dump(ctx, d, logf)
		if err != nil {
			switch {
			case errors.Is(context.Cause(ctx), errStopped):
				err = errStopped
			case e.sched.ctx.Err() != nil:
				err = errors.New("stopped: the runner is shutting down")
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				err = fmt.Errorf("stopped: the dump did not finish within %s", e.cfg.DumpTimeout)
			}
		}
		e.sched.mu.Lock()
		defer e.sched.mu.Unlock()
		if err != nil {
			logf("FAILED: %v", err)
			r.Status, r.Error = runnerapi.StatusFailed, err.Error()
		} else {
			end := time.Now()
			r.Status, r.LastSuccess, r.File, r.Size = runnerapi.StatusCompleted, &end, art.path, art.size
		}
		e.saveRecord(d.Name, r)
		e.sched.running, e.sched.stop = "", nil
	}()
	return nil
}

// restrict hands a dump to the user who manages the server, readable by their
// group only: dumps hold everything the database does.
func (e *Engine) restrict(path string, mode os.FileMode) error {
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return e.own(path)
}

// dump writes one dump to DumpDir/<name>/ and then prunes older ones.
func (e *Engine) dump(ctx context.Context, d plan.ScheduledDump, logf func(string, ...any)) (artifact, error) {
	var none artifact
	if err := os.MkdirAll(e.cfg.DumpDir, 0o750); err != nil {
		return none, err
	}
	if err := e.restrict(e.cfg.DumpDir, 0o750); err != nil {
		return none, err
	}
	dir, _, err := driveDir(e.cfg.DumpDir, true, d.Name)
	if err != nil {
		return none, err
	}
	if err := e.restrict(dir, 0o750); err != nil {
		return none, err
	}
	s := d.Step()
	base, ext := plan.ArtifactName(s)
	reportUnfinished(dir, base, ext, logf)
	if size, ok := previousArtifact(dir, base, ext); ok {
		free, err := freeSpace(dir)
		if err != nil {
			return none, err
		}
		if free < size+size/5 {
			return none, fmt.Errorf("not enough space on the server: about %s needed, %s free", FormatBytes(size+size/5), FormatBytes(free))
		}
	}
	var art artifact
	if d.Type == plan.TypeSQLiteSnapshot {
		logf("snapshot of %s", d.Source)
		source, rerr := plan.ResolveSourceIn(e.sourceRoots(), d.Source, true)
		if rerr != nil {
			return none, rerr
		}
		art, err = sqliteSnapshot(ctx, source, dir, func(uint64) {})
	} else {
		logf("%s of %s from %s", d.Type, d.Database, dumpOrigin(d.Step()))
		art, err = e.databaseDump(ctx, s, dir, func(uint64) {})
	}
	if err != nil {
		return none, err
	}
	for _, f := range []string{art.path, art.path + ".sha256"} {
		if err := e.restrict(f, 0o640); err != nil {
			return none, err
		}
	}
	logf("wrote %s (%s)", filepath.Base(art.path), FormatBytes(art.size))
	if d.Retention != nil {
		if _, err := pruneDir(ctx, dir, s, filepath.Base(art.path), func(name string) { logf("removed old dump %s", name) }); err != nil {
			return art, fmt.Errorf("the dump was made, but old ones could not be pruned: %w", err)
		}
	}
	return art, nil
}

// Schedule starts running dumps when they are due.
func (e *Engine) Schedule() {
	e.sched.wg.Add(1)
	go func() {
		defer e.sched.wg.Done()
		t := time.NewTicker(e.cfg.SchedulePoll)
		defer t.Stop()
		for {
			e.scheduleTick(e.sched.ctx, time.Now())
			select {
			case <-e.sched.ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// stopDump cancels the running scheduled dump, reporting whether there was one.
func (e *Engine) stopDump() bool {
	e.sched.mu.Lock()
	defer e.sched.mu.Unlock()
	if e.sched.stop == nil {
		return false
	}
	e.sched.stop(errStopped)
	return true
}

func (e *Engine) stopSchedule() {
	e.sched.mu.Lock()
	e.sched.cancel()
	e.sched.mu.Unlock()
	e.sched.wg.Wait()
}
