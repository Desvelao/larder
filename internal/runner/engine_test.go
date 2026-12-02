package runner

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"server-backup/internal/docker"
	"server-backup/internal/drive"
	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

type fakeDocker struct {
	dump string // output of pg_dump
	fail bool
	hang bool // dumps never end by themselves

	hooks fakeHooks
	// files are what cat reads inside a container
	files map[string]string

	// restore tests
	loadError        error
	loaded           []string
	created, removed []string
}

func (f *fakeDocker) ExecInput(_ context.Context, _ string, _, _ []string, in io.Reader) error {
	data, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	f.loaded = append(f.loaded, string(data))
	return f.loadError
}

func (f *fakeDocker) Create(_ context.Context, s docker.Spec) (string, error) {
	f.created = append(f.created, s.Name)
	return s.Name, nil
}

func (f *fakeDocker) Remove(_ context.Context, id string) error {
	f.removed = append(f.removed, id)
	return nil
}

func (f *fakeDocker) ListLabelled(context.Context, string) ([]string, error) { return nil, nil }

func (f *fakeDocker) List(context.Context) ([]docker.Summary, error) {
	return []docker.Summary{{Name: "db", State: "running", Status: "Up"}}, nil
}

func (f *fakeDocker) Inspect(_ context.Context, name string) (docker.Container, error) {
	if c, ok := f.hookContainer(name); ok {
		return c, nil
	}
	if name != "db" {
		return docker.Container{}, docker.ErrNotFound
	}
	return docker.Container{ID: "1", Running: true, Env: map[string]string{}}, nil
}

func (f *fakeDocker) Exec(ctx context.Context, _ string, argv, _ []string, out io.Writer) error {
	if argv[0] == "psql" {
		_, err := fmt.Fprintln(out, "1000")
		return err
	}
	if argv[0] == "pg_isready" {
		return nil
	}
	if argv[0] == "cat" {
		data, ok := f.files[argv[len(argv)-1]]
		if !ok {
			return errors.New("cat exited with status 1: no such file")
		}
		_, err := io.WriteString(out, data)
		return err
	}
	if f.hang {
		<-ctx.Done()
		return ctx.Err()
	}
	if f.fail {
		return errors.New("pg_dump exited with status 1: boom")
	}
	_, err := io.WriteString(out, f.dump)
	return err
}

