package runner

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"server-backup/internal/plan"
)

func TestHostDumpFor(t *testing.T) {
	pg := plan.HostServer{Type: plan.HostPostgres, Socket: "/run/postgresql", User: "backup"}
	step := plan.Step{Type: plan.TypePostgresDump, Server: "main", Database: "app"}
	d, err := hostDumpFor(pg, step, "pw", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "pg_dump --host=/run/postgresql --no-password --username=backup --clean --if-exists --dbname=app"
	if got := strings.Join(d.argv, " "); got != want || strings.Join(d.env, " ") != "PGPASSWORD=pw" || d.marker != dumpMarker(step.Type) {
		t.Errorf("postgres: %q %v %q", got, d.env, d.marker)
	}
	pg.User = ""
	if d, _ := hostDumpFor(pg, step, "", nil); strings.Contains(strings.Join(d.argv, " "), "--username") || d.env != nil {
		t.Errorf("peer authentication: %v %v", d.argv, d.env)
	}

	my := plan.HostServer{Type: plan.HostMySQL, Socket: "/run/mysqld/mysqld.sock"}
	step = plan.Step{Type: plan.TypeMySQLDump, Server: "shop", Database: "shop"}
	none := func(string) (string, error) { return "", errors.New("not found") }
	d, _ = hostDumpFor(my, step, "", none)
	want = "mysqldump --protocol=socket --socket=/run/mysqld/mysqld.sock --user=root --single-transaction --routines --triggers --events --databases shop"
	if got := strings.Join(d.argv, " "); got != want || d.env != nil {
		t.Errorf("mysql as root: %q %v", got, d.env)
	}
	my.User = "backup"
	found := func(string) (string, error) { return "/usr/bin/mariadb-dump", nil }
	d, _ = hostDumpFor(my, step, "pw", found)
	if got := strings.Join(d.argv, " "); !strings.HasPrefix(got, "mariadb-dump ") || !strings.Contains(got, "--user=backup") ||
		!strings.Contains(got, "--no-tablespaces") || strings.Join(d.env, " ") != "MYSQL_PWD=pw" {
		t.Errorf("mariadb as a user: %q %v", got, d.env)
	}
}

func TestHostDumpUnknownServer(t *testing.T) {
	file := filepath.Join(t.TempDir(), "databases.yaml")
	write(t, file, "servers:\n  main: {type: postgres, socket: /nonexistent}\n")
	e := &Engine{cfg: Config{HostServersFile: file}}
	_, err := e.databaseDump(context.Background(), plan.Step{Type: plan.TypePostgresDump, Server: "other", Database: "app"}, t.TempDir(), func(uint64) {})
	if err == nil || !strings.Contains(err.Error(), "not listed") {
		t.Errorf("unknown server: %v", err)
	}
}

// hostServersFile writes a databases file for the servers whose sockets the
// test container can reach (./dev.sh test shares them).
func hostServersFile(t *testing.T) string {
	t.Helper()
	pg, my := os.Getenv("TEST_HOST_POSTGRES_SOCKET"), os.Getenv("TEST_HOST_MARIADB_SOCKET")
	if pg == "" || my == "" {
		t.Skip("set TEST_HOST_POSTGRES_SOCKET and TEST_HOST_MARIADB_SOCKET")
	}
	dir := t.TempDir()
	pw := filepath.Join(dir, "maria-password")
	if err := os.WriteFile(pw, []byte("rootpw\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "databases.yaml")
	write(t, file, "servers:\n"+
		"  pg: {type: postgres, socket: "+pg+", user: postgres, test_image: postgres:16-alpine}\n"+
		"  maria: {type: mysql, socket: "+my+", password_file: "+pw+"}\n")
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// Dumps of servers reached over their sockets with the clients installed in
// the test container, as the runner reaches database servers on the host.
func TestRealHostDumps(t *testing.T) {
	file := hostServersFile(t)
	d, mariadb := realDocker(t, "TEST_MARIADB_CONTAINER")
	execIn(t, d, mariadb, "mariadb", "--user=root", "appdb", "--execute=CREATE TABLE IF NOT EXISTS t(v int); INSERT INTO t VALUES (4343)")
	e := &Engine{cfg: Config{HostServersFile: file}}
	ctx := context.Background()

	art, err := e.databaseDump(ctx, plan.Step{Type: plan.TypePostgresDump, Server: "pg", Database: "immich"}, t.TempDir(), func(uint64) {})
	if err != nil {
		t.Fatal(err)
	}
	if sql := gunzip(t, art.path); !strings.Contains(sql, "CREATE TABLE public.assets") {
		t.Fatalf("postgres dump is missing data:\n%.600s", sql)
	}
	size, err := e.hostDatabaseSize(ctx, plan.Step{Type: plan.TypePostgresDump, Server: "pg", Database: "immich"})
	if err != nil || size == 0 {
		t.Errorf("size: %d %v", size, err)
	}
	dir := t.TempDir()
	if _, err := e.databaseDump(ctx, plan.Step{Type: plan.TypePostgresDump, Server: "pg", Database: "no_such_db"}, dir, func(uint64) {}); err == nil ||
		!strings.Contains(err.Error(), "pg_dump failed") {
		t.Errorf("missing database: %v", err)
	}
	if left, _ := filepath.Glob(dir + "/*"); len(left) != 0 {
		t.Errorf("a failed dump left %v", left)
	}

	art, err = e.databaseDump(ctx, plan.Step{Type: plan.TypeMySQLDump, Server: "maria", Database: "appdb"}, t.TempDir(), func(uint64) {})
	if err != nil {
		t.Fatal(err)
	}
	if sql := gunzip(t, art.path); !strings.Contains(sql, "4343") {
		t.Fatalf("mariadb dump is missing data:\n%.600s", sql)
	}
}

// A plan with host servers runs and passes its restore test: the Postgres dump
// is loaded into its test_image, the MariaDB one, without an image, is read
// through to its end.
func TestRealHostRestoreTest(t *testing.T) {
	file := hostServersFile(t)
	d, mariadb := realDocker(t, "TEST_MARIADB_CONTAINER")
	execIn(t, d, mariadb, "mariadb", "--user=root", "appdb", "--execute=CREATE TABLE IF NOT EXISTS t(v int)")
	r := newRig(t, func(c *Config) { c.HostServersFile = file })
	r.e.docker = d
	data := r.trusted("larder")
	r.plan("larder", "", "  - {name: PG, type: postgres_dump, server: pg, database: immich, dest: pg}\n"+
		"  - {name: Maria, type: mysql_dump, server: maria, database: appdb, dest: my}\n")
	if run := r.run(); run.Status != "completed" {
		t.Fatalf("%+v\n%s", run, r.log(run.ID))
	}
	job := r.restoreTest()
	if job.Result != "passed" || len(job.Items) != 2 {
		t.Fatalf("%+v\n%s", job, r.jobLog(job.ID))
	}
	if !strings.Contains(job.Items[0].Detail, "restored") || !strings.Contains(job.Items[1].Detail, "no test_image") {
		t.Errorf("%+v", job.Items)
	}

	// A dump cut short, with a checksum to match, fails the test.
	dumps, _ := filepath.Glob(data + "/my/*.sql.gz")
	cut := gzipped(t, "CREATE TABLE t(v int);\n")
	write(t, dumps[0], cut)
	write(t, dumps[0]+".sha256", sumLine(cut, filepath.Base(dumps[0])))
	job = r.restoreTest()
	if job.Result != "failed" || !strings.Contains(job.Items[1].Detail, "incomplete") {
		t.Fatalf("%+v\n%s", job.Items, r.jobLog(job.ID))
	}
}

func gzipped(t *testing.T, text string) string {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	if _, err := zw.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func sumLine(content, name string) string {
	return fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(content)), name)
}

func TestCredential(t *testing.T) {
	if c, err := credential(""); c != nil || err != nil {
		t.Errorf("no user: %v %v", c, err)
	}
	c, err := credential("4000123")
	if err != nil || c.Uid != 4000123 || c.Gid != 4000123 {
		t.Errorf("unknown number: %+v %v", c, err)
	}
	if c, err := credential("root"); err != nil || c.Uid != 0 || c.Gid != 0 {
		t.Errorf("root: %+v %v", c, err)
	}
	if _, err := credential("no-such-user"); err == nil {
		t.Error("an unknown user name was accepted")
	}
}
