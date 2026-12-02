package runner

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

var (
	runIDPattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{6}$`)

	errStopped   = errors.New("stopped by the user")
	errUnplugged = errors.New("the drive was unplugged")
	errShutdown  = errors.New("the runner is shutting down")
)

type activeRun struct {
	run    *runnerapi.Run // guarded by Engine.mu
	cancel context.CancelCauseFunc
	done   chan struct{}
	log    *os.File

	// progress bookkeeping, guarded by Engine.mu
	weights     []float64
	stepBytes   uint64 // estimate of the current step
	baseBytes   uint64 // bytes of finished steps
	sampleAt    time.Time
	sampleBytes uint64
}

func snapshot(r *runnerapi.Run) *runnerapi.Run {
	c := *r
	c.Steps = slices.Clone(r.Steps)
	c.Warnings = slices.Clone(r.Warnings)
	c.PendingUndo = slices.Clone(r.PendingUndo)
	return &c
}

// currentRun returns a copy of the active run, or the last finished one.
func (e *Engine) currentRun() *runnerapi.Run {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active != nil {
		return snapshot(e.active.run)
	}
	if e.last != nil {
		return snapshot(e.last)
	}
	return nil
}

func (a *activeRun) logf(format string, args ...any) {
	msg := strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " ")
	fmt.Fprintf(a.log, "%s  %s\n", time.Now().Format("15:04:05"), msg)
}

// newID names a run or job: sortable by time, with a random tail.
func newID(now time.Time) (string, error) {
	var random [3]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return now.Format("20060102-150405") + "-" + fmt.Sprintf("%x", random), nil
}

// Start validates the plan, picks the drive and begins a run in the background.
func (e *Engine) Start(ctx context.Context, req runnerapi.PlanRequest) (*runnerapi.Run, error) {
	run, _, err := e.start(ctx, req, "")
	return run, err
}

// start begins a run and also returns a channel closed when it has finished.
func (e *Engine) start(ctx context.Context, req runnerapi.PlanRequest, trigger string) (*runnerapi.Run, <-chan struct{}, error) {
	lock, err := e.lockFile()
	if err != nil {
		return nil, nil, err
	}
	started := false
	defer func() {
		if !started {
			lock.Close()
		}
	}()

	res, err := e.loadPlan(ctx, req.Plan)
	if err != nil {
		return nil, nil, err
	}
	if !res.Valid {
		return nil, nil, &runnerapi.Error{Code: runnerapi.CodeInvalidPlan, Message: "the plan is not valid", Issues: res.Errors}
	}
	p := res.Plan
	target, err := e.selectDrive(ctx, p, req.Drive)
	if err != nil {
		return nil, nil, err
	}

	now := time.Now()
	id, err := newID(now)
	if err != nil {
		return nil, nil, err
	}
	run := &runnerapi.Run{
		ID: id, PlanID: req.Plan, PlanName: p.Name,
		DriveName: target.Name, DriveUUID: target.UUID, DriveLabel: target.Label,
		StartedBy: req.StartedBy, Status: runnerapi.StatusRunning, StartedAt: now,
		PreChecks: "running", Warnings: []string{}, Trigger: trigger,
	}
	for _, w := range res.Warnings {
		run.Warnings = append(run.Warnings, w.Message)
	}
	for _, s := range p.Steps {
		run.Steps = append(run.Steps, runnerapi.RunStep{Name: s.Name, Type: s.Type, State: runnerapi.StepPending})
	}
	logFile, err := createNew(filepath.Join(e.runsDir(), run.ID+".log"))
	if err != nil {
		return nil, nil, apiErr(runnerapi.CodeInternal, "cannot create the run log: %v", err)
	}

	runCtx, cancel := context.WithCancelCause(context.Background())
	a := &activeRun{run: run, cancel: cancel, done: make(chan struct{}), log: logFile}
	e.mu.Lock()
	if e.closing || e.busy() || e.ejectng {
		closing := e.closing
		e.mu.Unlock()
		logFile.Close()
		os.Remove(logFile.Name())
		cancel(nil)
		if closing {
			return nil, nil, errShuttingDown
		}
		return nil, nil, apiErr(runnerapi.CodeBusy, "a backup is already running or a drive is being ejected")
	}
	e.active = a
	first := snapshot(run)
	e.mu.Unlock()
	e.save(first)
	started = true

	go func() {
		defer close(a.done)
		defer lock.Close()
		defer cancel(nil)
		e.execute(runCtx, a, p, target)
	}()
	return first, a.done, nil
}

// Stop cancels the active run, job or scheduled dump at the user's request.
func (e *Engine) Stop() error {
	if e.cancelRunning(errStopped) || e.stopDump() {
		return nil
	}
	return apiErr(runnerapi.CodeBadRequest, "nothing is running")
}

// cancelRunning cancels the active run or job, reporting whether there was one.
func (e *Engine) cancelRunning(cause error) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.active != nil:
		e.active.cancel(cause)
	case e.job != nil:
		e.job.cancel(cause)
	default:
		return false
	}
	return true
}

// Wait blocks until nothing is running.
func (e *Engine) Wait() {
	e.mu.Lock()
	var done []chan struct{}
	if e.active != nil {
		done = append(done, e.active.done)
	}
	if e.job != nil {
		done = append(done, e.job.done)
	}
	e.mu.Unlock()
	for _, d := range done {
		<-d
	}
}

// busy reports whether a backup or job is running. Callers hold e.mu.
func (e *Engine) busy() bool { return e.active != nil || e.job != nil }

// Shutdown refuses new operations, ends plug-and-go, stops whatever is running
// and waits for it. A change to a drive, such as formatting, is not cut off: it
// is waited for.
func (e *Engine) Shutdown() {
	e.mu.Lock()
	e.closing = true
	e.mu.Unlock()
	e.stopWatching()
	e.stopSchedule()
	e.stopRecovery()
	<-e.recovered
	e.cancelRunning(errShutdown)
	e.Wait()
	e.locks.Wait()
	e.auto.followers.Wait()
}

func (e *Engine) update(a *activeRun, fn func(*runnerapi.Run)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fn(a.run)
}

// present reports whether the run's drive is still mounted where it was.
func (e *Engine) present(ctx context.Context, d drive.Drive) bool {
	now, err := drive.Find(context.WithoutCancel(ctx), e.drives, d.UUID)
	if errors.Is(err, drive.ErrNotConnected) {
		return false
	}
	// A listing error is not proof that the drive is gone.
	return err != nil || (now.MountPoint == d.MountPoint && now.Device == d.Device)
}

func (e *Engine) watchDrive(ctx context.Context, cancel context.CancelCauseFunc, d drive.Drive) {
	t := time.NewTicker(e.cfg.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !e.present(ctx, d) {
				cancel(errUnplugged)
				return
			}
		}
	}
}

type failure struct {
	code string
	err  error
}

func (f failure) Error() string { return f.err.Error() }

func fail(code, format string, args ...any) error {
	return failure{code, fmt.Errorf(format, args...)}
}

func (e *Engine) execute(ctx context.Context, a *activeRun, p *plan.Plan, target trust.Drive) {
	if a.run.Trigger == runnerapi.TriggerPlugAndGo {
		a.logf("Started by plug-and-go: the drive was connected")
	}
	a.logf("Plan %q loaded (%d steps, valid)", p.Name, len(p.Steps))
	a.logf("Lock acquired (no other backup running)")
	a.logf("Drive UUID %s is trusted (%s)", target.UUID, target.Name)

	var mounted drive.Drive
	var dumps []artifact
	err := func() (err error) {
		// A bug must not leave an application stopped.
		defer func() {
			if x := recover(); x != nil {
				err = fmt.Errorf("the runner hit an internal error: %v", x)
			}
		}()
		e.driveMu.Lock()
		d, err := e.drives.Mount(ctx, target.UUID)
		e.driveMu.Unlock()
		if err != nil {
			return fail(runnerapi.CodeNoDrive, "%v", err)
		}
		mounted = d
		go e.watchDrive(ctx, a.cancel, d)
		estimates, err := e.preChecks(ctx, a, p, d)
		if err != nil {
			e.update(a, func(r *runnerapi.Run) { r.PreChecks = "failed" })
			return err
		}
		e.update(a, func(r *runnerapi.Run) { r.PreChecks = "done" })
		return e.steps(ctx, a, p, d, estimates, &dumps)
	}()
	// Whatever ended the run, put containers and applications back first.
	if uerr := e.undoAll(a); uerr != nil {
		err = fail(runnerapi.CodeNotRestored, "%v", uerr)
	}
	// Nothing is pruned or called complete before it is all on the drive.
	if err == nil && ctx.Err() == nil {
		err = e.flush(mounted.MountPoint)
	}
	// Old dumps are only pruned once everything, verification included, worked.
	if err == nil && ctx.Err() == nil {
		err = e.pruneAll(ctx, a, p, mounted, dumps)
	}
	e.removeState(e.currentRun())
	e.finish(ctx, a, p, mounted, err)
}

func (e *Engine) preChecks(ctx context.Context, a *activeRun, p *plan.Plan, d drive.Drive) ([]runnerapi.StepEstimate, error) {
	if d.ReadOnly {
		return nil, fail(runnerapi.CodeReadOnly, "the drive is mounted read-only; check it on a computer")
	}
	dir, _, err := driveDir(d.MountPoint, true, p.Target.Root, plan.ReservedDir)
	if err != nil {
		return nil, fail(runnerapi.CodeReadOnly, "cannot write to the drive: %v", err)
	}
	probe, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return nil, fail(runnerapi.CodeReadOnly, "cannot write to the drive: %v", err)
	}
	probe.Close()
	os.Remove(probe.Name())

	if err := checkHardLinks(p, d); err != nil {
		return nil, err
	}

	a.logf("Estimating how much space is needed")
	estimates, err := e.estimateSteps(ctx, p, d)
	if err != nil {
		return nil, err
	}
	var needed uint64
	for _, s := range estimates {
		needed += s.Bytes
		if s.Note != "" {
			a.logf("%s: %s", s.Name, s.Note)
		}
	}
	total, free, err := e.drives.Usage(ctx, d)
	if err != nil {
		return nil, fail(runnerapi.CodeInternal, "cannot read the free space: %v", err)
	}
	e.update(a, func(r *runnerapi.Run) {
		r.BytesTotal, r.DriveTotal, r.FreeAfter = needed, total, free
		a.weights = nil
		for _, s := range estimates {
			a.weights = append(a.weights, float64(max(s.Bytes, 1<<20)))
		}
	})
	if free < needed || free-needed < p.Checks.MinFreeAfter {
		return nil, fail(runnerapi.CodeNoSpace, "not enough space: needs about %s plus %s kept free, only %s free. Nothing was copied.",
			FormatBytes(needed), FormatBytes(p.Checks.MinFreeAfter), FormatBytes(free))
	}
	a.logf("Free space %s, needed about %s — OK", FormatBytes(free), FormatBytes(needed))
	return estimates, nil
}

// FormatBytes prints a size in decimal units.
func FormatBytes(n uint64) string {
	units := []string{"B", "kB", "MB", "GB", "TB", "PB"}
	f, i := float64(n), 0
	for f >= 1000 && i < len(units)-1 {
		f /= 1000
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

func (e *Engine) estimateSteps(ctx context.Context, p *plan.Plan, d drive.Drive) ([]runnerapi.StepEstimate, error) {
	out := make([]runnerapi.StepEstimate, len(p.Steps))
	for i, s := range p.Steps {
		est := runnerapi.StepEstimate{Name: s.Name, Type: s.Type, Changes: []runnerapi.Change{}}
		if plan.IsHook(s.Type) || s.Kind == plan.KindAction {
			est.Note = hookPreview(s)
		} else if s.Type != plan.TypeVerify {
			dir, exists, err := driveDir(d.MountPoint, false, copyDest(p, s)...)
			if err != nil {
				// The step itself will fail with the same message.
				est.Note = err.Error()
				out[i] = est
				continue
			}
			if err := e.estimateStep(ctx, &est, p, s, d, dir, exists); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				est.Note = "cannot estimate: " + err.Error()
			}
		}
		out[i] = est
	}
	return out, nil
}

func (e *Engine) estimateStep(ctx context.Context, est *runnerapi.StepEstimate, p *plan.Plan, s plan.Step, d drive.Drive, dir string, exists bool) error {
	if s.Retention != nil {
		var err error
		if est.Removals, err = previewRemovals(d, dir, exists, s); err != nil {
			return err
		}
	}
	if plan.IsCustom(s.Type) {
		return e.estimateCustom(ctx, est, s, dir, exists)
	}
	switch s.Type {
	case plan.TypeCopy:
		src, err := plan.ResolveSourceIn(e.sourceRoots(), s.Source, false)
		if err != nil {
			return err
		}
		job := copyJob{source: src, dest: dir, filesystem: d.Filesystem, excludes: s.Exclude}
		if s.Snapshot {
			if err := checkHardLinks(p, d); err != nil {
				return err
			}
			// A new folder, linked against the snapshots already there.
			job.linkDest, job.dest, exists = linkSources(dir), filepath.Join(dir, time.Now().Format(snapshotLayout)+partialSuffix), false
		}
		pre, err := previewCopy(ctx, job, exists)
		if err != nil {
			return err
		}
		est.Files, est.Bytes = pre.transferred, pre.bytes
		est.Added, est.Updated = pre.added(), pre.updated()
		rel := strings.TrimPrefix(strings.TrimPrefix(dir, d.MountPoint), "/")
		for _, c := range pre.changes {
			c.Path = path.Join(rel, c.Path)
			est.Changes = append(est.Changes, c)
		}
		est.Truncated = est.Files > len(est.Changes)
		var notes []string
		if len(pre.conflicts) > 0 {
			notes = append(notes, fmt.Sprintf("%d item(s) conflict with existing entries on the drive and will not be copied", len(pre.conflicts)))
		}
		collisions, err := caseCollisions(ctx, job)
		if err != nil {
			return err
		}
		if len(collisions) > 0 {
			notes = append(notes, fmt.Sprintf("%d item(s) will not be copied because their names differ only in case from others, which this drive cannot keep apart, for example %s", len(collisions), collisions[0]))
		}
		if pre.newer > 0 {
			notes = append(notes, fmt.Sprintf("%d file(s) differ but will not be copied because the copy on the drive is newer, for example %s", pre.newer, pre.newerNames[0]))
		}
		est.Note = strings.Join(notes, "; ")
	case plan.TypeSQLiteSnapshot:
		src, err := plan.ResolveSourceIn(e.sourceRoots(), s.Source, true)
		if err != nil {
			return err
		}
		info, err := os.Stat(src)
		if err != nil {
			return err
		}
		est.Files, est.Added, est.Bytes = 1, 1, uint64(info.Size())
	default:
		est.Files, est.Added = 1, 1
		if exists {
			if size, ok := previousArtifact(dir, s.Database, ".sql.gz"); ok {
				est.Bytes = size + size/5
				return nil
			}
		}
		if s.Type != plan.TypePostgresDump {
			est.Note = "size unknown before the first dump"
			return nil
		}
		if s.Server != "" {
			size, err := e.hostDatabaseSize(ctx, s)
			est.Bytes = size
			return err
		}
		c, err := e.runningContainer(ctx, s.Container)
		if err == nil {
			c, err = e.withSecrets(ctx, c)
		}
		if err != nil {
			return err
		}
		var out strings.Builder
		argv := []string{"psql", "--username=" + firstEnv(c, "postgres", "POSTGRES_USER"), "--no-password",
			"--tuples-only", "--no-align", "--dbname=" + s.Database, "--command=SELECT pg_database_size(current_database())"}
		var env []string
		if pw := c.Env["POSTGRES_PASSWORD"]; pw != "" {
			env = []string{"PGPASSWORD=" + pw}
		}
		if err := e.docker.Exec(ctx, c.ID, argv, env, &out); err != nil {
			return err
		}
		est.Bytes = number(strings.TrimSpace(out.String()))
	}
	return nil
}

// DryRun validates a plan and, if its drive is connected, estimates the run.
// Nothing is written.
func (e *Engine) DryRun(ctx context.Context, req runnerapi.PlanRequest) (runnerapi.Estimate, error) {
	out := runnerapi.Estimate{Steps: []runnerapi.StepEstimate{}}
	res, err := e.loadPlan(ctx, req.Plan)
	if err != nil {
		return out, err
	}
	out.Validation = res
	if !res.Valid {
		return out, nil
	}
	p := res.Plan
	out.MinFreeAfter = p.Checks.MinFreeAfter
	target, err := e.selectDrive(ctx, p, req.Drive)
	if err != nil {
		out.DriveError = err.Error()
		return out, nil
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	e.mu.Lock()
	if e.ejectng {
		e.mu.Unlock()
		return out, apiErr(runnerapi.CodeBusy, "a drive is being ejected")
	}
	e.estimateN++
	id := e.estimateN
	e.estimates[id] = cancel
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.estimates, id)
		e.mu.Unlock()
	}()
	e.use.RLock()
	defer e.use.RUnlock()

	e.driveMu.Lock()
	d, err := e.drives.Mount(ctx, target.UUID)
	e.driveMu.Unlock()
	if err != nil {
		out.DriveError = err.Error()
		return out, nil
	}
	out.DriveName = target.Name
	if out.Steps, err = e.estimateSteps(ctx, p, d); err != nil {
		return out, apiErr(runnerapi.CodeInternal, "dry run cancelled: %v", err)
	}
	for _, s := range out.Steps {
		out.Needed += s.Bytes
	}
	if out.Total, out.Free, err = e.drives.Usage(ctx, d); err != nil {
		out.DriveError = err.Error()
		return out, nil
	}
	out.Fits = out.Free >= out.Needed && out.Free-out.Needed >= out.MinFreeAfter
	return out, nil
}

// progress records bytes done within the current step.
func (e *Engine) progress(a *activeRun, idx int, done uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := a.run
	if a.stepBytes > 0 && done > a.stepBytes {
		done = a.stepBytes
	}
	r.BytesDone = a.baseBytes + done
	frac := 0.0
	if a.stepBytes > 0 {
		frac = float64(done) / float64(a.stepBytes)
	}
	e.percent(a, idx, frac)
	now := time.Now()
	if a.sampleAt.IsZero() {
		a.sampleAt, a.sampleBytes = now, r.BytesDone
		return
	}
	if dt := now.Sub(a.sampleAt).Seconds(); dt >= 1 && r.BytesDone >= a.sampleBytes {
		speed := float64(r.BytesDone-a.sampleBytes) / dt
		if r.SpeedBps > 0 {
			speed = 0.6*r.SpeedBps + 0.4*speed
		}
		r.SpeedBps = speed
		a.sampleAt, a.sampleBytes = now, r.BytesDone
		if speed > 0 && r.BytesTotal > r.BytesDone {
			r.ETASeconds = int(float64(r.BytesTotal-r.BytesDone) / speed)
		} else {
			r.ETASeconds = 0
		}
	}
}

func (e *Engine) percent(a *activeRun, idx int, frac float64) {
	var done, total float64
	for i, w := range a.weights {
		total += w
		if i < idx {
			done += w
		} else if i == idx {
			done += w * min(frac, 1)
		}
	}
	if total > 0 {
		a.run.Percent = max(a.run.Percent, 100*done/total)
	}
}

func (e *Engine) steps(ctx context.Context, a *activeRun, p *plan.Plan, d drive.Drive, estimates []runnerapi.StepEstimate, dumps *[]artifact) error {
	var copies []copied
	var failed []string
	for i, s := range p.Steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !e.present(ctx, d) {
			a.cancel(errUnplugged)
			return errUnplugged
		}
		now := time.Now()
		e.update(a, func(r *runnerapi.Run) {
			r.CurrentStep, r.CurrentFile = i+1, ""
			r.Steps[i].State, r.Steps[i].StartedAt = runnerapi.StepRunning, &now
			a.stepBytes = estimates[i].Bytes
			e.percent(a, i, 0)
		})
		e.save(e.currentRun())

		res, err := e.step(ctx, a, p, i, s, d, &copies, dumps)
		if err != nil && !e.present(ctx, d) {
			a.cancel(errUnplugged)
		}
		end := time.Now()
		e.update(a, func(r *runnerapi.Run) {
			st := &r.Steps[i]
			st.FinishedAt = &end
			st.FilesAdded, st.FilesUpdated, st.Bytes, st.Detail = res.added, res.updated, res.bytes, res.detail
			r.FilesAdded += res.added
			r.FilesUpdated += res.updated
			r.BytesCopied += res.bytes
			st.State = runnerapi.StepDone
			if err != nil {
				st.State = runnerapi.StepFailed
				st.Error = err.Error()
				if ctx.Err() != nil {
					st.Error = context.Cause(ctx).Error()
				}
			}
			a.baseBytes += estimates[i].Bytes
			r.BytesDone = a.baseBytes
			e.percent(a, i, 1)
		})
		if ctx.Err() != nil {
			a.logf("[%d/%d] interrupted: %v", i+1, len(p.Steps), context.Cause(ctx))
			return ctx.Err()
		}
		if err != nil {
			a.logf("[%d/%d] FAILED: %v", i+1, len(p.Steps), err)
			failed = append(failed, s.Name)
			// The steps after a hook rely on it, so it always ends the run.
			if p.Checks.StopOnError || s.Type == plan.TypeContainerStop || s.Type == plan.TypeMaintenanceOn || s.Kind == plan.KindAction {
				return fail(runnerapi.CodeStepFailed, "step %q failed: %v", s.Name, err)
			}
			continue
		}
		a.logf("[%d/%d] done (%s)", i+1, len(p.Steps), res.detail)
	}
	if len(failed) > 0 {
		return fail(runnerapi.CodeStepFailed, "%d step(s) failed: %s", len(failed), strings.Join(failed, ", "))
	}
	return nil
}

type stepResult struct {
	added, updated int
	bytes          uint64
	detail         string
}

func (e *Engine) step(ctx context.Context, a *activeRun, p *plan.Plan, i int, s plan.Step, d drive.Drive, copies *[]copied, dumps *[]artifact) (stepResult, error) {
	var res stepResult
	prefix := fmt.Sprintf("[%d/%d]", i+1, len(p.Steps))
	setFile := func(f string) { e.update(a, func(r *runnerapi.Run) { r.CurrentFile = f }) }
	progress := func(n uint64) { e.progress(a, i, n) }

	if s.Type == plan.TypeVerify {
		a.logf("%s verify: up to %d random files", prefix, s.SampleFiles)
		n, err := verifyCopies(ctx, s.SampleFiles, *copies, *dumps, func(done, total int, file string) {
			setFile(strings.TrimPrefix(file, d.MountPoint+"/"))
			e.mu.Lock()
			e.percent(a, i, float64(done)/float64(max(total, 1)))
			e.mu.Unlock()
		}, func(m string) { a.logf("%s", m) })
		res.detail = fmt.Sprintf("%d files checked", n)
		if err == nil && n == 0 {
			res.detail = "nothing to verify"
		}
		return res, err
	}

	if plan.IsHook(s.Type) {
		a.logf("%s %s %s", prefix, s.Type, s.Container)
		setFile(s.Container)
		var err error
		res.detail, err = e.hook(ctx, a, s)
		return res, err
	}

	if plan.IsCustom(s.Type) {
		return e.customStep(ctx, a, p, i, s, d, dumps)
	}

	// Check the plan's source again: it may have changed since validation.
	var source string
	if s.Source != "" {
		var err error
		if source, err = plan.ResolveSourceIn(e.sourceRoots(), s.Source, s.Type == plan.TypeSQLiteSnapshot); err != nil {
			return res, err
		}
	}
	dir, _, err := driveDir(d.MountPoint, true, copyDest(p, s)...)
	if err != nil {
		return res, err
	}
	rel := strings.TrimPrefix(dir, d.MountPoint+"/")
	if s.KeepLast > 0 {
		a.logf("%s keep_last on its own deletes nothing; use retention to prune", prefix)
	}

	switch s.Type {
	case plan.TypeCopy:
		started := time.Now()
		job := copyJob{source: source, dest: dir, filesystem: d.Filesystem, excludes: s.Exclude, bwLimit: e.cfg.BWLimitKBps}
		var snap snapshotDir
		if s.Snapshot {
			job.linkDest = linkSources(dir)
			if snap, err = newSnapshot(dir, started); err != nil {
				return res, err
			}
			job.dest = snap.partial
			rel += "/" + filepath.Base(snap.final)
		}
		a.logf("%s copy %s → %s/ (one-way, no deletes)", prefix, s.Source, rel)
		stats, files, err := copyFolder(ctx, job, func(f string) { setFile(rel + "/" + f) }, progress, func(m string) { a.logf("%s %s", prefix, m) })
		if stats.transferred == 0 && len(files) > 0 { // interrupted before the totals
			stats.transferred = len(files)
		}
		res.added, res.updated = stats.added(), stats.updated()
		res.bytes = stats.bytes
		res.detail = fmt.Sprintf("%d added, %d updated, %s", res.added, res.updated, FormatBytes(res.bytes))
		if stats.newer > 0 {
			// The safety rule stands; the owner is told which files it kept.
			for _, f := range stats.newerNames {
				a.logf("%s not copied, the drive's copy is newer: %s/%s", prefix, rel, f)
			}
			msg := fmt.Sprintf("%s: %d file(s) not copied because the copy on the drive is newer than the server's", s.Name, stats.newer)
			res.detail += fmt.Sprintf(", %d kept (newer on the drive)", stats.newer)
			e.update(a, func(r *runnerapi.Run) { r.Warnings = append(r.Warnings, msg) })
		}
		dest := job.dest
		// Also after a failure: what was copied is kept.
		if serr := e.flush(dir); err == nil {
			err = serr
		}
		// Only a complete snapshot, safely on the drive, gets its final name.
		if s.Snapshot && err == nil {
			if err = snap.finish(); err == nil {
				err = e.flush(dir)
			}
			if err == nil {
				dest = snap.final
				res.detail += ", snapshot " + filepath.Base(snap.final)
			}
		}
		*copies = append(*copies, copied{source: source, dest: dest, files: files, started: started})
		return res, err
	case plan.TypePostgresDump, plan.TypeMySQLDump, plan.TypeSQLiteSnapshot:
		base, ext := plan.ArtifactName(s)
		reportUnfinished(dir, base, ext, func(f string, args ...any) { a.logf(prefix+" "+f, args...) })
		var art artifact
		if s.Type == plan.TypeSQLiteSnapshot {
			a.logf("%s sqlite_snapshot %s → %s/", prefix, s.Source, rel)
			art, err = sqliteSnapshot(ctx, source, dir, progress)
		} else {
			a.logf("%s %s %s/%s → %s/", prefix, s.Type, dumpOrigin(s), s.Database, rel)
			setFile(rel + "/" + s.Database)
			art, err = e.databaseDump(ctx, s, dir, progress)
		}
		if err != nil {
			return res, err
		}
		art.step = i
		*dumps = append(*dumps, art)
		res.added, res.bytes = 1, art.size
		res.detail = fmt.Sprintf("%s, %s", filepath.Base(art.path), FormatBytes(art.size))
		return res, nil
	}
	return res, fmt.Errorf("unknown step type %q", s.Type)
}

func (e *Engine) finish(ctx context.Context, a *activeRun, p *plan.Plan, d drive.Drive, err error) {
	status, reason, message := runnerapi.StatusCompleted, "", ""
	cause := context.Cause(ctx)
	var f failure
	switch {
	case errors.As(err, &f) && f.code == runnerapi.CodeNotRestored:
		status, reason, message = runnerapi.StatusFailed, f.code, f.Error()
	case errors.Is(cause, errUnplugged) || errors.Is(err, errUnplugged):
		status, reason = runnerapi.StatusInterrupted, runnerapi.CodeUnplugged
		message = "The drive was unplugged. Files copied so far are kept; plug it in and run again."
	case errors.Is(cause, errStopped):
		status, reason = runnerapi.StatusStopped, runnerapi.CodeStopped
		message = "Stopped by the user. Files copied so far are kept."
	case errors.Is(cause, errShutdown):
		status, reason = runnerapi.StatusInterrupted, runnerapi.CodeShutdown
		message = "The backup system was shut down or restarted. Files copied so far are kept; run it again."
	case errors.As(err, &f):
		status, reason, message = runnerapi.StatusFailed, f.code, f.Error()
	case err != nil:
		status, reason, message = runnerapi.StatusFailed, runnerapi.CodeInternal, err.Error()
	}

	var freeAfter uint64
	connected := d.MountPoint != "" && reason != runnerapi.CodeUnplugged && e.present(ctx, d)
	if connected {
		_, freeAfter, _ = e.drives.Usage(context.Background(), d)
	}
	now := time.Now()
	e.update(a, func(r *runnerapi.Run) {
		r.Status, r.Reason, r.Error, r.FinishedAt = status, reason, message, &now
		r.CurrentFile, r.SpeedBps, r.ETASeconds = "", 0, 0
		if freeAfter > 0 {
			r.FreeAfter = freeAfter
		}
		for i := range r.Steps {
			if r.Steps[i].State == runnerapi.StepPending {
				r.Steps[i].State = runnerapi.StepSkipped
			}
		}
		if status == runnerapi.StatusCompleted {
			r.Percent, r.BytesDone = 100, r.BytesTotal
		}
	})
	if message != "" {
		a.logf("%s", message)
	}
	a.logf("Run finished: %s (%d added, %d updated, %s copied, %d deleted)",
		status, a.run.FilesAdded, a.run.FilesUpdated, FormatBytes(a.run.BytesCopied), a.run.FilesDeleted)

	final := e.currentRun()
	if connected {
		if err := e.writeToDrive(a, p, d, final); err != nil {
			a.logf("could not write the log to the drive: %v", err)
			e.update(a, func(r *runnerapi.Run) {
				r.Warnings = append(r.Warnings, "the log could not be written to the drive: "+err.Error())
			})
			final = e.currentRun()
		}
	}
	_ = a.log.Sync()
	a.log.Close()
	e.save(final)

	e.mu.Lock()
	e.last = final
	e.active = nil
	e.mu.Unlock()
}

// writeToDrive stores the manifest and log in plan.ReservedDir/<run id>/.
func (e *Engine) writeToDrive(a *activeRun, p *plan.Plan, d drive.Drive, run *runnerapi.Run) error {
	dir, _, err := driveDir(d.MountPoint, true, p.Target.Root, plan.ReservedDir, run.ID)
	if err != nil {
		return err
	}
	manifest, err := json.MarshalIndent(run, "", "  ")
	if err != nil {
		return err
	}
	_ = a.log.Sync()
	log, err := os.ReadFile(a.log.Name())
	if err != nil {
		return err
	}
	for name, data := range map[string][]byte{"manifest.json": manifest, "run.log": log} {
		f, err := createNew(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		if serr := f.Sync(); err == nil {
			err = serr
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) save(run *runnerapi.Run) {
	if run == nil {
		return
	}
	if err := e.persist(run); err != nil {
		fmt.Fprintf(os.Stderr, "cannot save run %s: %v\n", run.ID, err)
	}
}

func (e *Engine) persist(run *runnerapi.Run) error {
	data, err := json.MarshalIndent(run, "", "  ")
	if err == nil {
		err = trust.WriteFileAtomic(filepath.Join(e.runsDir(), run.ID+".json"), data, 0o644)
	}
	return err
}

// Runs returns the history kept on the server, newest first.
func (e *Engine) Runs() ([]runnerapi.Run, error) {
	matches, err := filepath.Glob(filepath.Join(e.runsDir(), "*.json"))
	if err != nil {
		return nil, err
	}
	out := []runnerapi.Run{}
	for _, m := range newestRecords(matches) {
		r, err := e.Run(strings.TrimSuffix(filepath.Base(m), ".json"))
		if err == nil {
			out = append(out, *r)
		}
	}
	return out, nil
}

// maxListed bounds how many runs, or jobs, are read to list them. Older
// records stay on disk and can still be asked for by id.
const maxListed = 2000

// newestRecords orders record files newest first, up to maxListed. Their names
// start with the time.
func newestRecords(files []string) []string {
	sort.Sort(sort.Reverse(sort.StringSlice(files)))
	return files[:min(len(files), maxListed)]
}

// Run returns one run.
func (e *Engine) Run(id string) (*runnerapi.Run, error) {
	if !runIDPattern.MatchString(id) {
		return nil, apiErr(runnerapi.CodeBadRequest, "invalid run id")
	}
	if cur := e.currentRun(); cur != nil && cur.ID == id {
		return cur, nil
	}
	data, err := os.ReadFile(filepath.Join(e.runsDir(), id+".json"))
	if isMissing(err) {
		return nil, apiErr(runnerapi.CodeNotFound, "no such run")
	}
	if err != nil {
		return nil, err
	}
	var r runnerapi.Run
	return &r, json.Unmarshal(data, &r)
}

// Log returns up to 256 KiB of a run's log from offset. A negative offset
// counts from the end.
func (e *Engine) Log(id string, offset int64) (runnerapi.LogChunk, error) {
	return readLog(e.runsDir(), id, offset)
}

func readLog(dir, id string, offset int64) (runnerapi.LogChunk, error) {
	var out runnerapi.LogChunk
	if !runIDPattern.MatchString(id) {
		return out, apiErr(runnerapi.CodeBadRequest, "invalid id")
	}
	f, err := os.Open(filepath.Join(dir, id+".log"))
	if isMissing(err) {
		return out, apiErr(runnerapi.CodeNotFound, "there is no such log")
	}
	if err != nil {
		return out, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return out, err
	}
	if offset < 0 {
		offset = max(info.Size()+offset, 0)
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return out, err
	}
	data, err := readLimited(f, 256<<10)
	out.Text, out.Offset = string(data), offset+int64(len(data))
	return out, err
}

// recoverRuns marks runs left "running" by a crash or restart, and reverses
// the hooks they left behind. Until that is done no new backup can start.
func (e *Engine) recoverRuns() error {
	ctx, cancel := context.WithCancel(context.Background())
	e.stopRecovery, e.recovered = cancel, make(chan struct{})
	var pending []runnerapi.Run
	started := false
	defer func() {
		if !started {
			close(e.recovered)
		}
	}()
	lock, err := e.lockFile()
	if err != nil {
		return nil // another process is running a backup
	}
	defer func() {
		if !started {
			lock.Close()
		}
	}()
	runs, err := e.Runs()
	if err != nil {
		return err
	}
	for _, r := range runs {
		// A recovery that was itself interrupted is taken up again.
		if r.Status != runnerapi.StatusRunning && slices.ContainsFunc(r.PendingUndo, func(u runnerapi.Undo) bool { return u.Error == "" }) {
			pending = append(pending, r)
			continue
		}
		if r.Status != runnerapi.StatusRunning {
			continue
		}
		now := time.Now()
		r.Status, r.Reason, r.FinishedAt = runnerapi.StatusInterrupted, runnerapi.CodeInternal, &now
		r.Error = "The runner restarted during this backup. Run it again."
		for i := range r.Steps {
			if r.Steps[i].State == runnerapi.StepRunning {
				r.Steps[i].State = runnerapi.StepFailed
			} else if r.Steps[i].State == runnerapi.StepPending {
				r.Steps[i].State = runnerapi.StepSkipped
			}
		}
		e.save(&r)
		e.removeState(&r)
		if len(r.PendingUndo) > 0 {
			pending = append(pending, r)
		}
	}
	if len(pending) > 0 {
		started = true
		go func() {
			defer close(e.recovered)
			defer lock.Close()
			for _, r := range pending {
				e.recoverHooks(ctx, r)
			}
		}()
	}
	return nil
}

// dumpOrigin names where a database step's dump comes from, for the log.
func dumpOrigin(s plan.Step) string {
	if s.Server != "" {
		return "server " + s.Server
	}
	return s.Container
}
