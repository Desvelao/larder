package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"server-backup/internal/docker"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

func TestSlot(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		loc = time.UTC
	}
	at := func(s string) time.Time {
		x, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	for _, c := range []struct{ every, at, now, previous, next string }{
		{"day", "03:00", "2026-12-01 04:00", "2026-12-01 03:00", "2026-12-02 03:00"},
		{"day", "03:00", "2026-12-01 02:59", "2026-11-30 03:00", "2026-12-01 03:00"},
		{"day", "03:00", "2026-12-01 03:00", "2026-12-01 03:00", "2026-12-02 03:00"},
		// 1 December 2026 is a Tuesday.
		{"tuesday", "10:00", "2026-12-01 09:00", "2026-11-24 10:00", "2026-12-01 10:00"},
		{"sunday", "10:00", "2026-12-01 09:00", "2026-11-29 10:00", "2026-12-06 10:00"},
		{"day", "12:00", "2026-03-29 13:00", "2026-03-29 12:00", "2026-03-30 12:00"},
	} {
		p, n := slot(plan.ScheduledDump{Every: c.every, At: c.at}, at(c.now))
		if !p.Equal(at(c.previous)) || !n.Equal(at(c.next)) {
			t.Errorf("%+v: %v %v", c, p, n)
		}
	}
}

func (r *rig) schedule(retention string) {
	write(r.t, r.root+"/config/schedules/dumps.yaml",
		"dumps:\n  - {name: app, type: postgres_dump, container: db, database: x, every: day, at: '03:00'"+retention+"}\n")
}

func (r *rig) dumpState() runnerapi.DumpState {
	r.t.Helper()
	d, err := r.e.Dumps(context.Background())
	if err != nil || len(d.Dumps) != 1 {
		r.t.Fatalf("%v %+v", err, d)
	}
	return d.Dumps[0]
}

func TestScheduledDumps(t *testing.T) {
	r := newRig(t)
	r.schedule(", retention: {keep_last: 2}")
	dir := r.root + "/dumps/app/"
	for _, old := range []string{"x-20200101-000000.sql.gz", "x-20200102-000000.sql.gz"} {
		write(t, dir+old, "old")
		write(t, dir+old+".sha256", "sum")
	}
	write(t, dir+"keep.txt", "mine")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	count := func() int {
		got, _ := filepath.Glob(dir + "x-*.sql.gz")
		return len(got)
	}
	tick := func(at time.Time) {
		r.e.scheduleTick(context.Background(), at)
		r.e.sched.wg.Wait()
	}
	// A new schedule has missed nothing.
	tick(now)
	if count() != 2 {
		t.Fatal("ran at once")
	}
	// The next slot passes while the runner is not looking: it runs once.
	tick(now.Add(50 * time.Hour))
	s := r.dumpState()
	if s.Status != runnerapi.StatusCompleted || count() != 2 || exists(dir+"x-20200101-000000.sql.gz") || !exists(dir+"keep.txt") {
		t.Fatalf("%+v %d", s, count())
	}
	info, err := os.Stat(s.File)
	if err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("%v %v", err, info.Mode())
	}
	last := *s.LastRun
	tick(now.Add(50*time.Hour + time.Minute))
	if !r.dumpState().LastRun.Equal(last) {
		t.Error("ran twice for one slot")
	}
}

func TestDumpFailureKeepsOldDumps(t *testing.T) {
	r := newRig(t)
	r.schedule(", retention: {keep_last: 1}")
	old := r.root + "/dumps/app/x-20200101-000000.sql.gz"
	write(t, old, "old")
	write(t, old+".sha256", "sum")
	r.docker.fail = true
	if err := r.e.RunDump(context.Background(), "app"); err != nil {
		t.Fatal(err)
	}
	r.e.sched.wg.Wait()
	if s := r.dumpState(); s.Status != runnerapi.StatusFailed || !strings.Contains(s.Error, "boom") || !exists(old) || s.LastSuccess != nil {
		t.Fatalf("%+v", s)
	}
	wantCode(t, r.e.RunDump(context.Background(), "nope"), runnerapi.CodeNotFound)
}

func TestDumpsAndBackupsDoNotOverlap(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.plan("larder", "", defaultSteps)
	r.schedule("")
	lock, err := r.e.lockFile()
	if err != nil {
		t.Fatal(err)
	}
	wantCode(t, r.e.RunDump(context.Background(), "app"), runnerapi.CodeBusy)
	// A due dump waits rather than being skipped.
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	r.e.scheduleTick(context.Background(), start)
	r.e.scheduleTick(context.Background(), start.Add(24*time.Hour))
	if r.dumpState().LastRun != nil {
		t.Fatal("ran while locked")
	}
	lock.Close()
	r.e.scheduleTick(context.Background(), start.Add(24*time.Hour+time.Minute))
	r.e.sched.wg.Wait()
	if r.dumpState().Status != runnerapi.StatusCompleted {
		t.Fatalf("%+v", r.dumpState())
	}
	if h := r.e.Health(context.Background()); len(h.Disks) == 0 || len(h.Containers) != 1 {
		t.Errorf("%+v", h)
	}
}

func TestHungDumpCanBeStoppedAndTimesOut(t *testing.T) {
	for name, c := range map[string]struct {
		timeout time.Duration
		message string
	}{
		"stopped":   {time.Hour, "stopped by the user"},
		"timed out": {50 * time.Millisecond, "did not finish within"},
	} {
		r := newRig(t, func(cfg *Config) { cfg.DumpTimeout = c.timeout })
		r.schedule("")
		r.docker.hang = true
		if err := r.e.RunDump(context.Background(), "app"); err != nil {
			t.Fatal(err)
		}
		if c.timeout == time.Hour {
			if err := r.e.Stop(); err != nil {
				t.Fatal(err)
			}
		}
		r.e.sched.wg.Wait()
		if s := r.dumpState(); s.Status != runnerapi.StatusFailed || !strings.Contains(s.Error, c.message) {
			t.Errorf("%s: %+v", name, s)
		}
		// The lock is free again.
		lock, err := r.e.lockFile()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		lock.Close()
		wantCode(t, r.e.Stop(), runnerapi.CodeBadRequest)
	}
}

// lockCheck notes whether the drive mutex is free while Docker is asked.
type lockCheck struct {
	Containers
	check func()
}

func (l lockCheck) Inspect(ctx context.Context, name string) (docker.Container, error) {
	l.check()
	return l.Containers.Inspect(ctx, name)
}

func TestStatusAsksDockerWithoutTheDriveMutex(t *testing.T) {
	r := newRig(t)
	r.schedule("")
	asked := false
	r.e.docker = lockCheck{r.docker, func() {
		asked = true
		if !r.e.driveMu.TryLock() {
			t.Error("the drive mutex is held")
			return
		}
		r.e.driveMu.Unlock()
	}}
	r.e.Status(context.Background())
	if !asked {
		t.Fatal("Docker was not asked")
	}
}
