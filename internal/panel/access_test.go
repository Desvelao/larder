package panel

import (
	"database/sql"
	"encoding/csv"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// operator signs in a user who may only run backups.
func (r *rig) operator(admin *browser) *browser {
	admin.want(200, "POST", "/api/users", map[string]string{
		"username": "oper", "password": password, "role": RoleOperator, "adminPassword": password})
	b := r.browser()
	b.want(200, "POST", "/api/login", credentials{Username: "oper", Password: password})
	return b
}

// Routes an operator may call. Every other route is for administrators.
var operatorRoutes = map[string]bool{
	"GET /api/status": true, "GET /api/runs": true, "POST /api/runs": true, "POST /api/runs/stop": true,
	"GET /api/runs/x": true, "GET /api/runs/x/log": true, "GET /api/runs/x/log/download": true,
	"POST /api/drives/eject": true, "GET /api/plans": true, "GET /api/plans/a": true,
	"GET /api/plans/a/versions": true, "GET /api/plans/a/versions/v": true, "POST /api/plans/a/dryrun": true,
	"GET /api/devices": true, "DELETE /api/devices/1": true, "POST /api/password": true,
	"POST /api/logout": true, "GET /api/health": true, "POST /api/dumps/a/run": true, "POST /api/restore-test": true, "GET /api/jobs": true, "GET /api/jobs/x/log": true,
}

func TestOperatorsCannotAdminister(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	op := r.operator(admin)
	for _, route := range allRoutes {
		if route == "POST /api/logout" {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		status, out := op.do(method, path, map[string]string{}, nil)
		forbidden := status == 403 && out["code"] == "forbidden"
		// Revoking someone else's session is refused by the handler.
		if route == "DELETE /api/devices/1" {
			if !forbidden {
				t.Errorf("%s: an operator revoked another user's session (%d)", route, status)
			}
			continue
		}
		if operatorRoutes[route] == forbidden {
			t.Errorf("%s: status %d %v", route, status, out)
		}
	}
	if out := op.want(200, "GET", "/api/session", nil); out["user"].(map[string]any)["role"] != RoleOperator {
		t.Errorf("%v", out)
	}
}

func TestEveryChangeIsAudited(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	count := func() int {
		list, err := r.s.store.AuditLog("", 0, 10000)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	for _, route := range allRoutes {
		method, path, _ := strings.Cut(route, " ")
		pattern := route
		if method == "GET" || route == "POST /api/logout" || strings.HasSuffix(path, "validate") ||
			strings.HasSuffix(path, "/render") || strings.HasSuffix(path, "/dryrun") || strings.HasSuffix(path, "/preview") {
			before := count()
			if route != "POST /api/logout" {
				admin.do(method, path, map[string]string{}, nil)
				if count() != before {
					t.Errorf("%s changes nothing and must not be logged", pattern)
				}
			}
			continue
		}
		// Revoke a session that does not exist, not the one in use.
		path = strings.Replace(path, "/api/devices/1", "/api/devices/999", 1)
		before := count()
		admin.do(method, path, map[string]string{}, nil)
		if count() != before+1 {
			t.Errorf("%s was not logged", route)
		}
	}
	list, _ := r.s.store.AuditLog("", 0, 10000)
	for _, e := range list {
		if strings.Contains(e.Action, "/api/") {
			t.Errorf("no name for %q", e.Action)
		}
		if e.User == "" && e.Action != "Panel set up" && e.Action != "Sign-in" {
			t.Errorf("no user: %+v", e)
		}
	}
}

func TestAuditContent(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	anon := r.browser()
	anon.want(401, "POST", "/api/login", credentials{Username: "admin", Password: "wrong password!"})
	anon.want(401, "POST", "/api/login", credentials{Username: "hunter2-typed-here", Password: "x"})
	op := r.operator(admin)
	op.want(403, "PUT", "/api/plans/p", map[string]string{"yaml": "secret-content"})
	admin.want(200, "PUT", "/api/plans/p", map[string]string{"yaml": "v1"})
	admin.want(403, "POST", "/api/drives/trust", map[string]string{"uuid": "u", "name": "stick", "password": "bad-secret"})
	list := admin.list("/api/audit")
	var text strings.Builder
	for _, e := range list {
		m := e.(map[string]any)
		text.WriteString(m["user"].(string) + "|" + m["action"].(string) + "|" + m["target"].(string) + "|" + m["outcome"].(string) + "\n")
	}
	for _, want := range []string{
		"admin|Plan saved|p|done", "oper|Plan saved|p|refused: only an administrator", "|Sign-in|admin|refused: wrong username",
		"|Sign-in|(unknown user)|refused", "admin|Drive trusted|stick|refused: the password", "admin|User added|oper|done", "|Panel set up|admin|done",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("missing %q in\n%s", want, text.String())
		}
	}
	for _, secret := range []string{password, "wrong password!", "bad-secret", "hunter2", "secret-content"} {
		if strings.Contains(text.String(), secret) {
			t.Errorf("%q was logged", secret)
		}
	}
	if got := admin.list("/api/audit?q=stick"); len(got) != 1 {
		t.Errorf("filter: %v", got)
	}
	if got := admin.list("/api/audit?q=%25"); len(got) != 0 {
		t.Errorf("%% must be literal: %v", got)
	}
	admin.want(200, "PUT", "/api/plans/q", map[string]string{"yaml": "v"})
	if err := r.s.store.Audit(AuditEntry{User: "=HYPERLINK(1)", Action: "x"}); err != nil {
		t.Fatal(err)
	}
	res, err := admin.c.Get(r.url + "/api/audit/download")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	csv, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(csv), "'=HYPERLINK(1)") {
		t.Errorf("%d %s", res.StatusCode, csv)
	}
}

func TestLastAdminStays(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	op := r.operator(admin)
	role := func(b *browser, status int, id, to string) {
		b.want(status, "POST", "/api/users/"+id+"/role", map[string]string{"role": to, "password": password})
	}
	role(admin, 400, "1", RoleOperator)
	role(admin, 400, "2", "root")
	if err := r.s.store.DeleteUser(1); err != errNotFound {
		t.Errorf("deleted the last admin: %v", err)
	}
	role(admin, 200, "2", RoleAdmin)
	op.want(200, "GET", "/api/users", nil) // the change applies at once
	role(op, 200, "1", RoleOperator)
	admin.want(403, "GET", "/api/users", nil)
}

func TestOldDatabaseGainsRoles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE COLLATE NOCASE,
		password TEXT NOT NULL, created INTEGER NOT NULL); INSERT INTO users(name, password, created) VALUES ('old', 'h', 1)`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	for range 2 {
		s, err := OpenStore(path)
		if err != nil {
			t.Fatal(err)
		}
		u, err := s.UserByName("old")
		if err != nil || u.Role != RoleAdmin {
			t.Fatalf("%v %+v", err, u)
		}
		s.Close()
	}
}

func TestAnonymousRefusalsAreBounded(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	anon := r.browser()
	for range refusalsPerAddress + 20 {
		anon.want(409, "POST", "/api/setup", credentials{Username: "x", Password: password})
	}
	entries, err := r.s.store.AuditLog("", 0, 1000)
	if err != nil || len(entries) != refusalsPerAddress+1 { // and the setup
		t.Fatalf("%d %v", len(entries), err)
	}
	if !strings.Contains(entries[0].Detail, "not recorded") {
		t.Errorf("%+v", entries[0])
	}
	// What a signed-in user does is always recorded.
	admin.want(200, "POST", "/api/logout", nil)
	if after, _ := r.s.store.AuditLog("", 0, 1000); len(after) != len(entries)+1 {
		t.Error("a change by a user was left out")
	}
}

func TestRefusalLimits(t *testing.T) {
	var f refusals
	now := time.Now()
	recorded := 0
	for i := range 2 * refusalsInTotal {
		if ok, _ := f.record(strconv.Itoa(i), now); ok {
			recorded++
		}
	}
	if recorded != refusalsInTotal {
		t.Errorf("%d recorded", recorded)
	}
	if ok, _ := f.record("1", now.Add(refusalWindow)); !ok {
		t.Error("the next window records again")
	}
}

func TestAuditDownloadIsComplete(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	for range auditBatch + 10 {
		if err := r.s.store.Audit(AuditEntry{At: time.Now(), Action: "filler"}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := admin.c.Get(r.url + "/api/audit/download?q=filler")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	rows, err := csv.NewReader(res.Body).ReadAll()
	if err != nil || len(rows) != auditBatch+11 {
		t.Fatalf("%d %v", len(rows), err)
	}
}
