package panel

// Who may do what, and the record of it.
//
// Routes are for admins unless they are registered with member. Every request
// that changes something goes through guard, which writes it to the audit log
// whether it was done or refused, so a new route is covered without asking.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
)

// Roles of a panel account.
const (
	RoleAdmin    = "admin"
	RoleOperator = "operator"
)

func validRole(r string) bool { return r == RoleAdmin || r == RoleOperator }

var errForbidden = httpErr(403, "forbidden", "only an administrator can do this")

// readOnly lists the requests sent as POST that change nothing.
var readOnly = map[string]bool{
	"POST /api/validate":              true,
	"POST /api/templates/validate":    true,
	"POST /api/templates/{id}/render": true,
	"POST /api/plans/{id}/dryrun":     true,
	"POST /api/dumps/validate":        true,
	"POST /api/config/preview":        true,
}

// actions names changing requests in the audit log. A route missing here is
// logged under its method and path.
var actions = map[string]string{
	"POST /api/setup":                  "Panel set up",
	"POST /api/login":                  "Sign-in",
	"POST /api/logout":                 "Sign-out",
	"DELETE /api/devices/{id}":         "Session revoked",
	"POST /api/users":                  "User added",
	"POST /api/users/{id}/delete":      "User deleted",
	"POST /api/users/{id}/role":        "Role changed",
	"POST /api/users/{id}/password":    "Password reset",
	"POST /api/password":               "Password changed",
	"POST /api/settings":               "Allowed networks changed",
	"POST /api/runs":                   "Backup started",
	"POST /api/runs/stop":              "Backup stopped",
	"PUT /api/plans/{id}":              "Plan saved",
	"PUT /api/templates/{id}":          "Template saved",
	"POST /api/plans/{id}/delete":      "Plan deleted",
	"POST /api/plans/{id}/rename":      "Plan renamed",
	"POST /api/templates/{id}/delete":  "Template deleted",
	"POST /api/templates/{id}/rename":  "Template renamed",
	"POST /api/drives/trust":           "Drive trusted",
	"POST /api/drives/remove":          "Drive removed",
	"POST /api/drives/rename":          "Drive renamed",
	"POST /api/drives/settings":        "Drive settings changed",
	"POST /api/drives/eject":           "Drive ejected",
	"POST /api/drives/format":          "Drive erased and encrypted",
	"POST /api/drives/unlock":          "Drive unlocked",
	"POST /api/drives/trust-encrypted": "Encrypted drive trusted",
	"POST /api/restore":                "Restore started",
	"POST /api/restore-test":           "Restore test started",
	"PUT /api/dumps":                   "Dump schedule saved",
	"POST /api/dumps/{name}/run":       "Database dump started",
	"POST /api/config/export":          "Configuration exported",
	"POST /api/config/import":          "Configuration imported",
}

type auditKey struct{}

// note says what the audit entry of this request is about. Never pass secrets.
func note(r *http.Request, target string, detail ...string) {
	if e, ok := r.Context().Value(auditKey{}).(*AuditEntry); ok {
		if target != "" {
			e.Target = target
		}
		if len(detail) > 0 {
			e.Detail = strings.Join(detail, ", ")
		}
	}
}

// audited prepares the audit entry of a changing request. The returned function
// records it with the outcome.
func (s *Server) audited(r *http.Request, who Session) (*http.Request, func(error)) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || readOnly[r.Pattern] {
		return r, func(error) {}
	}
	e := &AuditEntry{User: who.User, Device: who.Name, IP: clientIP(r).String(), Action: actions[r.Pattern]}
	if e.Action == "" {
		e.Action = r.Pattern
	}
	for _, key := range []string{"id", "name"} {
		if v := r.PathValue(key); v != "" {
			e.Target = v
		}
	}
	return r.WithContext(context.WithValue(r.Context(), auditKey{}, e)), func(err error) {
		e.At, e.Outcome = time.Now(), "done"
		if err != nil {
			e.Outcome = "refused: " + publicMessage(err)
		}
		// Anyone on the network can make refused requests, so only so many are
		// recorded.
		if err != nil && who.UserID == 0 {
			record, last := s.refusals.record(e.IP, e.At)
			if !record {
				return
			}
			if last != "" {
				e.Detail = strings.TrimPrefix(e.Detail+"; "+last, "; ")
			}
		}
		if err := s.store.Audit(*e); err != nil {
			log.Printf("cannot write the audit log: %v", err)
		}
	}
}

// publicMessage is the part of an error the user is shown too.
func publicMessage(err error) string {
	var he *apiError
	if errors.As(err, &he) {
		return he.body.Message
	}
	if errors.Is(err, errNotFound) {
		return "not found"
	}
	return err.Error()
}

// authed wraps a route for signed-in administrators.
func (s *Server) authed(fn authedFunc) http.HandlerFunc { return s.guard(true, fn) }

// member wraps a route any signed-in user may call, operators included.
func (s *Server) member(fn authedFunc) http.HandlerFunc { return s.guard(false, fn) }

// guard wraps a route that needs a signed-in browser.
func (s *Server) guard(adminOnly bool, fn authedFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who, err := s.session(r)
		if err != nil {
			if errors.Is(err, errNotFound) {
				err = httpErr(401, "unauthorized", "sign in to continue")
			}
			writeErr(w, err)
			return
		}
		s.keepCookie(w, r, who)
		r, done := s.audited(r, who)
		var v any
		switch {
		case r.Method != http.MethodGet && (!sameOrigin(r) || r.Header.Get(csrfHeader) == ""):
			err = httpErr(403, "csrf", "request refused: it did not come from the panel")
		case adminOnly && who.Role != RoleAdmin:
			err = errForbidden
		default:
			v, err = fn(w, r, who)
		}
		done(err)
		respond(w, v, err)
	}
}
