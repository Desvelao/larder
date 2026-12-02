package panel

// The health page and the schedule of database dumps.

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

const dumpsID = "dumps"

type dumpsDocument struct {
	Path  string           `json:"path"`
	YAML  string           `json:"yaml"`
	Hash  string           `json:"hash"` // "" while the file does not exist
	Check plan.DumpsResult `json:"check"`
	Saved *PlanSave        `json:"saved"`
}

func (s *Server) dumpsDocument(r *http.Request) (dumpsDocument, error) {
	path := filepath.Join(s.cfg.SchedulesDir, dumpsID+".yaml")
	out := dumpsDocument{Path: path, Saved: s.store.PlanSave("schedule:" + dumpsID)}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		out.YAML, out.Hash = string(data), contentHash(data)
	case !errors.Is(err, fs.ErrNotExist):
		return out, err
	}
	out.Check, err = s.runner.ValidateDumps(r.Context(), out.YAML)
	return out, err
}

func (s *Server) healthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/health", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		health, err := s.runner.Health(r.Context())
		if err != nil {
			return nil, err
		}
		status, err := s.runner.Status(r.Context())
		if err != nil {
			return nil, err
		}
		return struct {
			runnerapi.Health
			Dumps      []runnerapi.DumpState `json:"dumps"`
			DumpsError string                `json:"dumpsError,omitempty"`
		}{health, status.Dumps, status.DumpsError}, nil
	}))
	mux.HandleFunc("GET /api/dumps", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return s.dumpsDocument(r)
	}))
	mux.HandleFunc("POST /api/dumps/validate", s.authed(func(w http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		var q runnerapi.ValidateRequest
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		return s.runner.ValidateDumps(r.Context(), q.YAML)
	}))
	// The schedule reads databases unattended, so saving it needs the password.
	mux.HandleFunc("PUT /api/dumps", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			YAML     string `json:"yaml"`
			Hash     string `json:"hash"`
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		note(r, dumpsID+".yaml")
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		res, err := s.runner.ValidateDumps(r.Context(), q.YAML)
		if err != nil {
			return nil, err
		}
		if !res.Valid {
			return nil, &apiError{422, runnerapi.Error{Code: "invalid_schedule", Message: "the schedule is not valid and was not saved", Issues: res.Errors}}
		}
		if err := s.writeVersioned(s.cfg.SchedulesDir, dumpsID, "schedule", q.YAML, q.Hash); err != nil {
			return nil, err
		}
		if err := s.store.NotePlanSave("schedule:"+dumpsID, who.User); err != nil {
			return nil, err
		}
		return s.dumpsDocument(r)
	}))
	mux.HandleFunc("GET /api/dumps/versions", s.authed(func(http.ResponseWriter, *http.Request, Session) (any, error) {
		return versions(s.cfg.SchedulesDir, dumpsID)
	}))
	mux.HandleFunc("GET /api/dumps/versions/{version}", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return versionContent(s.cfg.SchedulesDir, dumpsID, r.PathValue("version"))
	}))
	mux.HandleFunc("POST /api/dumps/{name}/run", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return nil, s.runner.RunDump(r.Context(), r.PathValue("name"))
	}))
}
