package runner

// A job is a restore or a restore test. Like a backup, only one thing runs at
// a time, the drive is watched, and every job is logged and kept.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
	"server-backup/internal/version"
)

// scratchLabel marks the containers of restore tests.
var scratchLabel = version.Slug + ".restore-test"

const (
	// testDirPrefix names the temporary folders of restore tests.
	testDirPrefix = ".restore-test-"
)

type activeJob struct {
	job    *runnerapi.Job // guarded by Engine.mu
	cancel context.CancelCauseFunc
	done   chan struct{}
	log    *os.File
}

func (a *activeJob) logf(format string, args ...any) {
	msg := strings.ReplaceAll(fmt.Sprintf(format, args...), "\n", " ")
	fmt.Fprintf(a.log, "%s  %s\n", time.Now().Format("15:04:05"), msg)
}

func (e *Engine) jobsDir() string { return filepath.Join(e.cfg.ConfigDir, "jobs") }

func snapshotJob(j *runnerapi.Job) *runnerapi.Job {
	c := *j
	c.Items = slices.Clone(j.Items)
	c.Requested = slices.Clone(j.Requested)
	return &c
}

func (e *Engine) currentJob() *runnerapi.Job {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.job != nil {
		return snapshotJob(e.job.job)
	}
	if e.lastJob != nil {
		return snapshotJob(e.lastJob)
	}
	return nil
}

func (e *Engine) updateJob(a *activeJob, fn func(*runnerapi.Job)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fn(a.job)
}

// trustedDrive returns the trusted, connected drive with this UUID. Nothing is
// ever read from other drives: they are never mounted.
func (e *Engine) trustedDrive(ctx context.Context, uuid string) (trust.Drive, error) {
	trusted, err := e.trust.List()
	if err != nil {
		return trust.Drive{}, apiErr(runnerapi.CodeInternal, "%v", err)
	}
	i := slices.IndexFunc(trusted, func(d trust.Drive) bool { return d.UUID == uuid })
	if i < 0 {
		return trust.Drive{}, apiErr(runnerapi.CodeUntrustedDrive, "this drive is not trusted")
	}
	e.driveMu.Lock()
	ejected := e.ejected[uuid] != nil && !e.ejected[uuid].gone
	e.driveMu.Unlock()
	_, err = drive.Find(ctx, e.drives, uuid)
	if errors.Is(err, drive.ErrClone) {
		return trust.Drive{}, apiErr(runnerapi.CodeNoDrive, "drive %s: %v", trusted[i].Name, err)
	}
	if err != nil || ejected {
		return trust.Drive{}, apiErr(runnerapi.CodeNoDrive, "drive %s is not connected", trusted[i].Name)
	}
	return trusted[i], nil
}

func (e *Engine) mount(ctx context.Context, uuid string) (drive.Drive, error) {
	e.driveMu.Lock()
	defer e.driveMu.Unlock()
	return e.drives.Mount(ctx, uuid)
}

// jobWork does a job's work on the mounted drive.
type jobWork func(ctx context.Context, a *activeJob, d drive.Drive) error

// startJob takes the global lock and runs a job in the background. prepare
// checks the request against the mounted drive before anything is recorded.
func (e *Engine) startJob(ctx context.Context, job runnerapi.Job, prepare func(drive.Drive) (jobWork, error)) (*runnerapi.Job, error) {
	lock, err := e.lockFile()
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			lock.Close()
		}
	}()
	target, err := e.trustedDrive(ctx, job.DriveUUID)
	if err != nil {
		return nil, err
	}
	d, err := e.mount(ctx, target.UUID)
	if err != nil {
		return nil, apiErr(runnerapi.CodeNoDrive, "%v", err)
	}
	work, err := prepare(d)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	if job.ID, err = newID(now); err != nil {
		return nil, err
	}
	job.DriveName, job.StartedAt, job.Status, job.Items = target.Name, now, runnerapi.StatusRunning, []runnerapi.JobItem{}
	logFile, err := createNew(filepath.Join(e.jobsDir(), job.ID+".log"))
	if err != nil {
		return nil, apiErr(runnerapi.CodeInternal, "cannot create the log: %v", err)
	}
	runCtx, cancel := context.WithCancelCause(context.Background())
	a := &activeJob{job: &job, cancel: cancel, done: make(chan struct{}), log: logFile}
	e.mu.Lock()
	if e.closing || e.busy() || e.ejectng {
		closing := e.closing
		e.mu.Unlock()
		logFile.Close()
		os.Remove(logFile.Name())
		cancel(nil)
		if closing {
			return nil, errShuttingDown
		}
		return nil, apiErr(runnerapi.CodeBusy, "something else is running or a drive is being ejected")
	}
	e.job = a
	first := snapshotJob(&job)
	e.mu.Unlock()
	e.saveJob(first)
	started = true

	go func() {
		defer close(a.done)
		defer lock.Close()
		defer cancel(nil)
		go e.watchDrive(runCtx, cancel, d)
		err := work(runCtx, a, d)
		if err != nil && !e.present(runCtx, d) {
			cancel(errUnplugged)
		}
		e.finishJob(runCtx, a, err)
	}()
	return first, nil
}

