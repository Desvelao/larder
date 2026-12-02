package runner

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"server-backup/internal/drive"
	"server-backup/internal/runnerapi"
)

const uuid = "uuid-larder"

func (r *rig) job(start *runnerapi.Job, err error) *runnerapi.Job {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
	r.e.Wait()
	jobs, err := r.e.Jobs()
	if err != nil {
		r.t.Fatal(err)
	}
	for _, j := range jobs {
		if j.ID == start.ID {
			return &j
		}
	}
	r.t.Fatal("job not recorded")
	return nil
}

func (r *rig) restore(paths ...string) *runnerapi.Job {
	r.t.Helper()
	return r.job(r.e.Restore(context.Background(), runnerapi.RestoreRequest{UUID: uuid, Paths: paths, StartedBy: "tester"}))
}

func (r *rig) restoreTest() *runnerapi.Job {
	r.t.Helper()
	return r.job(r.e.RestoreTest(context.Background(), runnerapi.RestoreTestRequest{UUID: uuid, Plan: "test"}))
}

func (r *rig) jobLog(id string) string {
	chunk, err := r.e.JobLog(id, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	return chunk.Text
}

// backedUp returns a rig whose drive holds one finished backup.
func backedUp(t *testing.T, steps string) (*rig, string) {
	t.Helper()
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "", steps)
	if run := r.run(); run.Status != runnerapi.StatusCompleted {
		t.Fatalf("%+v\n%s", run, r.log(run.ID))
	}
	return r, data
}

func TestRestoreNeverTouchesLiveData(t *testing.T) {
	r, data := backedUp(t, defaultSteps)
	// The live data has moved on since the backup.
	write(t, r.root+"/documents/a.txt", "live version, newer")
	live := tree(t, r.root+"/documents")
	before := tree(t, data)

	job := r.restore("Documents", "Other/c.txt", "Documents/sub") // the last is inside the first
	if job.Status != runnerapi.StatusCompleted || len(job.Items) != 2 || job.Files != 3 {
		t.Fatalf("%+v\n%s", job, r.jobLog(job.ID))
	}
	if filepath.Dir(job.Target) != r.root+"/restored" {
		t.Fatalf("restored to %s", job.Target)
	}
	if read(t, job.Target+"/Documents/a.txt") != "alpha" || read(t, job.Target+"/Other/c.txt") != "gamma" ||
		read(t, job.Target+"/Documents/sub/b with space.txt") != "beta" {
		t.Error("restored content is wrong")
	}
	if fmt.Sprint(live) != fmt.Sprint(tree(t, r.root+"/documents")) {
		t.Error("live data changed")
	}
	if fmt.Sprint(before) != fmt.Sprint(tree(t, data)) {
		t.Error("the drive changed")
	}
	// A second restore of the same file goes into its own folder.
	write(t, job.Target+"/Other/c.txt", "edited after restoring")
	second := r.restore("Other/c.txt")
	if second.Target == job.Target || read(t, job.Target+"/Other/c.txt") != "edited after restoring" {
		t.Error("an earlier restore was overwritten")
	}
}

func TestRestoreRejectsUnsafeRequests(t *testing.T) {
	r, data := backedUp(t, defaultSteps)
	ctx := context.Background()
	if err := os.Symlink(r.root, data+"/link"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"", "..", "../x", "Documents/../../x", "/etc/passwd", "nope", "link", "link/documents"} {
		if _, err := r.e.Restore(ctx, runnerapi.RestoreRequest{UUID: uuid, Paths: []string{p}}); err == nil {
			t.Errorf("restore of %q was accepted", p)
			r.e.Wait()
		}
		if p != "" {
			if _, err := r.e.Browse(ctx, uuid, p); err == nil {
				t.Errorf("browsing %q was accepted", p)
			}
		}
	}
	if _, err := r.e.Restore(ctx, runnerapi.RestoreRequest{UUID: uuid}); err == nil {
		t.Error("empty selection accepted")
	}
	if jobs, _ := r.e.Jobs(); len(jobs) != 0 {
		t.Errorf("rejected requests created jobs: %+v", jobs)
	}
	// A link inside a restored folder is not recreated.
	if err := os.Symlink("/etc/passwd", data+"/Other/sneaky"); err != nil {
		t.Fatal(err)
	}
	job := r.restore("Other")
	if _, err := os.Lstat(job.Target + "/Other/sneaky"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("link restored: %v", err)
	}
	// The restore folder must not be a link to somewhere else.
	if err := os.RemoveAll(r.root + "/restored"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.root+"/documents", r.root+"/restored"); err != nil {
		t.Fatal(err)
	}
	if job := r.restore("Other"); job.Status != runnerapi.StatusFailed {
		t.Errorf("restored through a link: %+v", job)
	}
}

