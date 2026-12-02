package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

const stopApp = "  - {name: Stop, type: container_stop, container: app}\n"
const startApp = "  - {name: Start, type: container_start, container: app}\n"
const copyOther = "  - {name: Other, type: copy, source: $ROOT/other, dest: Other/}\n"

func TestHooksStopAndStart(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.plan("larder", "", "  - {name: On, type: maintenance_on, container: app, app: nextcloud}\n"+copyOther+
		"  - {name: Off, type: maintenance_off, container: app, app: nextcloud}\n"+stopApp+startApp)
	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil || r.docker.hooks.log() != "" || !strings.Contains(dry.Steps[0].Note, "maintenance") {
		t.Fatalf("a dry run must change nothing: %v %+v %q", err, dry.Steps, r.docker.hooks.log())
	}
	run := r.run()
	if run.Status != runnerapi.StatusCompleted || len(run.PendingUndo) != 0 {
		t.Fatalf("%s %s %+v", run.Status, run.Error, run.PendingUndo)
	}
	if got := r.docker.hooks.log(); got != "maintenance on, maintenance off, stop app, start app" {
		t.Errorf("calls: %q", got)
	}
}

func TestHooksAreUndoneHoweverTheRunEnds(t *testing.T) {
	cases := map[string]struct {
		arrange func(r *rig)
		status  string
	}{
		"success":             {func(r *rig) {}, runnerapi.StatusCompleted},
		"failing step":        {func(r *rig) { r.docker.fail = true }, runnerapi.StatusFailed},
		"stop fails":          {func(r *rig) { r.docker.hooks.stopError = errors.New("boom") }, runnerapi.StatusFailed},
		"stopped by the user": {func(r *rig) { r.docker.hooks.onStop = func() { _ = r.e.Stop() } }, runnerapi.StatusStopped},
		"unplugged": {func(r *rig) {
			r.docker.hooks.onStop = func() {
				_ = os.MkdirAll(r.drives+"/unplugged", 0o755)
				_ = os.Rename(r.drives+"/plugged/larder", r.drives+"/unplugged/larder")
			}
		}, runnerapi.StatusInterrupted},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.trusted("larder")
			r.plan("larder", "stop_on_error: true", stopApp+
				"  - {name: DB, type: postgres_dump, container: db, database: x, dest: DB}\n"+copyOther+startApp)
			c.arrange(r)
			run := r.run()
			if run.Status != c.status {
				t.Errorf("status %s: %s\n%s", run.Status, run.Error, r.log(run.ID))
			}
			if got := r.docker.hooks.log(); got != "stop app, start app" {
				t.Errorf("calls: %q\n%s", got, r.log(run.ID))
			}
			if len(run.PendingUndo) != 0 {
				t.Errorf("pending: %+v", run.PendingUndo)
			}
		})
	}
}

func TestFailedHookEndsTheRunEvenWithoutStopOnError(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.docker.hooks.stopError = errors.New("boom")
	r.plan("larder", "stop_on_error: false", stopApp+copyOther+startApp)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || run.Steps[1].State != runnerapi.StepSkipped {
		t.Fatalf("%+v", run.Steps)
	}
	if _, err := os.Stat(data + "/Other/c.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Error("copied while the application was in an unknown state")
	}
}

func TestStoppedContainerStaysStopped(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.docker.hooks.stopped = true
	r.plan("larder", "", stopApp+copyOther+startApp)
	run := r.run()
	if run.Status != runnerapi.StatusCompleted || r.docker.hooks.log() != "" || !r.docker.hooks.stopped {
		t.Fatalf("%s %q %+v", run.Status, r.docker.hooks.log(), run.Steps)
	}
}

func TestMaintenanceAlreadyOnStaysOn(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.docker.hooks.maintenance = true
	r.plan("larder", "", "  - {name: On, type: maintenance_on, container: app, app: nextcloud}\n"+copyOther+
		"  - {name: Off, type: maintenance_off, container: app, app: nextcloud}\n")
	run := r.run()
	if run.Status != runnerapi.StatusCompleted || r.docker.hooks.log() != "" || !r.docker.hooks.maintenance {
		t.Fatalf("%s %q", run.Status, r.docker.hooks.log())
	}
}

func TestFailedUndoIsReported(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.docker.hooks.startError = errors.New("no such image")
	r.plan("larder", "stop_on_error: false", stopApp+copyOther+startApp)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || run.Reason != runnerapi.CodeNotRestored ||
		!strings.Contains(run.Error, "needs your attention") || len(run.PendingUndo) != 1 || run.PendingUndo[0].Error == "" {
		t.Fatalf("%+v", run)
	}
}

