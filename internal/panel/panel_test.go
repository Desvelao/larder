package panel

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

type fakeRunner struct {
	Runner                    // unimplemented calls panic
	trusted, removed, ejected []string
	jobs                      []runnerapi.Job
	drives                    runnerapi.DriveConfig
	restores                  []runnerapi.RestoreRequest
}

func (f *fakeRunner) Status(context.Context) (runnerapi.Status, error) {
	return runnerapi.Status{}, nil
}
func (f *fakeRunner) Runs(context.Context) ([]runnerapi.Run, error) { return nil, nil }
func (f *fakeRunner) Trust(_ context.Context, r runnerapi.TrustRequest) error {
	f.trusted = append(f.trusted, r.Name)
	return nil
}
func (f *fakeRunner) Validate(_ context.Context, y string) (plan.Result, error) {
	if strings.Contains(y, "delete") {
		return plan.Result{Errors: []plan.Issue{{Line: 1, Message: "never delete"}}}, nil
	}
	if strings.Contains(y, "needs-drive") {
		return plan.Result{Errors: []plan.Issue{{Line: 2, Message: `drive "usb" is not a trusted device`}}}, nil
	}
	return plan.Result{Valid: true}, nil
}
func (f *fakeRunner) Render(_ context.Context, q runnerapi.RenderRequest) (runnerapi.RenderResult, error) {
	var out runnerapi.RenderResult
	out.YAML = "rendered " + q.Values["v"] + " from " + q.Template
	return out, nil
}
func (f *fakeRunner) Start(context.Context, runnerapi.PlanRequest) (runnerapi.Run, error) {
	return runnerapi.Run{}, &runnerapi.Error{Code: runnerapi.CodeBusy, Message: "a backup is already running"}
}

type rig struct {
	t      *testing.T
	s      *Server
	url    string
	runner *fakeRunner
	plans  string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	store, err := OpenStore(filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	nets, _ := ParseSubnets("192.168.1.0/24")
	runner := &fakeRunner{}
	s := New(Config{PlansDir: dir, TemplatesDir: filepath.Join(dir, "templates"), SchedulesDir: filepath.Join(dir, "schedules"), DefaultSubnets: nets, Web: fstest.MapFS{"index.html": {Data: []byte("app")}},
		params: hashParams{time: 1, memory: 1024, threads: 1}}, store, runner)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &rig{t, s, srv.URL, runner, dir}
}

type browser struct {
	r *rig
	c *http.Client
}

func (r *rig) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{r, &http.Client{Jar: jar}}
}