type rig struct {
	t      *testing.T
	base   string
	root   string
	drives string
	e      *Engine
	docker *fakeDocker
	cfg    Config
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newRig(t *testing.T, opts ...func(*Config)) *rig {
	t.Helper()
	base := t.TempDir()
	r := &rig{t: t, base: base, root: filepath.Join(base, "data"), drives: filepath.Join(base, "drives"),
		docker: &fakeDocker{dump: "CREATE TABLE x();\n-- PostgreSQL database dump complete\n"}}
	write(t, r.root+"/documents/a.txt", "alpha")
	write(t, r.root+"/documents/sub/b with space.txt", "beta")
	write(t, r.root+"/documents/skip.tmp", "temp")
	write(t, r.root+"/other/c.txt", "gamma")
	if err := os.MkdirAll(r.root+"/config/plans", 0o755); err != nil {
		t.Fatal(err)
	}
	r.cfg = Config{DataDir: r.root, ConfigDir: r.root + "/config", PollInterval: 20 * time.Millisecond}
	for _, o := range opts {
		o(&r.cfg)
	}
	e, err := New(r.cfg, drive.NewFake(r.drives), r.docker)
	if err != nil {
		t.Fatal(err)
	}
	r.e = e
	// A temporary folder shares its file system with the whole machine, so a
	// real flush takes as long as everything else being written there.
	e.syncFS = func(string) error { return nil }
	t.Cleanup(e.Shutdown)
	return r
}

func (r *rig) plug(id, fstype string, free uint64) (data string) {
	r.t.Helper()
	dir := filepath.Join(r.drives, "plugged", id)
	info, _ := json.Marshal(drive.FakeInfo{UUID: "uuid-" + id, Label: strings.ToUpper(id), FSType: fstype, SizeBytes: 2e12, FreeBytes: free})
	write(r.t, dir+"/drive.json", string(info))
	if err := os.MkdirAll(dir+"/data", 0o755); err != nil {
		r.t.Fatal(err)
	}
	return dir + "/data"
}

func (r *rig) trusted(id string) string {
	r.t.Helper()
	data := r.plug(id, "ext4", 1e12)
	if err := r.e.Trust(context.Background(), "uuid-"+id, id, false); err != nil {
		r.t.Fatal(err)
	}
	return data
}

const defaultSteps = `  - {name: Documents, type: copy, source: $ROOT/documents, dest: Documents/, exclude: ["*.tmp"]}
  - {name: Other, type: copy, source: $ROOT/other, dest: Other/}
  - {name: Verify, type: verify, sample_files: 50}
`

func (r *rig) plan(drives, checks, steps string) {
	r.t.Helper()
	doc := "version: 1\nname: Test plan\ntarget: {trusted_drives: [" + drives + "]}\nchecks: {" + checks + "}\nsteps:\n" + steps
	write(r.t, r.root+"/config/plans/test.yaml", strings.ReplaceAll(doc, "$ROOT", r.root))
}

func (r *rig) start() *runnerapi.Run {
	r.t.Helper()
	run, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test", StartedBy: "tester"})
	if err != nil {
		var apiError *runnerapi.Error
		if errors.As(err, &apiError) {
			r.t.Fatalf("start: %v %+v", err, apiError.Issues)
		}
		r.t.Fatalf("start: %v", err)
	}
	return run
}

func (r *rig) run() *runnerapi.Run {
	r.t.Helper()
	run := r.start()
	r.e.Wait()
	done, err := r.e.Run(run.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return done
}

func (r *rig) log(id string) string {
	chunk, err := r.e.Log(id, 0)
	if err != nil {
		r.t.Fatal(err)
	}
	return chunk.Text
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	var e *runnerapi.Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("expected error %q, got %v", code, err)
	}
}

// tree describes every entry below dir: kind, content and modification time.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		desc := fmt.Sprintf("%v %d", info.Mode(), info.ModTime().UnixNano())
		if d.Type().IsRegular() {
			desc += fmt.Sprintf(" %x", sha256.Sum256([]byte(read(t, path))))
		}
		out[strings.TrimPrefix(path, dir)] = desc
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFullRun(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "min_free_after: 1GB", "  - {name: DB, type: postgres_dump, container: db, database: immich, dest: Databases/immich/}\n"+defaultSteps)
	run := r.run()
	if run.Status != runnerapi.StatusCompleted {
		t.Fatalf("status %s: %s\n%s", run.Status, run.Error, r.log(run.ID))
	}
	if run.FilesAdded != 4 || run.FilesUpdated != 0 || run.FilesDeleted != 0 || run.Percent != 100 {
		t.Errorf("totals: %+v", run)
	}
	if read(t, data+"/Documents/sub/b with space.txt") != "beta" || read(t, data+"/Other/c.txt") != "gamma" {
		t.Error("files were not copied")
	}
	if _, err := os.Stat(data + "/Documents/skip.tmp"); !errors.Is(err, fs.ErrNotExist) {
		t.Error("excluded file was copied")
	}
	dumps, _ := filepath.Glob(data + "/Databases/immich/immich-*.sql.gz")
	if len(dumps) != 1 {
		t.Fatalf("dumps: %v", dumps)
	}
	f, _ := os.Open(dumps[0])
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if body, _ := io.ReadAll(zr); string(body) != r.docker.dump {
		t.Errorf("dump content %q", body)
	}
	sum := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(read(t, dumps[0]))), filepath.Base(dumps[0]))
	if read(t, dumps[0]+".sha256") != sum {
		t.Error("wrong checksum file")
	}
	var manifest runnerapi.Run
	if err := json.Unmarshal([]byte(read(t, data+"/"+plan.ReservedDir+"/"+run.ID+"/manifest.json")), &manifest); err != nil || manifest.Status != "completed" {
		t.Errorf("manifest: %v %+v", err, manifest)
	}
	if !strings.Contains(read(t, data+"/"+plan.ReservedDir+"/"+run.ID+"/run.log"), "Lock acquired") {
		t.Error("log not written to the drive")
	}
	if v := run.Steps[3]; v.Detail != "5 files checked" { // 4 files minus excluded, plus the dump
		if v.Detail != "4 files checked" {
			t.Errorf("verify: %q", v.Detail)
		}
	}

	// A second run adds only what changed.
	write(t, r.root+"/documents/new.txt", "new")
	write(t, r.root+"/documents/a.txt", "alpha, revised")
	if err := os.Chtimes(r.root+"/documents/a.txt", time.Now().Add(time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil || !dry.Fits || dry.Steps[1].Files != 2 {
		t.Fatalf("dry run: %v %+v", err, dry)
	}
	run = r.run()
	if run.Steps[1].FilesAdded != 1 || run.Steps[1].FilesUpdated != 1 {
		t.Errorf("second run: %+v\n%s", run.Steps[1], r.log(run.ID))
	}
	if got, _ := filepath.Glob(data + "/Databases/immich/immich-*.sql.gz"); len(got) != 2 {
		t.Errorf("the earlier dump must be kept: %v", got)
	}
	runs, err := r.e.Runs()
	if err != nil || len(runs) != 2 {
		t.Fatalf("history: %v %d", err, len(runs))
	}
}

func TestNeverDeletesOrDowngrades(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "stop_on_error: false", defaultSteps)
	// Only on the drive: must survive.
	write(t, data+"/Documents/only-on-drive.txt", "keep")
	write(t, data+"/Documents/skip.tmp", "excluded but present")
	write(t, data+"/unrelated/file", "keep")
	// Newer on the drive: must not be replaced by the older server copy.
	write(t, data+"/Other/c.txt", "newer version on drive")
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(data+"/Other/c.txt", future, future); err != nil {
		t.Fatal(err)
	}
	// Kind conflicts, which rsync would otherwise resolve by deleting.
	write(t, r.root+"/documents/was-file/inner.txt", "x") // drive: file
	write(t, data+"/Documents/was-file", "precious file")
	write(t, r.root+"/documents/was-dir[1]", "x") // drive: empty folder, odd name
	if err := os.MkdirAll(data+"/Documents/was-dir[1]", 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, r.root+"/documents/was-link", "x") // drive: symlink
	if err := os.Symlink("only-on-drive.txt", data+"/Documents/was-link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", r.root+"/documents/link-over-file"); err != nil {
		t.Fatal(err)
	}
	write(t, data+"/Documents/link-over-file", "precious too")

	before := tree(t, data)
	run := r.run()
	after := tree(t, data)
	for path, desc := range before {
		got, ok := after[path]
		if !ok {
			t.Errorf("%s was deleted", path)
		} else if !strings.HasPrefix(desc, "d") && got != desc {
			t.Errorf("%s was changed: %s -> %s", path, desc, got)
		}
	}
	if run.Status != runnerapi.StatusFailed || !strings.Contains(run.Steps[0].Error, "4 item(s) not copied") {
		t.Errorf("conflicts must be reported: %s %q\n%s", run.Status, run.Steps[0].Error, r.log(run.ID))
	}
	// Everything without a conflict still arrives, and later steps still run.
	if read(t, data+"/Documents/a.txt") != "alpha" || run.Steps[1].State != runnerapi.StepDone || run.Steps[2].State != runnerapi.StepDone {
		t.Errorf("steps: %+v\n%s", run.Steps, r.log(run.ID))
	}
}

