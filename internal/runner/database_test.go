package runner

// These tests dump real database containers and restore the result. They run
// under ./dev.sh test, which starts the containers and sets the variables.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"server-backup/internal/docker"
	"server-backup/internal/plan"
)

func realDocker(t *testing.T, variable string) (*docker.Client, string) {
	t.Helper()
	socket, name := os.Getenv("TEST_DOCKER_SOCKET"), os.Getenv(variable)
	if socket == "" || name == "" {
		t.Skip("set TEST_DOCKER_SOCKET and " + variable)
	}
	return docker.New(socket), name
}

func gunzip(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func execIn(t *testing.T, d *docker.Client, name string, argv ...string) string {
	t.Helper()
	c, err := d.Inspect(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	var env []string
	if pw := c.Env["MARIADB_ROOT_PASSWORD"]; pw != "" {
		env = []string{"MYSQL_PWD=" + pw}
	}
	if err := d.Exec(context.Background(), c.ID, argv, env, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestRealPostgresDump(t *testing.T) {
	d, name := realDocker(t, "TEST_POSTGRES_CONTAINER")
	e := &Engine{docker: d}
	step := plan.Step{Type: plan.TypePostgresDump, Container: name, Database: "immich"}
	art, err := e.databaseDump(context.Background(), step, t.TempDir(), func(uint64) {})
	if err != nil {
		t.Fatal(err)
	}
	sql := gunzip(t, art.path)
	if !strings.Contains(sql, "CREATE TABLE public.assets") || !strings.Contains(sql, "IMG_500.jpg") {
		t.Fatalf("dump is missing data:\n%.600s", sql)
	}
	step.Database = "no_such_db"
	dir := t.TempDir()
	if _, err := e.databaseDump(context.Background(), step, dir, func(uint64) {}); err == nil {
		t.Fatal("dumping a missing database must fail")
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("left %v", left)
	}
}

func TestRealMariaDBDump(t *testing.T) {
	d, name := realDocker(t, "TEST_MARIADB_CONTAINER")
	execIn(t, d, name, "mariadb", "--user=root", "appdb", "--execute=CREATE TABLE IF NOT EXISTS t(v int); INSERT INTO t VALUES (4242)")
	e := &Engine{docker: d}
	art, err := e.databaseDump(context.Background(), plan.Step{Type: plan.TypeMySQLDump, Container: name, Database: "appdb"}, t.TempDir(), func(uint64) {})
	if err != nil {
		t.Fatal(err)
	}
	if sql := gunzip(t, art.path); !strings.Contains(sql, "4242") {
		t.Fatalf("dump is missing data:\n%.600s", sql)
	}
}

// A restore test against real database servers: the dump must load into a new
// server made from the same image, which is removed afterwards.
func TestRealRestoreTest(t *testing.T) {
	d, postgres := realDocker(t, "TEST_POSTGRES_CONTAINER")
	_, mariadb := realDocker(t, "TEST_MARIADB_CONTAINER")
	execIn(t, d, mariadb, "mariadb", "--user=root", "appdb", "--execute=CREATE TABLE IF NOT EXISTS t(v int)")

	// Things owned by and granted to roles that a new server does not have.
	c, err := d.Inspect(context.Background(), postgres)
	if err != nil {
		t.Fatal(err)
	}
	psql := func(query string) {
		execIn(t, d, postgres, "psql", "--username="+firstEnv(c, "postgres", "POSTGRES_USER"), "--dbname=immich",
			"--set=ON_ERROR_STOP=1", "--command="+query)
	}
	drop := `DROP TABLE IF EXISTS rt_owned; DROP ROLE IF EXISTS rt_app; DROP ROLE IF EXISTS "RT Reader"`
	psql(drop)
	t.Cleanup(func() { psql(drop) })
	psql(`CREATE ROLE rt_app; CREATE ROLE "RT Reader"; CREATE TABLE rt_owned(v int);
		ALTER TABLE rt_owned OWNER TO rt_app; GRANT SELECT ON rt_owned TO "RT Reader"`)

	r := newRig(t)
	r.e.docker = d
	data := r.trusted("larder")
	r.plan("larder", "", "  - {name: PG, type: postgres_dump, container: "+postgres+", database: immich, dest: pg}\n"+
		"  - {name: Maria, type: mysql_dump, container: "+mariadb+", database: appdb, dest: my}\n")
	if run := r.run(); run.Status != "completed" {
		t.Fatalf("%+v\n%s", run, r.log(run.ID))
	}
	job := r.restoreTest()
	if job.Result != "passed" {
		t.Fatalf("%+v\n%s", job, r.jobLog(job.ID))
	}
	for _, item := range job.Items {
		t.Log(item.Name, item.Detail)
		if strings.Contains(item.Detail, ": 0 tables") {
			t.Errorf("%s restored no tables", item.Name)
		}
	}
	left, err := d.ListLabelled(context.Background(), scratchLabel)
	if err != nil || len(left) != 0 {
		t.Errorf("scratch containers left: %v %v", left, err)
	}

	// A dump with broken SQL but a correct checksum must fail the test.
	dumps, _ := filepath.Glob(data + "/pg/*.sql.gz")
	var packed bytes.Buffer
	zw := gzip.NewWriter(&packed)
	_, _ = zw.Write([]byte(strings.Repeat("-- x\n", 20000) + "THIS IS NOT SQL;\n"))
	zw.Close()
	write(t, dumps[0], packed.String())
	write(t, dumps[0]+".sha256", fmt.Sprintf("%x  %s\n", sha256.Sum256(packed.Bytes()), filepath.Base(dumps[0])))
	job = r.restoreTest()
	if job.Result != "failed" || !strings.Contains(job.Items[0].Detail, "does not load") || !job.Items[1].Passed {
		t.Fatalf("%+v\n%s", job.Items, r.jobLog(job.ID))
	}
}
