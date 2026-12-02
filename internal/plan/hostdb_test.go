package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseHostServers(t *testing.T) {
	servers, issues := ParseHostServers([]byte(`servers:
  main:
    type: postgres
    socket: /run/postgresql
    os_user: postgres
    test_image: postgres:16
  shop:
    type: mysql
    socket: /run/mysqld/mysqld.sock
    user: backup
    password_file: /etc/larder/secrets/shop
`))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	main, shop := servers["main"], servers["shop"]
	if main.StepType() != TypePostgresDump || main.OSUser != "postgres" || main.TestImage != "postgres:16" {
		t.Errorf("main: %+v", main)
	}
	if shop.StepType() != TypeMySQLDump || shop.User != "backup" || shop.PasswordFile != "/etc/larder/secrets/shop" {
		t.Errorf("shop: %+v", shop)
	}
	if got := HostServerNames(servers); strings.Join(got, ",") != "main,shop" {
		t.Errorf("names: %v", got)
	}
	for _, empty := range []string{"", "# none\n"} {
		if s, issues := ParseHostServers([]byte(empty)); len(issues) > 0 || len(s) != 0 {
			t.Errorf("%q: %v %v", empty, s, issues)
		}
	}
	srv := func(body string) string { return "servers:\n  a: {" + body + "}\n" }
	for doc, want := range map[string]string{
		"x: 1\n":         "unknown key",
		"servers: [a]\n": "must be a mapping",
		"servers:\n  A: {type: postgres, socket: /run/postgresql}\n":      "lower-case",
		srv("socket: /run/postgresql"):                                    `required key "type"`,
		srv("type: postgres"):                                             `required key "socket"`,
		srv("type: oracle, socket: /run/x"):                               "postgres or mysql",
		srv("type: postgres, socket: run/postgresql"):                     "full path",
		srv("type: postgres, socket: /run/../etc"):                        "full path",
		srv("type: postgres, socket: /run/postgresql, os_user: 'a b'"):    "user name or number",
		srv("type: postgres, socket: /run/postgresql, user: '-x'"):        "database user name",
		srv("type: postgres, socket: /run/postgresql, password_file: pw"): "full path",
		srv("type: postgres, socket: /run/postgresql, test_image: 'A B'"): "image name",
		srv("type: postgres, socket: /run/postgresql, command: ls"):       "shell commands",
	} {
		_, issues := ParseHostServers([]byte(doc))
		found := false
		for _, e := range issues {
			found = found || strings.Contains(e.Message, want)
		}
		if !found {
			t.Errorf("%q: want %q, got %v", doc, want, issues)
		}
	}
}

func TestLoadHostServers(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "databases.yaml")
	if s, err := LoadHostServers(file); err != nil || len(s) != 0 {
		t.Fatalf("missing file: %v %v", s, err)
	}
	pw := filepath.Join(dir, "pw")
	doc := "servers:\n  main: {type: postgres, socket: /run/postgresql, password_file: " + pw + "}\n"
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pw, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadHostServers(file)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s["main"].ReadPassword(); err != nil || got != "secret" {
		t.Errorf("password: %q %v", got, err)
	}
	if err := os.Chmod(pw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s["main"].ReadPassword(); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("readable password file: %v", err)
	}
	if err := os.Chmod(file, 0o666); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadHostServers(file); err == nil || !strings.Contains(err.Error(), "go-w") {
		t.Errorf("writable file: %v", err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadHostServers(link); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("link: %v", err)
	}
	if err := os.WriteFile(file, []byte("servers: {a: {type: postgres}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadHostServers(file); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Errorf("invalid file: %v", err)
	}
}

func TestHostServerSteps(t *testing.T) {
	env := newEnv(t)
	res := check(env, withStep(`  - {name: pg, type: postgres_dump, server: pg, database: app, dest: Databases/}
  - {name: my, type: mysql_dump, server: mysql, database: shop, dest: Databases/}
`))
	if !res.Valid || res.Plan.Steps[0].Server != "pg" || res.Plan.Steps[0].Container != "" || res.Plan.Steps[1].Server != "mysql" {
		t.Fatalf("%+v %+v", res.Errors, res.Plan)
	}
	for step, want := range map[string]string{
		"{name: a, type: postgres_dump, database: app, dest: D/}":                                         `either "container"`,
		"{name: a, type: postgres_dump, server: pg, container: immich_postgres, database: app, dest: D/}": "both a container and a server",
		"{name: a, type: postgres_dump, server: ghost, database: app, dest: D/}":                          "not listed",
		"{name: a, type: postgres_dump, server: 'a/b', database: app, dest: D/}":                          "invalid server name",
		"{name: a, type: mysql_dump, server: pg, database: app, dest: D/}":                                "needs a postgres_dump step",
		"{name: a, type: container_stop, server: pg, container: app}":                                     "unknown key",
		"{name: a, type: sqlite_snapshot, server: pg, source: $ROOT/documents/app.db, dest: D/}":          "unknown key",
	} {
		res := check(env, withStep("  - "+step+"\n"))
		found := false
		for _, e := range res.Errors {
			found = found || strings.Contains(e.Message, want)
		}
		if res.Valid || !found {
			t.Errorf("%s: want %q, got %v", step, want, res.Errors)
		}
	}
}

func TestHostServerDumps(t *testing.T) {
	env := newEnv(t)
	res := ParseDumps([]byte("dumps:\n  - {name: app, type: postgres_dump, server: pg, database: app, every: day, at: '03:00'}\n"), env)
	if !res.Valid || res.Dumps[0].Server != "pg" || res.Dumps[0].Step().Server != "pg" {
		t.Fatalf("%+v", res)
	}
	entry := func(body string) string {
		return "dumps:\n  - {name: a, every: day, at: '01:00', " + body + "}\n"
	}
	for doc, want := range map[string]string{
		entry("type: postgres_dump, database: app"):                                           `either "container"`,
		entry("type: postgres_dump, server: pg, container: immich_postgres, database: x"):     "both",
		entry("type: postgres_dump, server: mysql, database: x"):                              "needs a mysql_dump",
		entry("type: sqlite_snapshot, server: pg, source: " + env.root + "/documents/app.db"): "does not apply",
	} {
		res := ParseDumps([]byte(doc), env)
		found := false
		for _, e := range res.Errors {
			found = found || strings.Contains(e.Message, want)
		}
		if res.Valid || !found {
			t.Errorf("%q: want %q, got %v", doc, want, res.Errors)
		}
	}
}