func TestUntrustedDriveIsUntouched(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.plan("larder", "", defaultSteps)
	if err := os.Rename(r.drives+"/plugged/larder", r.base+"/away"); err != nil {
		t.Fatal(err)
	}
	data := r.plug("stranger", "exfat", 0)
	write(t, data+"/holiday.jpg", "mine")
	before := tree(t, filepath.Dir(data))

	_, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeUntrustedDrive)
	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil || dry.DriveError == "" {
		t.Fatalf("dry run: %v %+v", err, dry)
	}
	s := r.e.Status(context.Background())
	if len(s.Drives) != 1 || s.Drives[0].TrustedName != "" || s.Drives[0].MountPoint != "" {
		t.Fatalf("an unknown drive must not be mounted: %+v", s.Drives)
	}
	// Trusting it records it without writing to it.
	if err := r.e.Trust(context.Background(), "uuid-stranger", "travel", false); err != nil {
		t.Fatal(err)
	}
	// It is now trusted, but still not named in the plan.
	_, err = r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeDriveNotInPlan)
	after := tree(t, filepath.Dir(data))
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Errorf("the drive was written to:\n%v\n%v", before, after)
	}
}

func TestInvalidPlanCannotStart(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.plan("larder", "", "  - {name: a, type: copy, source: /etc, dest: x}\n")
	_, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeInvalidPlan)
	_, err = r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "../../etc/passwd"})
	wantCode(t, err, runnerapi.CodeBadRequest)
	// Removing a drive makes plans that name it invalid.
	r.plan("larder", "", defaultSteps)
	if err := r.e.RemoveDrive("larder"); err != nil {
		t.Fatal(err)
	}
	_, err = r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeInvalidPlan)
	if runs, _ := r.e.Runs(); len(runs) != 0 {
		t.Errorf("rejected plans must not create runs: %+v", runs)
	}
}

