package panel

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"server-backup/internal/runnerapi"
	"server-backup/internal/version"
)

const (
	cookieName   = "backup_session"
	shortSession = 12 * time.Hour
	longSession  = 30 * 24 * time.Hour
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)

type handlerFunc func(w http.ResponseWriter, r *http.Request) (any, error)
type authedFunc func(w http.ResponseWriter, r *http.Request, who Session) (any, error)

func respond(w http.ResponseWriter, v any, err error) {
	switch {
	case err != nil:
		writeErr(w, err)
	case v == nil:
		writeJSON(w, http.StatusOK, struct{}{})
	case v != handled:
		writeJSON(w, http.StatusOK, v)
	}
}

// handled marks a response the handler wrote itself.
var handled = &struct{ handled bool }{true}

// public wraps a route that needs no session.
func (s *Server) public(fn handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && (!sameOrigin(r) || r.Header.Get(csrfHeader) == "") {
			writeErr(w, httpErr(403, "csrf", "request refused: it did not come from the panel"))
			return
		}
		// A public request has no session: the handler notes who it is about.
		r, done := s.audited(r, Session{})
		v, err := fn(w, r)
		done(err)
		respond(w, v, err)
	}
}

// session authenticates a request by its browser session cookie.
func (s *Server) session(r *http.Request) (Session, error) {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return Session{}, errNotFound
	}
	who, err := s.store.Authenticate(c.Value, clientIP(r).String(), time.Now())
	if err == nil && who.Kind != "browser" {
		err = errNotFound
	}
	return who, err
}

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeUpTo(w, r, v, 256<<10)
}

func decodeUpTo(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return httpErr(415, runnerapi.CodeBadRequest, "send application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return badRequest("invalid request: " + err.Error())
	}
	return nil
}

func (s *Server) hash(password string) string {
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	return hashPassword(password, s.cfg.params)
}

func (s *Server) check(password, encoded string) bool {
	s.hashing <- struct{}{}
	defer func() { <-s.hashing }()
	return checkPassword(password, encoded)
}

var errTooMany = httpErr(429, "rate_limited", "too many attempts; wait a few minutes")

// confirm re-checks the signed-in user's password before a sensitive change.
func (s *Server) confirm(r *http.Request, who Session, password string) error {
	release, ok := s.limit.attempt(time.Now(),
		limit{"confirm:" + clientIP(r).String(), maxFailures},
		limit{"confirm-user:" + strconv.FormatInt(who.UserID, 10), maxUserFailures})
	if !ok {
		return errTooMany
	}
	u, err := s.store.UserByID(who.UserID)
	if err != nil {
		return err
	}
	if !s.check(password, u.hash) {
		return httpErr(403, "wrong_password", "the password is not correct")
	}
	release()
	return nil
}

func browserName(ua string) string {
	pick := func(pairs [][2]string, def string) string {
		for _, p := range pairs {
			if strings.Contains(ua, p[0]) {
				return p[1]
			}
		}
		return def
	}
	browser := pick([][2]string{{"Edg/", "Edge"}, {"Firefox/", "Firefox"}, {"OPR/", "Opera"}, {"Chrome/", "Chrome"}, {"Safari/", "Safari"}}, "Browser")
	system := pick([][2]string{{"Android", "Android"}, {"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Windows", "Windows"}, {"Mac OS", "Mac"}, {"Linux", "Linux"}}, "")
	if system == "" {
		return browser
	}
	return browser + " · " + system
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request, userID int64, remember bool) error {
	token := randomString(32)
	lifetime := shortSession
	if remember {
		lifetime = longSession
	}
	if err := s.store.CreateSession(userID, token, "browser", browserName(r.UserAgent()), clientIP(r).String(), lifetime); err != nil {
		return err
	}
	maxAge := time.Duration(0) // until the browser closes
	if remember {
		maxAge = lifetime
	}
	http.SetCookie(w, s.sessionCookie(token, maxAge))
	return nil
}

func (s *Server) sessionCookie(token string, maxAge time.Duration) *http.Cookie {
	return &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, Secure: s.cfg.TLS,
		SameSite: http.SameSiteStrictMode, MaxAge: int(maxAge.Seconds())}
}