func (b *browser) do(method, path string, body any, headers map[string]string) (int, map[string]any) {
	b.r.t.Helper()
	var reader io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		reader = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, b.r.url+path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(csrfHeader, "1")
	for k, v := range headers {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.r.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	data, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func (b *browser) want(status int, method, path string, body any) map[string]any {
	b.r.t.Helper()
	got, out := b.do(method, path, body, nil)
	if got != status {
		b.r.t.Fatalf("%s %s: status %d, want %d (%v)", method, path, got, status, out)
	}
	return out
}

const password = "correct horse battery"

func (r *rig) admin() *browser {
	b := r.browser()
	b.want(200, "POST", "/api/setup", credentials{Username: "admin", Password: password})
	return b
}

// allRoutes lists every route that needs a session. Add new ones here.
var allRoutes = []string{
	"GET /api/status", "GET /api/runs", "POST /api/runs", "POST /api/runs/stop", "GET /api/runs/x", "GET /api/runs/x/log",
	"GET /api/runs/x/log/download", "POST /api/drives/trust", "POST /api/drives/remove", "POST /api/drives/rename",
	"POST /api/drives/eject", "GET /api/plans", "POST /api/validate", "GET /api/plans/a", "PUT /api/plans/a",
	"GET /api/plans/a/versions", "GET /api/plans/a/versions/v", "POST /api/plans/a/dryrun", "GET /api/devices",
	"DELETE /api/devices/1", "GET /api/users", "POST /api/users", "POST /api/users/1/delete",
	"POST /api/password", "POST /api/settings", "POST /api/logout",
	"GET /api/templates", "POST /api/templates/validate", "GET /api/templates/a", "PUT /api/templates/a",
	"GET /api/templates/a/versions", "GET /api/templates/a/versions/v", "POST /api/templates/a/render",
	"GET /api/drives/x/files", "POST /api/restore", "POST /api/restore-test", "GET /api/jobs", "GET /api/jobs/x/log", "POST /api/drives/settings",
	"GET /api/health", "GET /api/step-types", "GET /api/dumps", "PUT /api/dumps", "POST /api/dumps/validate", "GET /api/dumps/versions",
	"GET /api/dumps/versions/v", "POST /api/dumps/a/run",
	"GET /api/drives/candidates", "POST /api/drives/format", "POST /api/drives/trust-encrypted", "POST /api/drives/unlock",
	"POST /api/config/export", "POST /api/config/preview", "POST /api/config/import",
	"GET /api/audit", "GET /api/audit/download", "POST /api/users/1/role", "POST /api/users/1/password",
	"POST /api/plans/a/delete", "POST /api/plans/a/rename", "POST /api/templates/a/delete", "POST /api/templates/a/rename",
}

func TestEveryRouteNeedsAuthentication(t *testing.T) {
	r := newRig(t)
	r.admin()
	anon := r.browser()
	for _, route := range allRoutes {
		method, path, _ := strings.Cut(route, " ")
		anon.want(401, method, path, map[string]string{})
		if status, _ := anon.do(method, path, nil, map[string]string{"Authorization": "Bearer nonsense"}); status != 401 {
			t.Errorf("%s with a bad token: %d", route, status)
		}
	}
}

func TestSetupOnceThenLogin(t *testing.T) {
	r := newRig(t)
	b := r.browser()
	if out := b.want(200, "GET", "/api/session", nil); out["setupRequired"] != true {
		t.Fatalf("%v", out)
	}
	b.want(400, "POST", "/api/setup", credentials{Username: "admin", Password: "short"})
	r.admin()
	// Refused without hashing: this answers even while every hashing slot is busy.
	for range cap(r.s.hashing) {
		r.s.hashing <- struct{}{}
	}
	b.c.Timeout = 5 * time.Second
	b.want(409, "POST", "/api/setup", credentials{Username: "intruder", Password: password})
	b.c.Timeout = 0
	for range cap(r.s.hashing) {
		<-r.s.hashing
	}
	b.want(401, "POST", "/api/login", credentials{Username: "admin", Password: "wrong password!"})
	b.want(401, "POST", "/api/login", credentials{Username: "nobody", Password: password})
	b.want(200, "POST", "/api/login", credentials{Username: "ADMIN", Password: password})
	b.want(200, "GET", "/api/status", nil)
	b.want(200, "POST", "/api/logout", nil)
	b.want(401, "GET", "/api/status", nil)
}

func TestLoginRateLimit(t *testing.T) {
	r := newRig(t)
	r.admin()
	b := r.browser()
	for range maxFailures {
		b.want(401, "POST", "/api/login", credentials{Username: "admin", Password: "wrong password!"})
	}
	b.want(429, "POST", "/api/login", credentials{Username: "admin", Password: password})
}

func TestSuccessDoesNotResetTheRateLimit(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	admin.want(200, "POST", "/api/users", map[string]string{"username": "other", "password": password, "role": "operator", "adminPassword": password})
	b := r.browser()
	for range maxFailures - 1 {
		b.want(401, "POST", "/api/login", credentials{Username: "admin", Password: "wrong password!"})
	}
	// Signing in to another account leaves the failures in place.
	b.want(200, "POST", "/api/login", credentials{Username: "other", Password: password})
	b.want(401, "POST", "/api/login", credentials{Username: "admin", Password: "wrong password!"})
	b.want(429, "POST", "/api/login", credentials{Username: "admin", Password: "wrong password!"})
}

func TestLimiter(t *testing.T) {
	var l limiter
	now := time.Now()
	account := limit{"user", maxUserFailures}
	// Successes never use up a limit.
	for range 2 * maxUserFailures {
		release, ok := l.attempt(now, limit{"a", maxFailures}, account)
		if !ok {
			t.Fatal("a success counted as a failure")
		}
		release()
	}
	// One account is limited across addresses.
	for i := range maxUserFailures {
		if _, ok := l.attempt(now, limit{jsonNumber(int64(i)), maxFailures}, account); !ok {
			t.Fatalf("blocked after %d failures", i)
		}
	}
	if _, ok := l.attempt(now, limit{"new address", maxFailures}, account); ok {
		t.Fatal("the account limit did not apply")
	}
	if _, ok := l.attempt(now.Add(failureWindow+time.Second), account); !ok {
		t.Fatal("failures did not expire")
	}
}

func TestCSRF(t *testing.T) {
	r := newRig(t)
	b := r.admin()
	for name, h := range map[string]map[string]string{
		"no header":    {csrfHeader: ""},
		"other origin": {"Origin": "https://evil.example"},
		"null origin":  {"Origin": "null"},
	} {
		if status, _ := b.do("POST", "/api/runs/stop", nil, h); status != 403 {
			t.Errorf("%s: %d", name, status)
		}
		if status, _ := b.do("POST", "/api/login", credentials{Username: "admin", Password: password}, h); status != 403 {
			t.Errorf("login %s: %d", name, status)
		}
	}
}

func TestRevokeStopsTheSessionAtOnce(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	other := r.browser()
	other.want(200, "POST", "/api/login", credentials{Username: "admin", Password: password})
	list, err := r.s.store.Sessions(time.Now())
	if err != nil || len(list) != 2 {
		t.Fatalf("%v %v", err, list)
	}
	admin.want(200, "DELETE", "/api/devices/"+jsonNumber(list[0].ID), nil)
	other.want(401, "GET", "/api/status", nil)
	admin.want(200, "GET", "/api/status", nil)
}

// list fetches a route that answers with an array.
func (b *browser) list(path string) []any {
	b.r.t.Helper()
	res, err := b.c.Get(b.r.url + path)
	if err != nil {
		b.r.t.Fatal(err)
	}
	defer res.Body.Close()
	var out []any
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != 200 {
		b.r.t.Fatalf("%s: %d %v", path, res.StatusCode, err)
	}
	return out
}

func jsonNumber(n int64) string { b, _ := json.Marshal(n); return string(b) }

// Sessions of other kinds (paired phone apps, now removed) never authenticate.
func TestOnlyBrowserSessions(t *testing.T) {
	r := newRig(t)
	r.admin()
	if err := r.s.store.CreateSession(1, "apptoken", "app", "x", "::1", time.Hour); err != nil {
		t.Fatal(err)
	}
	b := r.browser()
	for _, h := range []map[string]string{{"Authorization": "Bearer apptoken"}, {"Cookie": cookieName + "=apptoken"}} {
		if status, _ := b.do("GET", "/api/status", nil, h); status != 401 {
			t.Errorf("%v: %d", h, status)
		}
	}
}

func TestSessionExpiry(t *testing.T) {
	r := newRig(t)
	r.admin()
	if err := r.s.store.CreateSession(1, "tok", "browser", "x", "::1", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.store.Authenticate("tok", "::1", time.Now().Add(2*time.Hour)); err != errNotFound {
		t.Fatalf("%v", err)
	}
}

func TestTrustNeedsPassword(t *testing.T) {
	r := newRig(t)
	b := r.admin()
	b.want(403, "POST", "/api/drives/trust", map[string]string{"uuid": "u", "name": "n"})
	b.want(403, "POST", "/api/drives/rename", map[string]string{"name": "a", "newName": "b", "password": "x"})
	if len(r.runner.trusted) != 0 {
		t.Fatal("trusted without the password")
	}
	b.want(200, "POST", "/api/drives/trust", map[string]string{"uuid": "u", "name": "n", "password": password})
	if len(r.runner.trusted) != 1 {
		t.Fatal("not trusted")
	}
}

func TestRunnerErrorsPassThrough(t *testing.T) {
	r := newRig(t)
	out := r.admin().want(409, "POST", "/api/runs", map[string]string{"plan": "p"})
	if out["code"] != "busy" {
		t.Fatalf("%v", out)
	}
}

func TestPlanSaveValidateAndVersions(t *testing.T) {
	r := newRig(t)
	b := r.admin()
	b.want(422, "PUT", "/api/plans/p", map[string]string{"yaml": "delete: true"})
	if _, err := os.Stat(r.plans + "/p.yaml"); err == nil {
		t.Fatal("an invalid plan was saved")
	}
	first := b.want(200, "PUT", "/api/plans/p", map[string]string{"yaml": "v1"})
	b.want(409, "PUT", "/api/plans/p", map[string]string{"yaml": "other"})                  // exists
	b.want(409, "PUT", "/api/plans/p", map[string]string{"yaml": "other", "hash": "stale"}) // changed
	b.want(200, "PUT", "/api/plans/p", map[string]string{"yaml": "v2", "hash": first["hash"].(string)})
	versions, _ := filepath.Glob(r.plans + "/.versions/p/*.yaml")
	if len(versions) != 1 {
		t.Fatalf("%v", versions)
	}
	id := strings.TrimSuffix(filepath.Base(versions[0]), ".yaml")
	if out := b.want(200, "GET", "/api/plans/p/versions/"+id, nil); out["yaml"] != "v1" {
		t.Fatalf("%v", out)
	}
	for _, bad := range []string{"..%2Fpanel", "UPPER", "a.b"} {
		b.want(400, "PUT", "/api/plans/"+bad, map[string]string{"yaml": "x"})
	}
}

func TestLANOnly(t *testing.T) {
	r := newRig(t)
	local, _ := ParseSubnets("fe80::/10")
	linkLocal := httptest.NewRequest("GET", "/", nil)
	linkLocal.RemoteAddr = "[fe80::1%eth0]:1"
	if !allowed(clientIP(linkLocal), local) {
		t.Error("a link-local client with a zone was refused")
	}
	for addr, want := range map[string]int{
		"127.0.0.1:1": 200, "192.168.1.9:1": 200, "[::ffff:192.168.1.9]:1": 200,
		"192.168.2.9:1": 403, "8.8.8.8:1": 403, "[2001:db8::1]:1": 403, "garbage": 403,
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = addr
		req.Header.Set("X-Forwarded-For", "192.168.1.1")
		w := httptest.NewRecorder()
		r.s.Handler().ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("%s: %d, want %d", addr, w.Code, want)
		}
	}
	b := r.admin()
	b.want(400, "POST", "/api/settings", map[string]string{"subnets": "0.0.0.0/0", "password": password})
	b.want(400, "POST", "/api/settings", map[string]string{"subnets": "junk", "password": password})
	b.want(200, "POST", "/api/settings", map[string]string{"subnets": "10.0.0.0/8", "password": password})
}

func TestDeleteUser(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	admin.want(200, "POST", "/api/users", map[string]string{"username": "helper", "password": password, "role": RoleAdmin, "adminPassword": password})
	helper := r.browser()
	helper.want(200, "POST", "/api/login", credentials{Username: "helper", Password: password})
	u, err := r.s.store.UserByName("helper")
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/users/" + jsonNumber(u.ID) + "/delete"
	admin.want(403, "POST", path, map[string]string{"password": "wrong password!"})
	helper.want(200, "GET", "/api/status", nil)
	// Nobody can delete their own account.
	helper.want(400, "POST", path, map[string]string{"password": password})
	admin.want(200, "POST", path, map[string]string{"password": password})
	helper.want(401, "GET", "/api/status", nil)
	helper.want(401, "POST", "/api/login", credentials{Username: "helper", Password: password})
	admin.want(404, "POST", path, map[string]string{"password": password})
	if users, _ := r.s.store.Users(); len(users) != 1 {
		t.Fatalf("%v", users)
	}
}

func TestInstallableAppHeaders(t *testing.T) {
	r := newRig(t)
	r.s.cfg.Web = fstest.MapFS{"index.html": {Data: []byte("app")}, "sw.js": {Data: []byte("sw")},
		"manifest.webmanifest": {Data: []byte("{}")}, "assets/a.js": {Data: []byte("a")}}
	handler := r.s.Handler()
	for path, want := range map[string]struct{ cache, contentType string }{
		"/":                     {"no-cache", "text/html"},
		"/sw.js":                {"no-cache", "text/javascript"},
		"/manifest.webmanifest": {"no-cache", "application/manifest+json"},
		"/assets/a.js":          {"immutable", "text/javascript"},
	} {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "127.0.0.1:1"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		cache, contentType := w.Header().Get("Cache-Control"), w.Header().Get("Content-Type")
		if w.Code != 200 || !strings.Contains(cache, want.cache) || !strings.HasPrefix(contentType, want.contentType) {
			t.Errorf("%s: %d %q %q", path, w.Code, cache, contentType)
		}
	}
}

func TestPasswordChangeSignsOutOthers(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	other := r.browser()
	other.want(200, "POST", "/api/login", credentials{Username: "admin", Password: password})
	admin.want(200, "POST", "/api/password", map[string]string{"current": password, "new": "another long password"})
	other.want(401, "GET", "/api/status", nil)
	admin.want(200, "GET", "/api/status", nil)
}

func TestAdminResetsAForgottenPassword(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	op := r.operator(admin)
	u, err := r.s.store.UserByName("oper")
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/users/%d/password", u.ID)
	op.want(403, "POST", path, map[string]string{"new": "taken over!!", "password": password})
	admin.want(403, "POST", path, map[string]string{"new": "a new password", "password": "wrong password"})
	admin.want(400, "POST", path, map[string]string{"new": "short", "password": password})
	admin.want(404, "POST", "/api/users/999/password", map[string]string{"new": "a new password", "password": password})
	admin.want(200, "POST", path, map[string]string{"new": "a new password", "password": password})
	// Signed out everywhere; only the new password works.
	op.want(401, "GET", "/api/status", nil)
	b := r.browser()
	b.want(401, "POST", "/api/login", credentials{Username: "oper", Password: password})
	b.want(200, "POST", "/api/login", credentials{Username: "oper", Password: "a new password"})
	admin.want(200, "GET", "/api/status", nil)
	log, _ := r.s.store.AuditLog("Password reset", 0, 10)
	if len(log) == 0 || log[0].Target != "oper" || log[0].Outcome != "done" || strings.Contains(log[0].Detail, "new password") {
		t.Errorf("%+v", log)
	}
}

func TestPasswordResetOnTheServer(t *testing.T) {
	r := newRig(t)
	admin := r.admin()
	if _, err := r.s.store.ResetPassword("nobody"); err == nil {
		t.Error("reset a user that does not exist")
	}
	pw, err := r.s.store.ResetPassword("admin")
	if err != nil || len(pw) < 20 {
		t.Fatalf("%q %v", pw, err)
	}
	admin.want(401, "GET", "/api/status", nil)
	r.browser().want(200, "POST", "/api/login", credentials{Username: "admin", Password: pw})
	if log, _ := r.s.store.AuditLog("server command line", 0, 10); len(log) == 0 || log[0].Action != "Password reset" {
		t.Errorf("%+v", log)
	}
}

func TestCertificate(t *testing.T) {
	dir := t.TempDir()
	first, err := Certificate(dir, []string{"server.local", "192.168.1.10"})
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	ca, _ := os.ReadFile(dir + "/ca.crt")
	pool.AppendCertsFromPEM(ca)
	for _, name := range []string{"server.local", "192.168.1.10", "localhost"} {
		if _, err := first.Leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: pool}); err != nil {
			t.Error(err)
		}
	}
	again, _ := Certificate(dir, []string{"server.local"})
	if !again.Leaf.Equal(first.Leaf) {
		t.Error("certificate should be reused")
	}
	renamed, _ := Certificate(dir, []string{"other.local"})
	after, _ := os.ReadFile(dir + "/ca.crt")
	if renamed.Leaf.Equal(first.Leaf) || !bytes.Equal(ca, after) {
		t.Error("a new name needs a new certificate from the same CA")
	}
}