// slow prepares a run that takes long enough to interfere with.
func slow(t *testing.T) (*rig, string) {
	r := newRig(t, func(c *Config) { c.BWLimitKBps = 200 })
	data := r.trusted("larder")
	write(t, r.root+"/documents/big.bin", strings.Repeat("x", 4<<20))
	r.plan("larder", "", defaultSteps)
	return r, data
}

func waitStep(t *testing.T, r *rig) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if run := r.e.currentRun(); run != nil && run.CurrentStep == 1 && run.BytesDone > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the copy never reported progress: %+v", r.e.currentRun())
}

func TestOneRunAtATimeAndStop(t *testing.T) {
	r, data := slow(t)
	run := r.start()
	waitStep(t, r)
	_, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeBusy)
	// Even another runner process is refused.
	other, err := New(r.cfg, drive.NewFake(r.drives), r.docker)
	if err != nil {
		t.Fatal(err)
	}
	_, err = other.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	wantCode(t, err, runnerapi.CodeBusy)
	wantCode(t, r.e.Eject(context.Background(), "uuid-larder"), runnerapi.CodeBusy)
	wantCode(t, r.e.RemoveDrive("larder"), runnerapi.CodeBusy)
	if got, _ := r.e.Run(run.ID); got.Status != runnerapi.StatusRunning {
		t.Fatalf("a second runner must not disturb the run: %+v", got)
	}

	started := time.Now()
	if err := r.e.Stop(); err != nil {
		t.Fatal(err)
	}
	r.e.Wait()
	if time.Since(started) > 5*time.Second {
		t.Error("stop took too long")
	}
	got, _ := r.e.Run(run.ID)
	if got.Status != runnerapi.StatusStopped || got.Steps[1].State != runnerapi.StepSkipped {
		t.Fatalf("%+v\n%s", got, r.log(run.ID))
	}
	if _, err := os.Stat(data + "/Documents/big.bin"); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a partial file must not appear under its real name")
	}
}

func TestUnplugInterrupts(t *testing.T) {
	r, _ := slow(t)
	run := r.start()
	waitStep(t, r)
	if err := os.Rename(r.drives+"/plugged/larder", r.base+"/pulled"); err != nil {
		t.Fatal(err)
	}
	r.e.Wait()
	got, _ := r.e.Run(run.ID)
	if got.Status != runnerapi.StatusInterrupted || got.Reason != runnerapi.CodeUnplugged {
		t.Fatalf("%+v\n%s", got, r.log(run.ID))
	}
	if _, err := os.Stat(r.drives + "/plugged/larder"); !errors.Is(err, fs.ErrNotExist) {
		t.Error("nothing may be written where the drive was")
	}
}

func TestNotEnoughSpace(t *testing.T) {
	r := newRig(t)
	data := r.plug("larder", "ext4", 1000)
	if err := r.e.Trust(context.Background(), "uuid-larder", "larder", false); err != nil {
		t.Fatal(err)
	}
	r.plan("larder", "min_free_after: 20GB", defaultSteps)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || run.Reason != runnerapi.CodeNoSpace {
		t.Fatalf("%+v", run)
	}
	if _, err := os.Stat(data + "/Documents"); !errors.Is(err, fs.ErrNotExist) {
		t.Error("nothing should have been copied")
	}
}