func (e *Engine) finishJob(ctx context.Context, a *activeJob, err error) {
	status, message := runnerapi.StatusCompleted, ""
	switch cause := context.Cause(ctx); {
	case errors.Is(cause, errUnplugged):
		status, message = runnerapi.StatusInterrupted, "The drive was unplugged."
	case errors.Is(cause, errStopped):
		status, message = runnerapi.StatusStopped, "Stopped by the user."
	case errors.Is(cause, errShutdown):
		status, message = runnerapi.StatusInterrupted, "The backup system was shut down or restarted."
	case err != nil:
		status, message = runnerapi.StatusFailed, err.Error()
	}
	now := time.Now()
	e.updateJob(a, func(j *runnerapi.Job) {
		j.Status, j.Error, j.FinishedAt, j.CurrentFile = status, message, &now, ""
		if status == runnerapi.StatusCompleted {
			j.Percent = 100
		}
		if j.Kind != runnerapi.JobRestoreTest {
			return
		}
		// A test that was cut short proves nothing either way.
		switch status {
		case runnerapi.StatusCompleted:
			j.Result = runnerapi.ResultPassed
			if len(j.Items) == 0 || slices.ContainsFunc(j.Items, func(i runnerapi.JobItem) bool { return !i.Passed }) {
				j.Result = runnerapi.ResultFailed
			}
		case runnerapi.StatusFailed:
			j.Result = runnerapi.ResultFailed
		}
	})
	if message != "" {
		a.logf("%s", message)
	}
	final := e.currentJob()
	a.logf("Finished: %s %s", final.Status, final.Result)
	_ = a.log.Sync()
	a.log.Close()
	e.saveJob(final)
	e.mu.Lock()
	e.lastJob = final
	e.job = nil
	e.mu.Unlock()
}

func (e *Engine) saveJob(j *runnerapi.Job) {
	data, err := json.MarshalIndent(j, "", "  ")
	if err == nil {
		err = trust.WriteFileAtomic(filepath.Join(e.jobsDir(), j.ID+".json"), data, 0o644)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot save job %s: %v\n", j.ID, err)
	}
}

// Jobs returns past and current jobs, newest first.
func (e *Engine) Jobs() ([]runnerapi.Job, error) {
	matches, err := filepath.Glob(filepath.Join(e.jobsDir(), "*.json"))
	if err != nil {
		return nil, err
	}
	current := e.currentJob()
	out := []runnerapi.Job{}
	for _, m := range newestRecords(matches) {
		data, err := os.ReadFile(m)
		if err != nil {
			// One bad record does not hide the others.
			fmt.Fprintf(os.Stderr, "cannot read job record %s: %v\n", filepath.Base(m), err)
			continue
		}
		var j runnerapi.Job
		if err := json.Unmarshal(data, &j); err != nil {
			continue
		}
		if current != nil && current.ID == j.ID {
			j = *current
		}
		out = append(out, j)
	}
	return out, nil
}

// JobLog returns part of a job's log.
func (e *Engine) JobLog(id string, offset int64) (runnerapi.LogChunk, error) {
	return readLog(e.jobsDir(), id, offset)
}

// recoverJobs tidies up after jobs cut short by a crash or restart.
func (e *Engine) recoverJobs() error {
	lock, err := e.lockFile()
	if err != nil {
		return nil // another process is working
	}
	defer lock.Close()
	jobs, err := e.Jobs()
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.Status != runnerapi.StatusRunning {
			continue
		}
		now := time.Now()
		j.Status, j.FinishedAt, j.Error = runnerapi.StatusInterrupted, &now, "The runner restarted during this job."
		e.saveJob(&j)
	}
	// These folders and containers are only ever made by restore tests.
	left, _ := filepath.Glob(filepath.Join(e.cfg.RestoreDir, testDirPrefix+"*"))
	for _, dir := range left {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintf(os.Stderr, "cannot remove %s: %v\n", dir, err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ids, err := e.docker.ListLabelled(ctx, scratchLabel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot look for old test containers: %v\n", err)
	}
	for _, id := range ids {
		if err := e.docker.Remove(ctx, id); err != nil {
			fmt.Fprintf(os.Stderr, "cannot remove test container %s: %v\n", id, err)
		}
	}
	return nil
}