func TestProtectedContainerCannotBeStopped(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.plan("larder", "", "  - {name: S, type: container_stop, container: self}\n  - {name: T, type: container_start, container: self}\n")
	_, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeInvalidPlan)
}

func TestHooksAreUndoneAfterACrash(t *testing.T) {
	r := newRig(t)
	r.e.Shutdown()
	r.docker.hooks.stopped, r.docker.hooks.maintenance = true, true
	r.docker.hooks.startError = errors.New("docker is not ready")
	crashed := runnerapi.Run{ID: "20260101-000000-abcdef", Status: runnerapi.StatusRunning,
		PendingUndo: []runnerapi.Undo{
			{Type: plan.TypeMaintenanceOff, Container: "app", App: "nextcloud"},
			{Type: plan.TypeContainerStart, Container: "app"},
		}}
	data, _ := json.Marshal(crashed)
	write(t, r.root+"/config/runs/"+crashed.ID+".json", string(data))
	e, err := New(r.cfg, drive.NewFake(r.drives), r.docker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Shutdown)
	// No backup may start while an application is still being restored.
	_, err = e.lockFile()
	wantCode(t, err, runnerapi.CodeBusy)
	time.Sleep(60 * time.Millisecond)
	r.docker.hooks.mu.Lock()
	r.docker.hooks.startError = nil
	r.docker.hooks.mu.Unlock()
	select {
	case <-e.recovered:
	case <-time.After(5 * time.Second):
		t.Fatal("not recovered")
	}
	run, err := e.Run(crashed.ID)
	if err != nil || run.Status != runnerapi.StatusInterrupted || len(run.PendingUndo) != 0 || r.docker.hooks.stopped || r.docker.hooks.maintenance {
		t.Fatalf("%v %+v %q", err, run, r.docker.hooks.log())
	}
	lock, err := e.lockFile()
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
}

func TestRetentionRules(t *testing.T) {
	var dumps []dated
	for _, s := range []string{
		"20240105-000000", "20241230-000000", "20250110-000000", "20251101-000000",
		"20251220-000000", "20260101-000000", "20260103-000000", "20260104-000000",
	} {
		at, err := time.Parse(stampLayout, s)
		if err != nil {
			t.Fatal(err)
		}
		dumps = append(dumps, dated{name: s[:8], at: at})
	}
	for _, c := range []struct {
		rule plan.Retention
		want string
	}{
		{plan.Retention{KeepLast: 2}, "20260103 20260104"},
		{plan.Retention{KeepMonthly: 3}, "20251101 20251220 20260104"},
		{plan.Retention{KeepYearly: 5}, "20241230 20251220 20260104"},
		{plan.Retention{KeepLast: 2, KeepMonthly: 2, KeepYearly: 3}, "20241230 20251220 20260103 20260104"},
		{plan.Retention{KeepLast: 100}, "20240105 20241230 20250110 20251101 20251220 20260101 20260103 20260104"},
	} {
		var got []string
		for name := range retained(dumps, c.rule) {
			got = append(got, name)
		}
		slices.Sort(got)
		if strings.Join(got, " ") != c.want {
			t.Errorf("%+v: %v", c.rule, got)
		}
	}
	// Two dumps in one second: the numbered one is newer.
	at := dumps[0].at
	if k := retained([]dated{{"a", at, 0}, {"b", at, 2}}, plan.Retention{KeepLast: 1}); !k["b"] || k["a"] {
		t.Errorf("%v", k)
	}
}

// oldDumps fills a folder with dumps and with things retention must not touch.
func oldDumps(t *testing.T, data string) (prunable, untouchable []string) {
	t.Helper()
	dir := data + "/DB/"
	for _, name := range []string{"x-20200101-000000.sql.gz", "x-20200201-000000.sql.gz", "x-20200301-000000.sql.gz"} {
		write(t, dir+name, "old")
		write(t, dir+name+".sha256", "sum")
		prunable = append(prunable, dir+name)
	}
	for _, name := range []string{
		"x-20190101-000000.sql.gz", // no checksum file
		"y-20190101-000000.sql.gz", "y-20190101-000000.sql.gz.sha256",
		"x-20190101-000000.sql", "x-20190101-000000.sql.gz.bak", "xx-20190101-000000.sql.gz", "xx-20190101-000000.sql.gz.sha256",
		"x-99999999-999999.sql.gz", "x-99999999-999999.sql.gz.sha256", "notes.txt",
		"sub/x-20190101-000000.sql.gz", "sub/x-20190101-000000.sql.gz.sha256",
		"x-20180101-000000.sql.gz.sha256", // sum without a dump
	} {
		write(t, dir+name, "keep")
		untouchable = append(untouchable, dir+name)
	}
	write(t, data+"/elsewhere/x-20190101-000000.sql.gz", "keep")
	write(t, dir+"x-20190201-000000.sql.gz.sha256", "sum")
	if err := os.Symlink("../elsewhere/x-20190101-000000.sql.gz", dir+"x-20190201-000000.sql.gz"); err != nil {
		t.Fatal(err)
	}
	return prunable, append(untouchable, data+"/elsewhere/x-20190101-000000.sql.gz", dir+"x-20190201-000000.sql.gz")
}