// keepCookie moves the expiry of a remembered sign-in's cookie along with the
// session's, which counts from the last use.
func (s *Server) keepCookie(w http.ResponseWriter, r *http.Request, who Session) {
	if who.Kind != "browser" || who.extended != longSession {
		return
	}
	if c, err := r.Cookie(cookieName); err == nil {
		http.SetCookie(w, s.sessionCookie(c.Value, longSession))
	}
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

func (s *Server) checkNewUser(c credentials) error {
	if !usernamePattern.MatchString(c.Username) {
		return badRequest("the username may use letters, digits, dot, dash and underscore (up to 32)")
	}
	if err := passwordRules(c.Password); err != nil {
		return badRequest(err.Error())
	}
	return nil
}

func (s *Server) routes(mux *http.ServeMux) {
	if s.cfg.CAFile != "" {
		mux.HandleFunc("GET /ca.crt", func(w http.ResponseWriter, r *http.Request) {
			data, err := os.ReadFile(s.cfg.CAFile)
			if err != nil {
				writeErr(w, err)
				return
			}
			w.Header().Set("Content-Type", "application/x-x509-ca-cert")
			w.Header().Set("Content-Disposition", `attachment; filename="`+version.Slug+`-ca.crt"`)
			_, _ = w.Write(data)
		})
	}

	mux.HandleFunc("GET /api/session", s.public(func(w http.ResponseWriter, r *http.Request) (any, error) {
		n, err := s.store.UserCount()
		if err != nil {
			return nil, err
		}
		var subnets []string
		for _, p := range s.subnets() {
			subnets = append(subnets, p.String())
		}
		out := map[string]any{"setupRequired": n == 0, "user": nil, "subnets": subnets, "tls": s.cfg.TLS}
		if who, err := s.session(r); err == nil {
			s.keepCookie(w, r, who)
			out["user"] = map[string]any{"username": who.User, "id": who.UserID, "role": who.Role}
		}
		return out, nil
	}))

	mux.HandleFunc("POST /api/setup", s.public(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var c credentials
		if err := decode(w, r, &c); err != nil {
			return nil, err
		}
		if err := s.checkNewUser(c); err != nil {
			return nil, err
		}
		note(r, c.Username)
		alreadySetUp := httpErr(409, "already_set_up", "the panel is already set up; sign in instead")
		// Refused before the costly hash: anyone on the network can ask this.
		if n, err := s.store.UserCount(); err != nil {
			return nil, err
		} else if n > 0 {
			return nil, alreadySetUp
		}
		// The insert checks again, in case two set up at once.
		id, err := s.store.CreateFirstUser(c.Username, s.hash(c.Password))
		if errors.Is(err, errNotFound) {
			return nil, alreadySetUp
		}
		if err != nil {
			return nil, err
		}
		return nil, s.signIn(w, r, id, c.Remember)
	}))

	mux.HandleFunc("POST /api/login", s.public(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var c credentials
		if err := decode(w, r, &c); err != nil {
			return nil, err
		}
		limits := []limit{{"login:" + clientIP(r).String(), maxFailures}}
		// Names that cannot exist are not tracked: they would only take memory.
		if usernamePattern.MatchString(c.Username) {
			limits = append(limits, limit{"login-user:" + strings.ToLower(c.Username), maxUserFailures})
		}
		release, ok := s.limit.attempt(time.Now(), limits...)
		if !ok {
			return nil, errTooMany
		}
		u, err := s.store.UserByName(c.Username)
		hash := u.hash
		// Only existing names are logged: a password is easily typed here.
		if err == nil {
			note(r, u.Name)
		} else {
			note(r, "(unknown user)")
		}
		if errors.Is(err, errNotFound) {
			hash = s.dummyHash
		} else if err != nil {
			return nil, err
		}
		if !s.check(c.Password, hash) || err != nil {
			return nil, httpErr(401, "wrong_credentials", "wrong username or password")
		}
		release()
		return nil, s.signIn(w, r, u.ID, c.Remember)
	}))

	mux.HandleFunc("POST /api/logout", s.member(func(w http.ResponseWriter, _ *http.Request, who Session) (any, error) {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cfg.TLS, SameSite: http.SameSiteStrictMode})
		return nil, s.store.DeleteSession(who.ID)
	}))

	mux.HandleFunc("GET /api/status", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		status, err := s.runner.Status(r.Context())
		if err != nil {
			return nil, err
		}
		// Keep history current as soon as a run is visible.
		if status.Run != nil {
			if err := s.store.SaveRuns([]runnerapi.Run{*status.Run}); err != nil {
				return nil, err
			}
		}
		runs, err := s.store.Runs(2000)
		if err != nil {
			return nil, err
		}
		var last *runnerapi.Run
		lastByDrive := map[string]runnerapi.Run{}
		lastByPlan := map[string]runnerapi.Run{}
		for _, run := range runs {
			if run.Status != runnerapi.StatusCompleted {
				continue
			}
			if last == nil {
				c := run
				last = &c
			}
			if _, ok := lastByDrive[run.DriveUUID]; !ok {
				lastByDrive[run.DriveUUID] = run
			}
			if _, ok := lastByPlan[run.PlanID]; !ok {
				lastByPlan[run.PlanID] = run
			}
		}
		if status.Job != nil {
			if err := s.store.SaveJobs([]runnerapi.Job{*status.Job}); err != nil {
				return nil, err
			}
		}
		jobs, err := s.store.Jobs(2000)
		if err != nil {
			return nil, err
		}
		plans, err := s.planReminders()
		if err != nil {
			return nil, err
		}
		due, ages := reminders(status.Trusted, plans, lastByDrive, lastByPlan, time.Now())
		due = append(due, dumpReminders(status.Dumps, status.DumpsError, time.Now())...)
		return struct {
			runnerapi.Status
			Reminders     []Reminder               `json:"reminders"`
			DriveAges     map[string]driveAge      `json:"driveAges"`
			LastSuccess   *runnerapi.Run           `json:"lastSuccess"`
			LastByDrive   map[string]runnerapi.Run `json:"lastByDrive"`
			RestoreChecks map[string]restoreCheck  `json:"restoreChecks"`
		}{status, due, ages, last, lastByDrive, restoreChecks(status.Trusted, lastByDrive, jobs, time.Now())}, nil
	}))

	// Runs.
	mux.HandleFunc("POST /api/runs", s.member(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			Plan  string `json:"plan"`
			Drive string `json:"drive"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		note(r, q.Plan)
		run, err := s.runner.Start(r.Context(), runnerapi.PlanRequest{Plan: q.Plan, Drive: q.Drive, StartedBy: who.User + " (" + who.Name + ")"})
		if err != nil {
			return nil, err
		}
		return run, s.store.SaveRuns([]runnerapi.Run{run})
	}))
	mux.HandleFunc("POST /api/runs/stop", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return nil, s.runner.Stop(r.Context())
	}))
	mux.HandleFunc("GET /api/runs", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		// The stored history is still served if the runner is down.
		_ = s.syncRuns(r.Context())
		limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
		if err != nil || limit < 1 || limit > 2000 {
			limit = 200
		}
		// Older pages follow the last run of the previous one.
		return s.store.RunsBefore(r.URL.Query().Get("before"), limit)
	}))
	mux.HandleFunc("GET /api/runs/{id}", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return s.runner.Run(r.Context(), r.PathValue("id"))
	}))
	mux.HandleFunc("GET /api/runs/{id}/log", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		return s.runner.Log(r.Context(), r.PathValue("id"), offset)
	}))
	mux.HandleFunc("GET /api/runs/{id}/log/download", s.member(func(w http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		id := r.PathValue("id")
		chunk, err := s.runner.Log(r.Context(), id, 0)
		if err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="backup-%s.log"`, id))
		for chunk.Text != "" {
			if _, err := io.WriteString(w, chunk.Text); err != nil {
				break
			}
			if chunk, err = s.runner.Log(r.Context(), id, chunk.Offset); err != nil {
				break
			}
		}
		return handled, nil
	}))

	// Drives.
	type driveRequest struct {
		UUID     string `json:"uuid"`
		Name     string `json:"name"`
		NewName  string `json:"newName"`
		Password string `json:"password"`
		// AcceptRisk trusts a drive that reports it is failing.
		AcceptRisk bool `json:"acceptRisk"`
	}
	drive := func(path string, wrap func(authedFunc) http.HandlerFunc, needPassword bool, fn func(*http.Request, driveRequest) error) {
		mux.HandleFunc("POST /api/drives/"+path, wrap(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
			var q driveRequest
			if err := decode(w, r, &q); err != nil {
				return nil, err
			}
			target := q.Name
			if target == "" {
				target = q.UUID
			}
			if q.NewName != "" {
				note(r, target, "new name "+q.NewName)
			} else {
				note(r, target)
			}
			if needPassword {
				if err := s.confirm(r, who, q.Password); err != nil {
					return nil, err
				}
			}
			return nil, fn(r, q)
		}))
	}
	drive("trust", s.authed, true, func(r *http.Request, q driveRequest) error {
		return s.runner.Trust(r.Context(), runnerapi.TrustRequest{UUID: q.UUID, Name: q.Name, AcceptRisk: q.AcceptRisk})
	})
	drive("rename", s.authed, true, func(r *http.Request, q driveRequest) error {
		return s.runner.RenameDrive(r.Context(), q.Name, q.NewName)
	})
	drive("remove", s.authed, false, func(r *http.Request, q driveRequest) error {
		return s.runner.RemoveDrive(r.Context(), q.Name)
	})
	drive("eject", s.member, false, func(r *http.Request, q driveRequest) error {
		return s.runner.Eject(r.Context(), q.UUID)
	})

	mux.HandleFunc("POST /api/drives/settings", s.authed(func(w http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		var q runnerapi.DriveSettings
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		note(r, q.Name, "location "+q.Location)
		return nil, s.runner.SetDrive(r.Context(), q)
	}))

	s.planRoutes(mux)
	s.templateRoutes(mux)
	s.auditRoutes(mux)
	s.healthRoutes(mux)
	s.encryptionRoutes(mux)
	s.configRoutes(mux)
	s.jobRoutes(mux)
	s.accountRoutes(mux)
}