func TestStopOnError(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.docker.fail = true
	steps := "  - {name: DB, type: postgres_dump, container: db, database: immich, dest: db}\n" + defaultSteps
	r.plan("larder", "stop_on_error: true", steps)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || run.Steps[1].State != runnerapi.StepSkipped {
		t.Fatalf("%+v", run)
	}
	if left, _ := filepath.Glob(r.drives + "/plugged/larder/data/db/*"); len(left) != 0 {
		t.Errorf("failed dump left files behind: %v", left)
	}
	r.plan("larder", "stop_on_error: false", steps)
	run = r.run()
	if run.Status != runnerapi.StatusFailed || run.Steps[1].State != runnerapi.StepDone {
		t.Fatalf("%+v", run)
	}
}

func TestIncompleteDumpFails(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.docker.dump = "CREATE TABLE x();\n"
	r.plan("larder", "", "  - {name: DB, type: postgres_dump, container: db, database: immich, dest: db}\n")
	if run := r.run(); run.Status != runnerapi.StatusFailed || !strings.Contains(run.Error, "incomplete") {
		t.Fatalf("%+v", run)
	}
}

func TestSymlinkOnDriveCannotRedirectWrites(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	outside := r.base + "/outside"
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, data+"/Documents"); err != nil {
		t.Fatal(err)
	}
	r.plan("larder", "", defaultSteps)
	run := r.run()
	if run.Status != runnerapi.StatusFailed || !strings.Contains(run.Error, "symbolic link") {
		t.Fatalf("%+v", run)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("wrote outside the drive: %v", entries)
	}
}

func TestEject(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	ctx := context.Background()
	if s := r.e.Status(ctx); len(s.Drives) != 1 || s.Drives[0].MountPoint == "" || s.Drives[0].Free == 0 {
		t.Fatalf("trusted drive should be mounted: %+v", s.Drives)
	}
	if err := r.e.Eject(ctx, "uuid-larder"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s := r.e.Status(ctx)
		if len(s.Drives) != 0 || len(s.Ejected) != 1 || s.Trusted[0].Connected {
			t.Fatalf("%+v", s)
		}
	}
	if err := os.Rename(r.drives+"/unplugged/larder", r.drives+"/plugged/larder"); err != nil {
		t.Fatal(err)
	}
	if s := r.e.Status(ctx); len(s.Drives) != 1 || len(s.Ejected) != 0 {
		t.Fatalf("replugged: %+v", s)
	}
}

