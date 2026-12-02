package panel

// Restores and restore tests: browsing a drive, starting jobs, their history
// and the monthly reminder to test a backup.

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"server-backup/internal/runnerapi"
)

// restoreTestEvery is how often each drive's backup should be tested.
const restoreTestEvery = 30 * 24 * time.Hour

// SaveJobs records the runner's jobs in the panel database.
func (s *Store) SaveJobs(jobs []runnerapi.Job) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, j := range jobs {
		data, err := json.Marshal(j)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO jobs(id, data) VALUES (?, ?)
			ON CONFLICT(id) DO UPDATE SET data = excluded.data WHERE data != excluded.data`, j.ID, string(data)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Jobs returns past restores and tests, newest first.
func (s *Store) Jobs(limit int) ([]runnerapi.Job, error) {
	rows, err := s.db.Query("SELECT data FROM jobs ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []runnerapi.Job{}
	for rows.Next() {
		var data string
		var j runnerapi.Job
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &j); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// restoreCheck is the restore test state of one trusted drive.
type restoreCheck struct {
	// Last is the latest test that reached a result.
	Last *runnerapi.Job `json:"last"`
	// Due is set when a drive holds a backup that has not been tested lately.
	Due bool `json:"due"`
}

func restoreChecks(trusted []runnerapi.TrustedState, backups map[string]runnerapi.Run, jobs []runnerapi.Job, now time.Time) map[string]restoreCheck {
	out := map[string]restoreCheck{}
	for _, d := range trusted {
		var c restoreCheck
		for _, j := range jobs { // newest first
			if j.Kind == runnerapi.JobRestoreTest && j.DriveUUID == d.UUID && j.Result != "" {
				c.Last = &j
				break
			}
		}
		_, backedUp := backups[d.UUID]
		c.Due = backedUp && (c.Last == nil || now.Sub(c.Last.StartedAt) >= restoreTestEvery)
		out[d.UUID] = c
	}
	return out
}

func (s *Server) syncJobs(ctx context.Context) error {
	jobs, err := s.runner.Jobs(ctx)
	if err != nil {
		return err
	}
	return s.store.SaveJobs(jobs)
}

func offsetOf(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	return n
}

func (s *Server) jobRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/drives/{uuid}/files", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return s.runner.Browse(r.Context(), r.PathValue("uuid"), r.URL.Query().Get("path"))
	}))
	// started stores a new job so that it shows in the history at once.
	started := func(job runnerapi.Job, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		return job, s.store.SaveJobs([]runnerapi.Job{job})
	}
	mux.HandleFunc("POST /api/restore", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			UUID  string   `json:"uuid"`
			Paths []string `json:"paths"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		note(r, q.UUID, strings.Join(q.Paths, " | "))
		return started(s.runner.Restore(r.Context(), runnerapi.RestoreRequest{UUID: q.UUID, Paths: q.Paths, StartedBy: who.User + " (" + who.Name + ")"}))
	}))
	mux.HandleFunc("POST /api/restore-test", s.member(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			UUID        string `json:"uuid"`
			Plan        string `json:"plan"`
			SampleFiles int    `json:"sampleFiles"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		note(r, q.Plan, "drive "+q.UUID)
		return started(s.runner.RestoreTest(r.Context(), runnerapi.RestoreTestRequest{
			UUID: q.UUID, Plan: q.Plan, SampleFiles: q.SampleFiles, StartedBy: who.User + " (" + who.Name + ")"}))
	}))
	mux.HandleFunc("GET /api/jobs", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		// The stored history is still served if the runner is down.
		_ = s.syncJobs(r.Context())
		return s.store.Jobs(200)
	}))
	mux.HandleFunc("GET /api/jobs/{id}/log", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return s.runner.JobLog(r.Context(), r.PathValue("id"), offsetOf(r))
	}))
}