func TestUntrustedDriveCannotBeBrowsed(t *testing.T) {
	r := newRig(t)
	data := r.plug("stranger", "ext4", 0)
	write(t, data+"/x", "y")
	_, err := r.e.Browse(context.Background(), "uuid-stranger", "")
	wantCode(t, err, runnerapi.CodeUntrustedDrive)
	_, err = r.e.Restore(context.Background(), runnerapi.RestoreRequest{UUID: "uuid-stranger", Paths: []string{"x"}})
	wantCode(t, err, runnerapi.CodeUntrustedDrive)
	if s := r.e.Status(context.Background()); s.Drives[0].MountPoint != "" {
		t.Error("the drive was mounted")
	}
}

func TestBrowse(t *testing.T) {
	r, _ := backedUp(t, defaultSteps)
	list, err := r.e.Browse(context.Background(), uuid, "Documents/")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range list.Entries {
		names = append(names, x.Kind+":"+x.Name)
	}
	if list.Path != "Documents" || !slices.Equal(names, []string{"folder:sub", "file:a.txt"}) {
		t.Errorf("%q %v", list.Path, names)
	}
}

func TestOneThingAtATimeWithJobs(t *testing.T) {
	r := newRig(t, func(c *Config) { c.BWLimitKBps = 200 })
	data := r.trusted("larder")
	write(t, data+"/big/file.bin", strings.Repeat("x", 4<<20))
	r.plan("larder", "", defaultSteps)
	ctx := context.Background()
	if _, err := r.e.Restore(ctx, runnerapi.RestoreRequest{UUID: uuid, Paths: []string{"big"}}); err != nil {
		t.Fatal(err)
	}
	_, err := r.e.Start(ctx, runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeBusy)
	_, err = r.e.Restore(ctx, runnerapi.RestoreRequest{UUID: uuid, Paths: []string{"big"}})
	wantCode(t, err, runnerapi.CodeBusy)
	wantCode(t, r.e.Eject(ctx, uuid), runnerapi.CodeBusy)
	wantCode(t, r.e.RemoveDrive("larder"), runnerapi.CodeBusy)
	time.Sleep(300 * time.Millisecond)
	if err := r.e.Stop(); err != nil {
		t.Fatal(err)
	}
	r.e.Wait()
	if j := r.e.currentJob(); j.Status != runnerapi.StatusStopped {
		t.Fatalf("%+v", j)
	}
	// Unplugging interrupts, and writes nothing where the drive was.
	if _, err := r.e.Restore(ctx, runnerapi.RestoreRequest{UUID: uuid, Paths: []string{"big"}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := os.Rename(r.drives+"/plugged/larder", r.base+"/pulled"); err != nil {
		t.Fatal(err)
	}
	r.e.Wait()
	if j := r.e.currentJob(); j.Status != runnerapi.StatusInterrupted {
		t.Fatalf("%+v", j)
	}
}

// Acceptance: a dry run matches the real run's counts.
func TestDryRunMatchesRealRun(t *testing.T) {
	steps := "  - {name: DB, type: postgres_dump, container: db, database: immich, dest: db}\n" + defaultSteps
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "stop_on_error: false", steps)
	// Conflicts and newer files must not be counted.
	write(t, r.root+"/documents/clash/inner.txt", "x")
	write(t, data+"/Documents/clash", "a file where the server has a folder")
	write(t, r.root+"/other/newer.txt", "old")
	write(t, data+"/Other/newer.txt", "newer on the drive")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(data+"/Other/newer.txt", future, future); err != nil {
		t.Fatal(err)
	}
	check := func(label string) {
		t.Helper()
		dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
		if err != nil {
			t.Fatal(err)
		}
		run := r.run()
		for i, s := range dry.Steps {
			got := run.Steps[i]
			if s.Added != got.FilesAdded || s.Updated != got.FilesUpdated {
				t.Errorf("%s, step %s: dry run %d+%d, real %d+%d", label, s.Name, s.Added, s.Updated, got.FilesAdded, got.FilesUpdated)
			}
			if s.Type == "copy" {
				var adds, updates int
				for _, c := range s.Changes {
					if c.Action == "add" {
						adds++
					} else {
						updates++
					}
					if _, err := os.Stat(data + "/" + c.Path); err != nil {
						t.Errorf("%s: listed change %q was not written", label, c.Path)
					}
				}
				if adds != s.Added || updates != s.Updated {
					t.Errorf("%s, step %s: list %d+%d, counts %d+%d", label, s.Name, adds, updates, s.Added, s.Updated)
				}
			}
		}
	}
	check("first run")
	later := time.Now().Add(time.Minute)
	write(t, r.root+"/documents/a.txt", "changed and longer")
	if err := os.Chtimes(r.root+"/documents/a.txt", later, later); err != nil {
		t.Fatal(err)
	}
	write(t, r.root+"/documents/brand-new.txt", "new")
	check("second run")
}

func TestLongChangeListsAreTruncated(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	for i := range maxChanges + 7 {
		write(t, fmt.Sprintf("%s/other/many/%04d", r.root, i), "x")
	}
	r.plan("larder", "", "  - {name: Other, type: copy, source: $ROOT/other, dest: Other}\n")
	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if s := dry.Steps[0]; s.Added != maxChanges+8 || len(s.Changes) != maxChanges || !s.Truncated {
		t.Fatalf("%d added, %d listed, truncated %v", s.Added, len(s.Changes), s.Truncated)
	}
}

const testSteps = "  - {name: DB, type: postgres_dump, container: db, database: immich, dest: db}\n" +
	"  - {name: Lite, type: sqlite_snapshot, source: $ROOT/other/app.db, dest: lite}\n" + defaultSteps

// Acceptance: a restore test records pass or fail.
func TestRestoreTestRecordsPassAndFail(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	db, err := sql.Open("sqlite", r.root+"/other/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE t(v)"); err != nil {
		t.Fatal(err)
	}
	r.plan("larder", "", testSteps)
	r.run()

	job := r.restoreTest()
	if job.Result != runnerapi.ResultPassed || len(job.Items) != 4 {
		t.Fatalf("%+v\n%s", job, r.jobLog(job.ID))
	}
	if len(r.docker.loaded) != 1 || r.docker.loaded[0] != r.docker.dump {
		t.Errorf("loaded %q", r.docker.loaded)
	}
	if len(r.docker.removed) != 1 || !slices.Equal(r.docker.created, r.docker.removed) {
		t.Errorf("scratch containers: made %v, removed %v", r.docker.created, r.docker.removed)
	}
	if left, _ := os.ReadDir(r.root + "/restored"); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}

	// Changed originals do not fail the test.
	write(t, r.root+"/documents/a.txt", "edited since the backup")
	if job := r.restoreTest(); job.Result != runnerapi.ResultPassed || !strings.Contains(job.Items[0].Detail+job.Items[1].Detail+job.Items[2].Detail, "original changed") {
		t.Fatalf("%+v", job.Items)
	}

	// Silent corruption on the drive: same size and time, other bytes.
	info, _ := os.Stat(data + "/Other/c.txt")
	write(t, data+"/Other/c.txt", "gammX")
	if err := os.Chtimes(data+"/Other/c.txt", info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	job = r.restoreTest()
	if job.Result != runnerapi.ResultFailed || job.Status != runnerapi.StatusCompleted {
		t.Fatalf("%+v\n%s", job, r.jobLog(job.ID))
	}
	write(t, data+"/Other/c.txt", "gamma")

	// A dump that does not load.
	r.docker.loadError = errors.New("psql exited with status 3: syntax error")
	removed := len(r.docker.removed)
	if job := r.restoreTest(); job.Result != runnerapi.ResultFailed || !strings.Contains(job.Items[2].Detail+job.Items[3].Detail, "does not load") {
		t.Fatalf("%+v", job.Items)
	}
	if len(r.docker.removed) != removed+1 {
		t.Error("the scratch container of a failed test was not removed")
	}
	r.docker.loadError = nil

	// A damaged dump never reaches a database.
	dumps, _ := filepath.Glob(data + "/db/*.sql.gz")
	write(t, dumps[len(dumps)-1], "damaged")
	loaded := len(r.docker.loaded)
	job = r.restoreTest()
	if job.Result != runnerapi.ResultFailed || len(r.docker.loaded) != loaded {
		t.Fatalf("%+v", job)
	}
	// The results are kept on the server.
	var stored runnerapi.Job
	if err := json.Unmarshal([]byte(read(t, r.root+"/config/jobs/"+job.ID+".json")), &stored); err != nil || stored.Result != "failed" {
		t.Errorf("%v %+v", err, stored)
	}
}

func TestRestoreTestOnEmptyDriveFails(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.plan("larder", "", defaultSteps)
	if job := r.restoreTest(); job.Result != runnerapi.ResultFailed {
		t.Fatalf("%+v", job)
	}
}

// After a disaster the sources are gone; the drive must still be testable.
func TestRestoreTestWithoutSources(t *testing.T) {
	r, _ := backedUp(t, defaultSteps)
	if err := os.RemoveAll(r.root + "/documents"); err != nil {
		t.Fatal(err)
	}
	job := r.restoreTest()
	if job.Result != runnerapi.ResultPassed {
		t.Fatalf("%+v\n%s", job, r.jobLog(job.ID))
	}
	// But a plan with a forbidden rule is still refused.
	r.plan("larder", "", "  - {name: a, type: copy, source: /etc, dest: x}\n")
	_, err := r.e.RestoreTest(context.Background(), runnerapi.RestoreTestRequest{UUID: uuid, Plan: "test"})
	wantCode(t, err, runnerapi.CodeInvalidPlan)
}

func TestJobsRecoverAfterRestart(t *testing.T) {
	r := newRig(t)
	r.e.saveJob(&runnerapi.Job{ID: "20260101-000000-abcdef", Kind: runnerapi.JobRestoreTest, Status: runnerapi.StatusRunning})
	write(t, r.root+"/restored/.restore-test-20260101-000000-abcdef/file-0", "x")
	write(t, r.root+"/restored/20260101-000000-abcdef-usb/keep", "x")
	e, err := New(r.cfg, drive.NewFake(r.drives), r.docker)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := e.Jobs()
	if err != nil || jobs[0].Status != runnerapi.StatusInterrupted || jobs[0].Result != "" {
		t.Fatalf("%v %+v", err, jobs)
	}
	left, _ := filepath.Glob(r.root + "/restored/*")
	hidden, _ := filepath.Glob(r.root + "/restored/.*")
	if len(left) != 1 || len(hidden) != 0 {
		t.Errorf("left %v %v", left, hidden)
	}
}

func TestFailingDriveNeedsAcceptance(t *testing.T) {
	r := newRig(t)
	r.plug("sick", "ext4", 0)
	write(t, r.drives+"/plugged/sick/drive.json",
		`{"uuid":"uuid-sick","label":"SICK","fstype":"ext4","size_bytes":1000,"smart":{"smart_status":{"passed":false},"temperature":{"current":41}}}`)
	ctx := context.Background()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := r.e.Status(ctx)
		if h := s.Drives[0].Health; h != nil {
			if h.Status != drive.HealthFailing || s.Drives[0].MountPoint != "" {
				t.Fatalf("%+v", s.Drives[0])
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no health reading")
		}
		time.Sleep(20 * time.Millisecond)
	}
	wantCode(t, r.e.Trust(ctx, "uuid-sick", "sick", false), runnerapi.CodeDriveFailing)
	if list, _ := r.e.trust.List(); len(list) != 0 {
		t.Fatal("trusted anyway")
	}
	if err := r.e.Trust(ctx, "uuid-sick", "sick", true); err != nil {
		t.Fatal(err)
	}
}