func TestSQLiteSnapshot(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	db, err := sql.Open("sqlite", r.root+"/other/app.db?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{"CREATE TABLE t(v)", "INSERT INTO t VALUES (1),(2),(3)"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// The connection stays open: rows are still only in the WAL file.
	r.plan("larder", "", "  - {name: S, type: sqlite_snapshot, source: $ROOT/other/app.db, dest: lite}\n  - {name: V, type: verify, sample_files: 5}\n")
	run := r.run()
	if run.Status != runnerapi.StatusCompleted {
		t.Fatalf("%+v\n%s", run, r.log(run.ID))
	}
	files, _ := filepath.Glob(data + "/lite/app-*.db")
	sort.Strings(files)
	if len(files) != 1 {
		t.Fatalf("%v", files)
	}
	copyDB, err := sql.Open("sqlite", sqliteURI(files[0], "mode=ro&immutable=1"))
	if err != nil {
		t.Fatal(err)
	}
	defer copyDB.Close()
	var sum int
	if err := copyDB.QueryRow("SELECT sum(v) FROM t").Scan(&sum); err != nil || sum != 6 {
		t.Fatalf("sum=%d %v", sum, err)
	}
}

func TestVerifyDetectsCorruption(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "", defaultSteps)
	r.run()
	// Same size and time, different bytes: silent corruption.
	info, _ := os.Stat(data + "/Other/c.txt")
	write(t, data+"/Other/c.txt", "gammX")
	if err := os.Chtimes(data+"/Other/c.txt", info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	run := r.run()
	if run.Status != runnerapi.StatusFailed || !strings.Contains(run.Error, "do not match") {
		t.Fatalf("%+v\n%s", run, r.log(run.ID))
	}
}

func TestRecoversInterruptedRuns(t *testing.T) {
	r := newRig(t)
	r.e.save(&runnerapi.Run{ID: "20260101-000000-abcdef", Status: runnerapi.StatusRunning,
		Steps: []runnerapi.RunStep{{State: runnerapi.StepRunning}}})
	e, err := New(r.cfg, drive.NewFake(r.drives), r.docker)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Run("20260101-000000-abcdef")
	if err != nil || got.Status != runnerapi.StatusInterrupted || got.Steps[0].State != runnerapi.StepFailed {
		t.Fatalf("%v %+v", err, got)
	}
}

func TestNewerFileOnDriveIsKeptAndReported(t *testing.T) {
	r := newRig(t)
	data := r.trusted("larder")
	r.plan("larder", "", "  - {name: Documents, type: copy, source: $ROOT/documents, dest: Documents/}\n")
	if run := r.run(); run.Status != runnerapi.StatusCompleted || len(run.Warnings) != 0 {
		t.Fatalf("%+v", run)
	}
	write(t, data+"/Documents/a.txt", "edited on the drive")
	future := time.Now().Add(48 * time.Hour)
	if err := os.Chtimes(data+"/Documents/a.txt", future, future); err != nil {
		t.Fatal(err)
	}
	write(t, r.root+"/documents/a.txt", "changed on the server")

	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil || !strings.Contains(dry.Steps[0].Note, "1 file(s) differ") || !strings.Contains(dry.Steps[0].Note, "a.txt") {
		t.Fatalf("dry run: %v %+v", err, dry.Steps)
	}
	run := r.run()
	if run.Status != runnerapi.StatusCompleted || len(run.Warnings) != 1 || !strings.Contains(run.Warnings[0], "newer") {
		t.Fatalf("%+v", run)
	}
	if read(t, data+"/Documents/a.txt") != "edited on the drive" || !strings.Contains(r.log(run.ID), "Documents/a.txt") {
		t.Errorf("newer file replaced or not logged\n%s", r.log(run.ID))
	}
}

func TestCaseCollisionsOnCaseInsensitiveDrive(t *testing.T) {
	r := newRig(t)
	data := r.plug("larder", "exfat", 1e12)
	if err := r.e.Trust(context.Background(), "uuid-larder", "larder", false); err != nil {
		t.Fatal(err)
	}
	write(t, r.root+"/documents/Photo.jpg", "one")
	write(t, r.root+"/documents/photo.jpg", "two")
	write(t, r.root+"/documents/Sub/x.txt", "three")
	r.plan("larder", "stop_on_error: false", "  - {name: Documents, type: copy, source: $ROOT/documents, dest: Documents/, exclude: [\"*.tmp\"]}\n")

	dry, err := r.e.DryRun(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err != nil || !strings.Contains(dry.Steps[0].Note, "differ only in case") {
		t.Fatalf("dry run: %v %+v", err, dry.Steps)
	}
	run := r.run()
	if run.Steps[0].State != runnerapi.StepFailed || !strings.HasSuffix(run.Steps[0].Error, ": photo.jpg, sub") {
		t.Fatalf("%+v\n%s", run.Steps[0], r.log(run.ID))
	}
	if read(t, data+"/Documents/Photo.jpg") != "one" || exists(data+"/Documents/photo.jpg") || read(t, data+"/Documents/Sub/x.txt") != "three" || exists(data+"/Documents/sub") {
		t.Errorf("wrong files copied")
	}
}

func TestClonedDrivesAreExplained(t *testing.T) {
	r := newRig(t)
	r.trusted("larder")
	r.plan("larder", "", defaultSteps)
	// A copy of the drive, made with a disk cloning tool.
	info, _ := json.Marshal(drive.FakeInfo{UUID: "uuid-larder", Label: "COPY", FSType: "ext4", SizeBytes: 2e12, FreeBytes: 1e12})
	write(t, r.drives+"/plugged/copy/drive.json", string(info))

	s := r.e.Status(context.Background())
	if len(s.Errors) != 1 || !strings.Contains(s.Errors[0], "Unplug one") || !strings.Contains(s.Errors[0], "COPY") {
		t.Fatalf("%+v", s.Errors)
	}
	_, err := r.e.Start(context.Background(), runnerapi.PlanRequest{Plan: "test"})
	if err == nil || !strings.Contains(err.Error(), "unplug one") {
		t.Errorf("start: %v", err)
	}
	if _, err := drive.Find(context.Background(), r.e.rawDrives, "uuid-larder"); !errors.Is(err, drive.ErrClone) || !errors.Is(err, drive.ErrNotConnected) {
		t.Errorf("find: %v", err)
	}
}
