package panel

import (
	"encoding/csv"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"server-backup/internal/version"
)

// AuditEntry is one line of the audit log. Entries are only ever added.
type AuditEntry struct {
	ID      int64     `json:"id"`
	At      time.Time `json:"at"`
	User    string    `json:"user"`
	Device  string    `json:"device"`
	IP      string    `json:"ip"`
	Action  string    `json:"action"`
	Target  string    `json:"target"`
	Detail  string    `json:"detail"`
	Outcome string    `json:"outcome"`
}

func clip(s string) string {
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

// Audit adds an entry.
func (s *Store) Audit(e AuditEntry) error {
	_, err := s.db.Exec(`INSERT INTO audit(at, user, device, ip, action, target, detail, outcome)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, e.At.Unix(), e.User, e.Device, e.IP, e.Action,
		clip(e.Target), clip(e.Detail), clip(e.Outcome))
	return err
}

// Limits on recording refused requests that need no sign-in. Nothing is ever
// removed to make room: removing old entries would let anyone push real history
// out of the log.
const (
	refusalWindow      = time.Hour
	refusalsPerAddress = 30
	refusalsInTotal    = 300
)

// refusals counts what has been recorded in the current window.
type refusals struct {
	mu        sync.Mutex
	since     time.Time
	total     int
	byAddress map[string]int
}

// record reports whether a refusal from ip goes into the log. For the last one
// that does, note says that more will be left out.
func (f *refusals) record(ip string, now time.Time) (ok bool, note string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byAddress == nil || now.Sub(f.since) >= refusalWindow {
		f.since, f.total, f.byAddress = now, 0, map[string]int{}
	}
	if f.total >= refusalsInTotal || f.byAddress[ip] >= refusalsPerAddress {
		return false, ""
	}
	f.total++
	f.byAddress[ip]++
	switch {
	case f.total == refusalsInTotal:
		note = "further refused requests without a sign-in are not recorded for up to an hour"
	case f.byAddress[ip] == refusalsPerAddress:
		note = "further refused requests from this address are not recorded for up to an hour"
	}
	return true, note
}

// auditBatch is how many entries a download reads at a time.
const auditBatch = 5000

// AuditLog returns entries newest first: those older than the entry `before`
// (0 for the newest) that contain q.
func (s *Store) AuditLog(q string, before int64, limit int) ([]AuditEntry, error) {
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
	rows, err := s.db.Query(`SELECT id, at, user, device, ip, action, target, detail, outcome FROM audit
		WHERE (? = 0 OR id < ?)
		AND (user || ' ' || device || ' ' || ip || ' ' || action || ' ' || target || ' ' || detail || ' ' || outcome) LIKE ? ESCAPE '\'
		ORDER BY id DESC LIMIT ?`, before, before, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.User, &e.Device, &e.IP, &e.Action, &e.Target, &e.Detail, &e.Outcome); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// csvCell stops a spreadsheet from reading a cell as a formula.
func csvCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func (s *Server) auditRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/audit", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		return s.store.AuditLog(r.URL.Query().Get("q"), before, 100)
	}))
	mux.HandleFunc("GET /api/audit/download", s.authed(func(w http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		q := r.URL.Query().Get("q")
		entries, err := s.store.AuditLog(q, 0, auditBatch)
		if err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+version.Slug+`-audit.csv"`)
		out := csv.NewWriter(w)
		_ = out.Write([]string{"time", "user", "device", "address", "action", "target", "detail", "outcome"})
		// Every matching entry, read in batches so the database stays free.
		for len(entries) > 0 {
			for _, e := range entries {
				row := []string{e.At.Format(time.RFC3339), e.User, e.Device, e.IP, e.Action, e.Target, e.Detail, e.Outcome}
				for i := range row {
					row[i] = csvCell(row[i])
				}
				if err := out.Write(row); err != nil {
					return handled, nil
				}
			}
			if entries, err = s.store.AuditLog(q, entries[len(entries)-1].ID, auditBatch); err != nil {
				// Break off the download: a short file must not look complete.
				log.Printf("cannot read the audit log: %v", err)
				panic(http.ErrAbortHandler)
			}
		}
		out.Flush()
		return handled, nil
	}))
}
