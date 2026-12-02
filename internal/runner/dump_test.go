package runner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"server-backup/internal/docker"
	"server-backup/internal/drive"
	"server-backup/internal/plan"
)

func TestDumpIsNeverNamedWithoutItsChecksum(t *testing.T) {
	dir := t.TempDir()
	produce := func(tmp string) error { return os.WriteFile(tmp, []byte("data"), 0o644) }
	first, err := newArtifact(context.Background(), dir, "x", ".sql.gz", produce)
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, first.path+".sha256"); !strings.HasPrefix(got, first.sha256) {
		t.Fatalf("%q", got)
	}
	// A checksum on its own is never overwritten.
	if err := os.Remove(first.path); err != nil {
		t.Fatal(err)
	}
	second, err := newArtifact(context.Background(), dir, "x", ".sql.gz", produce)
	if err != nil || second.path == first.path {
		t.Fatalf("%v %v", second.path, err)
	}

	// The checksum cannot be written: no dump may appear.
	dir = t.TempDir()
	_, err = newArtifact(context.Background(), dir, "x", ".sql.gz", func(tmp string) error {
		if err := os.Mkdir(strings.TrimSuffix(tmp, ".part")+".sha256.part", 0o755); err != nil {
			return err
		}
		return produce(tmp)
	})
	left, _ := filepath.Glob(filepath.Join(dir, "*.sql.gz"))
	if err == nil || len(left) != 0 {
		t.Fatalf("%v %v", left, err)
	}
}

func TestReportUnfinished(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"x-20260101-000000.sql.gz.part", "x-20260101-000000.sql.gz.sha256.part",
		"x-20260101-000000.sql.gz", "mine.part"} {
		write(t, filepath.Join(dir, name), "x")
	}
	var said []string
	reportUnfinished(dir, "x", ".sql.gz", func(f string, args ...any) { said = append(said, fmt.Sprintf(f, args...)) })
	if len(said) != 2 {
		t.Fatalf("%v", said)
	}
}

func TestStopWhileHashingLeavesNoDump(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	_, err := newArtifact(ctx, dir, "x", ".sql.gz", func(tmp string) error {
		cancel() // after the dump is written, before it is hashed
		return os.WriteFile(tmp, []byte("data"), 0o644)
	})
	left, _ := os.ReadDir(dir)
	if !errors.Is(err, context.Canceled) || len(left) != 0 {
		t.Fatalf("%v %v", err, left)
	}
}

func TestRetentionPreviewEastOfUTC(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("east", 10*60*60)
	t.Cleanup(func() { time.Local = old })
	dir := t.TempDir()
	s := plan.Step{Type: plan.TypePostgresDump, Database: "x", Retention: &plan.Retention{KeepLast: 1}}
	// A dump made an hour ago is older than the one a run would make now.
	name := "x-" + time.Now().Add(-time.Hour).Format(stampLayout) + ".sql.gz"
	write(t, filepath.Join(dir, name), "dump")
	write(t, filepath.Join(dir, name+".sha256"), "sum")
	got, err := previewRemovals(drive.Drive{MountPoint: dir}, dir, true, s)
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestSameFileSystem(t *testing.T) {
	dir := t.TempDir()
	if !sameFileSystem(dir, t.TempDir()) {
		t.Error("two folders of one file system")
	}
	if sameFileSystem(dir, "/proc") || sameFileSystem(dir, dir+"/missing") {
		t.Error("another file system, or none, taken for the same")
	}
}

func TestJobListIsBoundedAndSurvivesABadRecord(t *testing.T) {
	r := newRig(t)
	for i := range maxListed + 5 {
		id := fmt.Sprintf("20260101-000000-%06x", i)
		write(t, filepath.Join(r.e.jobsDir(), id+".json"), `{"id":"`+id+`"}`)
	}
	// A folder with a record's name cannot be read.
	if err := os.Mkdir(filepath.Join(r.e.jobsDir(), "20270101-000000-000000.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	jobs, err := r.e.Jobs()
	if err != nil || len(jobs) != maxListed-1 || jobs[0].ID != fmt.Sprintf("20260101-000000-%06x", maxListed+4) {
		t.Fatalf("%d %v", len(jobs), err)
	}
}

func TestSyncFilesystem(t *testing.T) {
	dir := t.TempDir()
	if err := syncFilesystem(dir); err != nil {
		t.Error(err)
	}
	if err := syncFilesystem(dir + "/missing"); err == nil {
		t.Error("a missing folder cannot be flushed")
	}
}

func TestCredentialsFromFiles(t *testing.T) {
	r := newRig(t)
	r.docker.files = map[string]string{"/run/secrets/pw": "s3cret\n", "/run/secrets/user": "app"}
	ctx := context.Background()
	c := docker.Container{ID: "1", Env: map[string]string{
		"POSTGRES_PASSWORD_FILE": "/run/secrets/pw", "POSTGRES_USER_FILE": "/run/secrets/user"}}
	d, err := r.e.dumpFor(ctx, plan.Step{Type: plan.TypePostgresDump, Database: "x"}, c)
	if err != nil || !slices.Contains(d.argv, "--username=app") || !slices.Equal(d.env, []string{"PGPASSWORD=s3cret"}) {
		t.Fatalf("%v %+v", err, d)
	}
	if c.Env["POSTGRES_PASSWORD"] != "" {
		t.Error("the inspected container was changed")
	}
	// A plain variable wins over its _FILE variant.
	c.Env["POSTGRES_PASSWORD"] = "plain"
	if d, err := r.e.dumpFor(ctx, plan.Step{Type: plan.TypePostgresDump, Database: "x"}, c); err != nil || d.env[0] != "PGPASSWORD=plain" {
		t.Errorf("%v %+v", err, d)
	}
	c.Env = map[string]string{"MARIADB_ROOT_PASSWORD_FILE": "/run/secrets/missing"}
	if _, err := r.e.dumpFor(ctx, plan.Step{Type: plan.TypeMySQLDump, Database: "x"}, c); err == nil || !strings.Contains(err.Error(), "MARIADB_ROOT_PASSWORD_FILE") {
		t.Errorf("unreadable secret: %v", err)
	}
	r.docker.files["/run/secrets/big"] = strings.Repeat("x", maxSecret+1)
	c.Env = map[string]string{"MYSQL_PASSWORD_FILE": "/run/secrets/big"}
	if _, err := r.e.dumpFor(ctx, plan.Step{Type: plan.TypeMySQLDump, Database: "x"}, c); err == nil {
		t.Error("an oversized secret was used")
	}
}

func TestSQLiteSnapshotOfABusyDatabaseFinishes(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "busy.db")
	db, err := sql.Open("sqlite", sqliteURI(source, ""))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA page_size = 1024", "CREATE TABLE t (v BLOB)",
		"WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 5000) INSERT INTO t SELECT randomblob(800) FROM n"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	// Every step is followed by a write, which restarts the copy.
	var writes int
	var last uint64
	art, err := sqliteSnapshot(context.Background(), source, dir, func(n uint64) {
		last = n
		writes++
		if _, err := db.Exec("INSERT INTO t VALUES (randomblob(10))"); err != nil {
			t.Error(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if writes > 2*sqliteMaxRestarts+2 {
		t.Errorf("%d steps", writes)
	}
	info, err := os.Stat(art.path)
	if err != nil || last != uint64(info.Size()) {
		t.Errorf("progress %d, file %v %v", last, info.Size(), err)
	}
}