const prunedStep = "  - {name: DB, type: postgres_dump, container: db, database: x, dest: DB, retention: {keep_last: 2}}\n"

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestRetentionPrunesOnlyDumps(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	prunable, untouchable := oldDumps(t, data)
	r.plan("larder", "", prunedStep+copyOther)
	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil || strings.Join(dry.Steps[0].Removals, " ") != "DB/x-20200101-000000.sql.gz DB/x-20200201-000000.sql.gz" {
		t.Fatalf("dry run: %v %+v", err, dry.Steps[0])
	}
	run := r.run()
	if run.Status != runnerapi.StatusCompleted || run.FilesDeleted != 2 || run.Steps[0].FilesDeleted != 2 {
		t.Fatalf("%+v\n%s", run, r.log(run.ID))
	}
	for i, f := range prunable {
		if want := i == 2; exists(f) != want || exists(f+".sha256") != want {
			t.Errorf("%s: kept=%v", f, exists(f))
		}
	}
	for _, f := range untouchable {
		if !exists(f) {
			t.Errorf("%s was removed", f)
		}
	}
	if got, _ := filepath.Glob(data + "/DB/x-2*.sql.gz"); len(got) < 2 {
		t.Errorf("new dump: %v", got)
	}
	if !strings.Contains(r.log(run.ID), "removed old dump DB/x-20200101-000000.sql.gz") {
		t.Error("removal not logged")
	}
}

func TestNothingIsPrunedUnlessTheWholeRunSucceeds(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	prunable, _ := oldDumps(t, data)
	// The last step fails: the drive holds a file where a folder must go.
	write(t, data+"/Other", "in the way")
	r.plan("larder", "stop_on_error: false", prunedStep+copyOther)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || run.FilesDeleted != 0 {
		t.Fatalf("%+v", run)
	}
	for _, f := range prunable {
		if !exists(f) {
			t.Errorf("%s was removed", f)
		}
	}
}

func TestOldKeepLastNeverDeletes(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	prunable, _ := oldDumps(t, data)
	r.plan("larder", "", "  - {name: DB, type: postgres_dump, container: db, database: x, dest: DB, keep_last: 1}\n")
	if run := r.run(); run.Status != runnerapi.StatusCompleted || run.FilesDeleted != 0 || !exists(prunable[0]) {
		t.Fatalf("%+v", run)
	}
}

const snapStep = "  - {name: Docs, type: copy, source: $ROOT/documents, dest: Snap, snapshot: true}\n  - {name: Verify, type: verify, sample_files: 20}\n"

func snapshots(t *testing.T, data string) []string {
	t.Helper()
	got, err := filepath.Glob(data + "/Snap/*")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func sameFile(t *testing.T, a, b string) bool {
	t.Helper()
	x, errA := os.Stat(a)
	y, errB := os.Stat(b)
	if errA != nil || errB != nil {
		t.Fatal(errA, errB)
	}
	return os.SameFile(x, y)
}

func TestSnapshotsKeepHistoryWithHardLinks(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "", snapStep)
	first := r.run()
	if first.Status != runnerapi.StatusCompleted || first.FilesAdded != 3 {
		t.Fatalf("%+v\n%s", first, r.log(first.ID))
	}
	write(t, r.root+"/documents/a.txt", "alpha, revised")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(r.root+"/documents/a.txt", later, later); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.root + "/documents/sub/b with space.txt"); err != nil {
		t.Fatal(err)
	}
	write(t, r.root+"/documents/new.txt", "new")
	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil || dry.Steps[0].Files != 2 {
		t.Fatalf("dry run: %v %+v", err, dry.Steps[0])
	}
	if len(snapshots(t, data)) != 1 {
		t.Fatalf("a dry run must create nothing: %v", snapshots(t, data))
	}
	second := r.run()
	if second.Status != runnerapi.StatusCompleted || second.Steps[0].FilesAdded+second.Steps[0].FilesUpdated != 2 {
		t.Fatalf("%+v\n%s", second.Steps, r.log(second.ID))
	}
	got := snapshots(t, data)
	if len(got) != 2 {
		t.Fatalf("snapshots: %v", got)
	}
	slices.SortFunc(got, func(a, b string) int { return len(a) - len(b) })
	latest, ok := latestSnapshot(data + "/Snap")
	if !ok {
		t.Fatal("no complete snapshot")
	}
	older := got[0]
	if older == latest {
		older = got[1]
	}
	if read(t, older+"/a.txt") != "alpha" || read(t, latest+"/a.txt") != "alpha, revised" {
		t.Error("history was not kept")
	}
	if !exists(older+"/sub/b with space.txt") || exists(latest+"/sub/b with space.txt") || exists(older+"/new.txt") {
		t.Error("each snapshot must hold what the server held")
	}
	write(t, r.root+"/documents/third.txt", "3")
	if run := r.run(); run.Status != runnerapi.StatusCompleted {
		t.Fatal(run.Error)
	}
	newest, _ := latestSnapshot(data + "/Snap")
	if !sameFile(t, latest+"/a.txt", newest+"/a.txt") {
		t.Error("unchanged files must be hard links")
	}
	if job := r.restoreTest(); job.Result != runnerapi.ResultPassed {
		t.Errorf("restore test: %+v", job.Items)
	}
}