func (s *Server) accountRoutes(mux *http.ServeMux) {
	// Phones and browsers.
	mux.HandleFunc("GET /api/devices", s.member(func(_ http.ResponseWriter, _ *http.Request, who Session) (any, error) {
		list, err := s.store.Sessions(time.Now())
		// Operators see their own sessions only.
		if who.Role != RoleAdmin {
			list = slices.DeleteFunc(list, func(x Session) bool { return x.UserID != who.UserID })
		}
		for i := range list {
			list[i].Current = list[i].ID == who.ID
		}
		return list, err
	}))
	mux.HandleFunc("DELETE /api/devices/{id}", s.member(func(_ http.ResponseWriter, r *http.Request, who Session) (any, error) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, errNotFound
		}
		x, err := s.store.Session(id)
		if err != nil {
			return nil, err
		}
		note(r, x.User, x.Name)
		if who.Role != RoleAdmin && x.UserID != who.UserID {
			return nil, errForbidden
		}
		return nil, s.store.DeleteSession(id)
	}))
	// Users and settings.
	mux.HandleFunc("GET /api/users", s.authed(func(http.ResponseWriter, *http.Request, Session) (any, error) {
		return s.store.Users()
	}))
	mux.HandleFunc("POST /api/users", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			credentials
			Role          string `json:"role"`
			AdminPassword string `json:"adminPassword"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		if q.Role == "" {
			q.Role = RoleOperator
		}
		note(r, q.Username, "role "+q.Role)
		if err := s.confirm(r, who, q.AdminPassword); err != nil {
			return nil, err
		}
		if !validRole(q.Role) {
			return nil, badRequest("the role must be admin or operator")
		}
		if err := s.checkNewUser(q.credentials); err != nil {
			return nil, err
		}
		if _, err := s.store.UserByName(q.Username); err == nil {
			return nil, badRequest("a user with that name already exists")
		}
		return nil, s.store.CreateUser(q.Username, s.hash(q.Password), q.Role)
	}))
	mux.HandleFunc("POST /api/users/{id}/delete", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, errNotFound
		}
		if id == who.UserID {
			return nil, badRequest("you cannot delete your own account")
		}
		if u, err := s.store.UserByID(id); err == nil {
			note(r, u.Name)
		}
		return nil, s.store.DeleteUser(id)
	}))
	mux.HandleFunc("POST /api/users/{id}/role", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			Role     string `json:"role"`
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, errNotFound
		}
		if u, err := s.store.UserByID(id); err == nil {
			note(r, u.Name, "role "+q.Role)
		}
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		if !validRole(q.Role) {
			return nil, badRequest("the role must be admin or operator")
		}
		err = s.store.SetRole(id, q.Role)
		if errors.Is(err, errLastAdmin) {
			return nil, badRequest(err.Error())
		}
		return nil, err
	}))
	// An administrator sets a new password for someone who forgot theirs. They
	// are signed out everywhere.
	mux.HandleFunc("POST /api/users/{id}/password", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			New      string `json:"new"`
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, errNotFound
		}
		u, err := s.store.UserByID(id)
		if err != nil {
			return nil, err
		}
		note(r, u.Name)
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		if err := passwordRules(q.New); err != nil {
			return nil, badRequest(err.Error())
		}
		keep := int64(0)
		if id == who.UserID {
			keep = who.ID
		}
		return nil, s.store.SetPassword(id, s.hash(q.New), keep)
	}))
	mux.HandleFunc("POST /api/password", s.member(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			Current string `json:"current"`
			New     string `json:"new"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		if err := s.confirm(r, who, q.Current); err != nil {
			return nil, err
		}
		if err := passwordRules(q.New); err != nil {
			return nil, badRequest(err.Error())
		}
		return nil, s.store.SetPassword(who.UserID, s.hash(q.New), who.ID)
	}))
	mux.HandleFunc("POST /api/settings", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			Subnets  string `json:"subnets"`
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		nets, err := privateSubnets(q.Subnets)
		if err != nil {
			return nil, badRequest(err.Error())
		}
		if !allowed(clientIP(r), nets) {
			return nil, badRequest("this would lock you out: your address " + clientIP(r).String() + " is not in these networks")
		}
		note(r, "", q.Subnets)
		return nil, s.store.SetSetting("lan_subnets", q.Subnets)
	}))
}