func TestCertificateRenewsWhileRunning(t *testing.T) {
	dir := t.TempDir()
	certs, err := NewCertificates(dir, []string{"server.local"})
	if err != nil {
		t.Fatal(err)
	}
	// Replace the server certificate by one about to expire.
	ca, err := tls.LoadX509KeyPair(dir+"/ca.crt", dir+"/ca.key")
	if err != nil {
		t.Fatal(err)
	}
	soon := &x509.Certificate{NotAfter: time.Now().AddDate(0, 0, 10), DNSNames: []string{"server.local", "localhost"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	if err := issue(dir+"/server.crt", dir+"/server.key", soon, &ca); err != nil {
		t.Fatal(err)
	}
	if certs.cert, err = tls.LoadX509KeyPair(dir+"/server.crt", dir+"/server.key"); err != nil {
		t.Fatal(err)
	}
	remaining := func() time.Duration {
		cert, err := certs.Get(nil)
		if err != nil {
			t.Fatal(err)
		}
		return time.Until(cert.Leaf.NotAfter)
	}
	if remaining() > 11*24*time.Hour {
		t.Fatal("checked again too soon")
	}
	certs.checked = time.Now().Add(-certificateCheck)
	if remaining() < 396*24*time.Hour {
		t.Fatal("not renewed")
	}
}

func TestRememberedCookieFollowsTheSession(t *testing.T) {
	r := newRig(t)
	r.admin()
	for _, remember := range []bool{true, false} {
		b := r.browser()
		b.want(200, "POST", "/api/login", credentials{Username: "admin", Password: password, Remember: remember})
		for _, path := range []string{"/api/session", "/api/status"} {
			// Last seen a day ago.
			if _, err := r.s.store.db.Exec("UPDATE sessions SET last_seen = last_seen - 86400"); err != nil {
				t.Fatal(err)
			}
			if remember == false {
				// A short session would have ended after 12 hours.
				if _, err := r.s.store.db.Exec("UPDATE sessions SET last_seen = ?", time.Now().Add(-time.Hour).Unix()); err != nil {
					t.Fatal(err)
				}
			}
			res, err := b.c.Get(r.url + path)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			cookies := res.Cookies()
			if remember && (len(cookies) != 1 || cookies[0].MaxAge != int(longSession.Seconds())) {
				t.Errorf("%s: %v", path, cookies)
			}
			if !remember && len(cookies) != 0 {
				t.Errorf("%s: a short session got %v", path, cookies)
			}
		}
	}
}

func TestPrivateSubnets(t *testing.T) {
	for _, ok := range []string{"10.0.0.0/8", "172.16.0.0/12", "172.31.0.0/16", "192.168.1.0/24", "169.254.0.0/16", "127.0.0.0/8", "fd00::/8", "fe80::/10", "::1/128"} {
		if _, err := privateSubnets(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"192.168.0.0/13", "192.168.0.0/15", "169.254.0.0/15", "172.16.0.0/11", "10.0.0.0/7", "127.0.0.0/7",
		"fc00::/6", "fe80::/9", "0.0.0.0/0", "8.8.8.0/24", "192.168.1.0/24,8.8.8.8/32", "::ffff:192.168.1.0/120"} {
		if _, err := privateSubnets(bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestResetSubnets(t *testing.T) {
	r := newRig(t)
	if err := r.s.store.SetSetting("lan_subnets", "10.0.0.0/8"); err != nil {
		t.Fatal(err)
	}
	if got := r.s.subnets(); len(got) != 1 || got[0].String() != "10.0.0.0/8" {
		t.Fatal(got)
	}
	if err := r.s.store.ResetSubnets(); err != nil {
		t.Fatal(err)
	}
	if got := r.s.subnets(); len(got) != 1 || got[0].String() != "192.168.1.0/24" {
		t.Fatalf("the networks given at start-up do not apply: %v", got)
	}
	if log, err := r.s.store.AuditLog("reset", 0, 10); err != nil || len(log) != 1 {
		t.Fatalf("%v %v", log, err)
	}
}

func TestCAIsLimitedToHomeNetworkNames(t *testing.T) {
	dir := t.TempDir()
	srv, err := Certificate(dir, []string{"backup.example.org", "203.0.113.7"})
	if err != nil {
		t.Fatal(err)
	}
	ca, err := tls.LoadX509KeyPair(dir+"/ca.crt", dir+"/ca.key")
	if err != nil {
		t.Fatal(err)
	}
	if !ca.Leaf.PermittedDNSDomainsCritical {
		t.Error("constraints not critical")
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca.Leaf)
	for _, name := range []string{"backup.example.org", "203.0.113.7", "localhost", "127.0.0.1"} {
		if _, err := srv.Leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: pool}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// What a stolen key could sign.
	for name, want := range map[string]bool{"nas.local": true, "nas.home.arpa": true, "192.168.1.10": true, "fd00::1": true,
		"bank.example.com": false, "example.org": false, "8.8.8.8": false, "203.0.113.8": false} {
		forged := &x509.Certificate{NotAfter: time.Now().AddDate(0, 1, 0), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		if ip := net.ParseIP(name); ip != nil {
			forged.IPAddresses = []net.IP{ip}
		} else {
			forged.DNSNames = []string{name}
		}
		if err := issue(dir+"/f.crt", dir+"/f.key", forged, &ca); err != nil {
			t.Fatal(err)
		}
		cert, err := tls.LoadX509KeyPair(dir+"/f.crt", dir+"/f.key")
		if err != nil {
			t.Fatal(err)
		}
		_, err = cert.Leaf.Verify(x509.VerifyOptions{DNSName: name, Roots: pool})
		if (err == nil) != want {
			t.Errorf("%s: %v", name, err)
		}
		if permitted(ca.Leaf, name) != want {
			t.Errorf("permitted(%s) != %v", name, want)
		}
	}
}
