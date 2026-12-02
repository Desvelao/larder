package panel

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
)

// Plan templates are files in TemplatesDir. None are built into the panel.

type templateSummary struct {
	ID    string              `json:"id"`
	Check plan.TemplateResult `json:"check"`
}

type templateDocument struct {
	ID    string              `json:"id"`
	Path  string              `json:"path"`
	YAML  string              `json:"yaml"`
	Hash  string              `json:"hash"`
	Check plan.TemplateResult `json:"check"`
	Saved *PlanSave           `json:"saved"`
}

// saveKey keeps template saves apart from plan saves of the same name.
func saveKey(id string) string { return "template:" + id }

func (s *Server) templateFile(id string) (string, error) {
	if !plan.IDPattern.MatchString(id) {
		return "", badRequest("template file names use lower-case letters, digits and dashes")
	}
	return filepath.Join(s.cfg.TemplatesDir, id+".yaml"), nil
}

func (s *Server) readTemplate(id string) ([]byte, error) {
	path, err := s.templateFile(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, httpErr(404, runnerapi.CodeNotFound, "that template does not exist")
	}
	return data, err
}

func (s *Server) templateDocument(id string, data []byte) templateDocument {
	return templateDocument{ID: id, Path: filepath.Join(s.cfg.TemplatesDir, id+".yaml"), YAML: string(data),
		Hash: contentHash(data), Check: plan.ParseTemplate(data), Saved: s.store.PlanSave(saveKey(id))}
}

func (s *Server) templateRoutes(mux *http.ServeMux) {
	s.fileChanges(mux, "templates", "template", s.cfg.TemplatesDir, func(id string) error { _, err := s.templateFile(id); return err }, saveKey)
	mux.HandleFunc("GET /api/templates", s.authed(func(http.ResponseWriter, *http.Request, Session) (any, error) {
		matches, err := filepath.Glob(filepath.Join(s.cfg.TemplatesDir, "*.yaml"))
		if err != nil {
			return nil, err
		}
		list := []templateSummary{}
		for _, m := range matches {
			id := strings.TrimSuffix(filepath.Base(m), ".yaml")
			if !plan.IDPattern.MatchString(id) {
				continue
			}
			data, err := os.ReadFile(m)
			if err != nil {
				return nil, err
			}
			list = append(list, templateSummary{id, plan.ParseTemplate(data)})
		}
		return map[string]any{"folder": s.cfg.TemplatesDir, "templates": list}, nil
	}))
	mux.HandleFunc("POST /api/templates/validate", s.authed(func(w http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		var q runnerapi.ValidateRequest
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		return plan.ParseTemplate([]byte(q.YAML)), nil
	}))
	mux.HandleFunc("GET /api/templates/{id}", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		id := r.PathValue("id")
		data, err := s.readTemplate(id)
		if err != nil {
			return nil, err
		}
		return s.templateDocument(id, data), nil
	}))
	// A template decides what later plans do, so saving one needs the password.
	mux.HandleFunc("PUT /api/templates/{id}", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			YAML     string `json:"yaml"`
			Hash     string `json:"hash"`
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		id := r.PathValue("id")
		if _, err := s.templateFile(id); err != nil {
			return nil, err
		}
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		if res := plan.ParseTemplate([]byte(q.YAML)); !res.Valid {
			return nil, &apiError{422, runnerapi.Error{Code: "invalid_template", Message: "the template is not valid and was not saved", Issues: res.Errors}}
		}
		if err := s.writeVersioned(s.cfg.TemplatesDir, id, "template", q.YAML, q.Hash); err != nil {
			return nil, err
		}
		if err := s.store.NotePlanSave(saveKey(id), who.User); err != nil {
			return nil, err
		}
		return s.templateDocument(id, []byte(q.YAML)), nil
	}))
	mux.HandleFunc("GET /api/templates/{id}/versions", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		id := r.PathValue("id")
		if _, err := s.templateFile(id); err != nil {
			return nil, err
		}
		return versions(s.cfg.TemplatesDir, id)
	}))
	mux.HandleFunc("GET /api/templates/{id}/versions/{version}", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		id := r.PathValue("id")
		if _, err := s.templateFile(id); err != nil {
			return nil, err
		}
		return versionContent(s.cfg.TemplatesDir, id, r.PathValue("version"))
	}))
	// Makes a plan from a template. Nothing is saved.
	mux.HandleFunc("POST /api/templates/{id}/render", s.authed(func(w http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		var q struct {
			Values map[string]string `json:"values"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		data, err := s.readTemplate(r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if len(data) > plan.MaxSize {
			return nil, badRequest("the template is too large")
		}
		return s.runner.Render(r.Context(), runnerapi.RenderRequest{Template: string(data), Values: q.Values})
	}))
}