func TestUnfinishedSnapshotIsKeptAndReused(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "", snapStep)
	old := data + "/Snap/20200101-000000.partial"
	write(t, old+"/a.txt", "alpha")
	info, err := os.Stat(r.root + "/documents/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old+"/a.txt", info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, ok := latestSnapshot(data + "/Snap"); ok {
		t.Fatal("an unfinished snapshot is not a snapshot")
	}
	run := r.run()
	newest, ok := latestSnapshot(data + "/Snap")
	if run.Status != runnerapi.StatusCompleted || !ok || !exists(old+"/a.txt") || !sameFile(t, old+"/a.txt", newest+"/a.txt") {
		t.Fatalf("%+v %v", run, snapshots(t, data))
	}
}

func TestFailedSnapshotStaysUnfinished(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "", snapStep)
	if err := os.Chmod(r.root+"/documents/a.txt", 0); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(r.root + "/documents/a.txt"); err == nil {
		f.Close()
		t.Skip("running as root: files are always readable")
	}
	run := r.run()
	got := snapshots(t, data)
	if run.Status != runnerapi.StatusFailed || len(got) != 1 || !strings.HasSuffix(got[0], partialSuffix) {
		t.Fatalf("%s %v", run.Status, got)
	}
}

func TestSnapshotsNeedHardLinks(t *testing.T) {
	r := newRig(t)
	data := r.plug("usb", "exfat", 1e12)
	if err := r.e.Trust(context.Background(), "uuid-usb", "usb", false); err != nil {
		t.Fatal(err)
	}
	r.plan("usb", "", copyOther+snapStep)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || run.Reason != runnerapi.CodeNoHardLinks || exists(data+"/Other") || exists(data+"/Snap") {
		t.Fatalf("%+v", run)
	}
}

func TestRenderChecksTheMachine(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	tmpl := "template: 1\nname: T\nfields:\n  - {id: c, label: C, type: container}\n  - {id: d, label: D, type: drive}\n" +
		"plan:\n  version: 1\n  name: P\n  target: {trusted_drives: ['${d}']}\n  steps:\n    - {name: S, type: container_stop, container: '${c}'}\n    - {name: T, type: container_start, container: '${c}'}\n"
	out, err := r.e.Render(context.Background(), []byte(tmpl), map[string]string{"c": "self", "d": "nope"})
	if err != nil || len(out.Errors) != 2 || out.YAML != "" || out.Validation != nil {
		t.Fatalf("%v %+v", err, out)
	}
	out, err = r.e.Render(context.Background(), []byte(tmpl), map[string]string{"c": "app", "d": "larder"})
	if err != nil || len(out.Errors) != 0 || out.Validation == nil || !out.Validation.Valid {
		t.Fatalf("%v %+v", err, out)
	}
}

func TestMaintenanceAppsMatchThePlanList(t *testing.T) {
	var names []string
	for name := range maintenanceApps {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := slices.Sorted(slices.Values(plan.MaintenanceApps)); !slices.Equal(names, want) {
		t.Fatalf("%v != %v", names, want)
	}
}

func TestUnflushedCopyIsNotComplete(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "", snapStep)
	r.e.syncFS = func(string) error { return errors.New("input/output error") }
	run := r.run()
	if run.Status != runnerapi.StatusFailed || !strings.Contains(r.log(run.ID), "could not be written to the drive") {
		t.Fatalf("%+v\n%s", run, r.log(run.ID))
	}
	for _, name := range snapshots(t, data) {
		if !strings.HasSuffix(name, partialSuffix) {
			t.Errorf("an unflushed snapshot got its final name: %s", name)
		}
	}
}
