// Package panel is the web panel: authentication, plans, history and the web
// app. It has no privileges; everything touching drives goes to the runner.
package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

// Runner is the runner API as the panel uses it.
type Runner interface {
	Status(context.Context) (runnerapi.Status, error)
	Trust(context.Context, runnerapi.TrustRequest) error
	SetDrive(context.Context, runnerapi.DriveSettings) error
	RemoveDrive(context.Context, string) error
	RenameDrive(ctx context.Context, name, newName string) error
	Validate(ctx context.Context, yaml string) (plan.Result, error)
	Render(context.Context, runnerapi.RenderRequest) (runnerapi.RenderResult, error)
	Health(context.Context) (runnerapi.Health, error)
	StepTypes(context.Context) (runnerapi.StepTypes, error)
	ValidateDumps(ctx context.Context, yaml string) (plan.DumpsResult, error)
	RunDump(ctx context.Context, name string) error
	Candidates(context.Context) ([]runnerapi.Candidate, error)
	FormatDrive(context.Context, runnerapi.FormatRequest) (runnerapi.Formatted, error)
	TrustEncrypted(context.Context, runnerapi.TrustEncryptedRequest) error
	Unlock(context.Context, runnerapi.UnlockRequest) error
	ExportDrives(context.Context) (runnerapi.DriveConfig, error)
	ImportDrives(context.Context, runnerapi.ImportDrivesRequest) ([]runnerapi.ImportItem, error)
	Estimate(context.Context, runnerapi.PlanRequest) (runnerapi.Estimate, error)
	Start(context.Context, runnerapi.PlanRequest) (runnerapi.Run, error)
	Stop(context.Context) error
	Eject(ctx context.Context, uuid string) error
	Runs(context.Context) ([]runnerapi.Run, error)
	Run(ctx context.Context, id string) (runnerapi.Run, error)
	Log(ctx context.Context, id string, offset int64) (runnerapi.LogChunk, error)
	Browse(ctx context.Context, uuid, path string) (runnerapi.Listing, error)
	Restore(context.Context, runnerapi.RestoreRequest) (runnerapi.Job, error)
	RestoreTest(context.Context, runnerapi.RestoreTestRequest) (runnerapi.Job, error)
	Jobs(context.Context) ([]runnerapi.Job, error)
	JobLog(ctx context.Context, id string, offset int64) (runnerapi.LogChunk, error)
}

// Config is the panel's configuration.
type Config struct {
	PlansDir string
	// PlansPath is how the plans folder is shown to the user.
	PlansPath string
	// TemplatesDir holds the user's plan templates.
	TemplatesDir string
	// SchedulesDir holds dumps.yaml.
	SchedulesDir string
	// DefaultSubnets are the networks allowed until changed in Settings.
	DefaultSubnets []netip.Prefix
	TLS            bool
	CAFile         string
	Web            fs.FS

	params hashParams // cheaper in tests
}

// Server is the HTTP panel.
type Server struct {
	cfg    Config
	store  *Store
	runner Runner
	limit  limiter
	// refusals bounds what unauthenticated requests add to the audit log.
	refusals refusals
	hashing  chan struct{} // bounds memory used by password hashing
	// dummyHash is checked for unknown users so timing reveals nothing.
	dummyHash string
	planMu    sync.Mutex
}

// New returns a panel server.
func New(cfg Config, store *Store, runner Runner) *Server {
	if cfg.params == (hashParams{}) {
		cfg.params = defaultParams
	}
	if cfg.PlansPath == "" {
		cfg.PlansPath = cfg.PlansDir
	}
	return &Server{cfg: cfg, store: store, runner: runner, hashing: make(chan struct{}, 2),
		dummyHash: hashPassword(randomString(16), cfg.params)}
}

// SyncHistory copies the runner's run history into the panel database until
// ctx ends.
func (s *Server) SyncHistory(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		if err := errors.Join(s.syncRuns(ctx), s.syncJobs(ctx)); err != nil && ctx.Err() == nil {
			log.Printf("history sync: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) syncRuns(ctx context.Context) error {
	runs, err := s.runner.Runs(ctx)
	if err != nil {
		return err
	}
	return s.store.SaveRuns(runs)
}

// ParseSubnets reads a comma separated list of CIDR networks.
func ParseSubnets(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, item := range strings.Split(list, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		p, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, errors.New("invalid network " + item + "; use the form 192.168.1.0/24")
		}
		out = append(out, p.Masked())
	}
	if len(out) == 0 {
		return nil, errors.New("at least one network is required")
	}
	return out, nil
}

func (s *Server) subnets() []netip.Prefix {
	if v, err := s.store.Setting("lan_subnets"); err == nil && v != "" {
		if p, err := ParseSubnets(v); err == nil {
			return p
		}
	}
	return s.cfg.DefaultSubnets
}

// homeRanges are the address ranges that never lead to the internet.
var homeRanges = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"), netip.MustParsePrefix("fe80::/10"),
}

// privateSubnets parses networks and refuses any that is not a home network.
func privateSubnets(list string) ([]netip.Prefix, error) {
	nets, err := ParseSubnets(list)
	if err != nil {
		return nil, err
	}
	for _, p := range nets {
		// The whole network must lie in one range, not only its first address.
		if !slices.ContainsFunc(homeRanges, func(home netip.Prefix) bool {
			return p.Bits() >= home.Bits() && home.Contains(p.Addr())
		}) {
			return nil, errors.New(p.String() + " is not a private home network")
		}
	}
	return nets, nil
}

var timeNow = time.Now

func counted(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return strconv.Itoa(n) + " " + what
}

func clientIP(r *http.Request) netip.Addr {
	// Forwarding headers are ignored: the panel is not meant to sit behind a proxy.
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	// A zone, as in fe80::1%eth0, would keep the address out of every prefix.
	return ip.Unmap().WithZone("")
}

func allowed(ip netip.Addr, nets []netip.Prefix) bool {
	if ip.IsLoopback() {
		return true
	}
	for _, p := range nets {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

type apiError struct {
	status int
	body   runnerapi.Error
}

func (e *apiError) Error() string { return e.body.Message }

func httpErr(status int, code, message string) *apiError {
	return &apiError{status, runnerapi.Error{Code: code, Message: message}}
}

func badRequest(message string) *apiError {
	return httpErr(http.StatusBadRequest, runnerapi.CodeBadRequest, message)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	var he *apiError
	var re *runnerapi.Error
	switch {
	case errors.As(err, &he):
		writeJSON(w, he.status, he.body)
	case errors.As(err, &re):
		status := map[string]int{
			runnerapi.CodeBadRequest: 400, runnerapi.CodeNotFound: 404, runnerapi.CodeBusy: 409,
			runnerapi.CodeInvalidPlan: 422, runnerapi.CodeNoDrive: 409,
			runnerapi.CodeUntrustedDrive: 409, runnerapi.CodeDriveNotInPlan: 409,
			runnerapi.CodeDriveFailing: 409, runnerapi.CodeNotEmpty: 409, runnerapi.CodeWrongKey: 403,
		}[re.Code]
		if status == 0 {
			status = http.StatusBadGateway
		}
		writeJSON(w, status, re)
	case errors.Is(err, errNotFound):
		writeJSON(w, 404, runnerapi.Error{Code: runnerapi.CodeNotFound, Message: "not found"})
	default:
		log.Printf("internal error: %v", err)
		writeJSON(w, 500, runnerapi.Error{Code: runnerapi.CodeInternal, Message: "internal error; see the panel log"})
	}
}

// csrfHeader must accompany every change made with a session cookie. Other
// sites cannot add it without a CORS permission, which is never given.
const csrfHeader = "X-Backup-Panel"

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// Handler returns the complete HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.routes(mux)
	files := http.FileServerFS(s.cfg.Web)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, errNotFound)
			return
		}
		switch path := r.URL.Path; {
		case strings.HasPrefix(path, "/assets/"):
			// Their names change with their content.
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		case path == "/" || path == "/sw.js":
			// An updated panel must reach installed apps.
			w.Header().Set("Cache-Control", "no-cache")
		case path == "/manifest.webmanifest":
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "application/manifest+json")
		}
		files.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed(clientIP(r), s.subnets()) {
			http.Error(w, "This panel only answers on the home network.", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		mux.ServeHTTP(w, r)
	})
}

// ResetSubnets forgets the allowed networks saved in the panel, so that the ones
// it was started with apply again. It is the way back for someone who is locked
// out, run on the server itself; the running panel picks it up at once.
// ResetPassword gives a user a new random password from the server's command
// line, signs them out everywhere and returns the password.
func (s *Store) ResetPassword(name string) (string, error) {
	u, err := s.UserByName(name)
	if err != nil {
		return "", fmt.Errorf("there is no user %q", name)
	}
	password := randomString(15) // 20 characters
	if err := s.SetPassword(u.ID, hashPassword(password, defaultParams), 0); err != nil {
		return "", err
	}
	return password, s.Audit(AuditEntry{At: time.Now(), Device: "server command line", Action: "Password reset",
		Target: name, Outcome: "done"})
}

func (s *Store) ResetSubnets() error {
	if err := s.SetSetting("lan_subnets", ""); err != nil {
		return err
	}
	return s.Audit(AuditEntry{At: time.Now(), Device: "server command line", Action: "Allowed networks reset", Outcome: "done"})
}
