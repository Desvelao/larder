package panel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"server-backup/internal/plan"
	"server-backup/internal/runnerapi"
	"server-backup/internal/trust"
)

const versionLayout = "20060102-150405.000"

var versionPattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}\.[0-9]{3}$`)

type planDocument struct {
	ID         string      `json:"id"`
	Path       string      `json:"path"`
	YAML       string      `json:"yaml"`
	Hash       string      `json:"hash"`
	Validation plan.Result `json:"validation"`
	Saved      *PlanSave   `json:"saved"`
}

type planSummary struct {
	ID         string      `json:"id"`
	Name       string      `json:"name"`
	Validation plan.Result `json:"validation"`
}

func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *Server) planFile(id string) (string, error) {
	if !plan.IDPattern.MatchString(id) {
		return "", badRequest("plan file names use lower-case letters, digits and dashes")
	}
	return filepath.Join(s.cfg.PlansDir, id+".yaml"), nil
}

func (s *Server) readPlan(id string) ([]byte, error) {
	path, err := s.planFile(id)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, httpErr(404, runnerapi.CodeNotFound, "that plan does not exist")
	}
	return data, err
}

// writeVersioned replaces dir/id.yaml, keeping the previous content under
// dir/.versions. baseHash is the hash of the content the editor started from,
// "" for a new file.
func (s *Server) writeVersioned(dir, id, what, content, baseHash string) error {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, id+".yaml")
	old, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	switch {
	case baseHash == "" && exists:
		return httpErr(409, "conflict", "a "+what+" with that file name already exists")
	case baseHash != "" && (!exists || contentHash(old) != baseHash):
		return httpErr(409, "conflict", "the "+what+" was changed elsewhere; reload it before saving")
	}
	if exists && string(old) != content {
		if err := keepVersion(dir, id, old); err != nil {
			return err
		}
	}
	return trust.WriteFileAtomic(path, []byte(content), 0o644)
}

// versionName is a free file name for a version of id replaced now.
func versionName(dir, id string, at time.Time) string {
	at = at.UTC()
	name := filepath.Join(dir, ".versions", id, at.Format(versionLayout)+".yaml")
	for {
		if _, err := os.Lstat(name); errors.Is(err, fs.ErrNotExist) {
			return name
		}
		at = at.Add(time.Millisecond)
		name = filepath.Join(dir, ".versions", id, at.Format(versionLayout)+".yaml")
	}
}

// keepVersion stores content as an earlier version of dir/id.yaml.
func keepVersion(dir, id string, content []byte) error {
	if err := os.MkdirAll(filepath.Join(dir, ".versions", id), 0o755); err != nil {
		return err
	}
	return trust.WriteFileAtomic(versionName(dir, id, time.Now()), content, 0o644)
}

// removeVersioned deletes dir/id.yaml, keeping its content as the latest
// version, so that it can still be read back and restored by saving it again.
func (s *Server) removeVersioned(dir, id, what, baseHash string) error {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	path := filepath.Join(dir, id+".yaml")
	old, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return httpErr(404, runnerapi.CodeNotFound, "that "+what+" does not exist")
	}
	if err != nil {
		return err
	}
	if baseHash != "" && contentHash(old) != baseHash {
		return httpErr(409, "conflict", "the "+what+" was changed elsewhere; reload it before deleting")
	}
	if err := keepVersion(dir, id, old); err != nil {
		return err
	}
	return os.Remove(path)
}

// renameVersioned moves dir/from.yaml and its earlier versions to to.
func (s *Server) renameVersioned(dir, from, to, what string) error {
	s.planMu.Lock()
	defer s.planMu.Unlock()
	src, dst := filepath.Join(dir, from+".yaml"), filepath.Join(dir, to+".yaml")
	if _, err := os.Lstat(src); errors.Is(err, fs.ErrNotExist) {
		return httpErr(404, runnerapi.CodeNotFound, "that "+what+" does not exist")
	}
	if _, err := os.Lstat(dst); err == nil {
		return httpErr(409, "conflict", "a "+what+" with that file name already exists")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// Earlier versions follow, next to any left by a deleted file of the new name.
	old, err := filepath.Glob(filepath.Join(dir, ".versions", from, "*.yaml"))
	if err != nil {
		return err
	}
	if len(old) > 0 {
		if err := os.MkdirAll(filepath.Join(dir, ".versions", to), 0o755); err != nil {
			return err
		}
	}
	for _, f := range old {
		at, err := time.Parse(versionLayout, strings.TrimSuffix(filepath.Base(f), ".yaml"))
		if err != nil {
			continue
		}
		if err := os.Rename(f, versionName(dir, to, at)); err != nil {
			return err
		}
	}
	_ = os.Remove(filepath.Join(dir, ".versions", from)) // only if now empty
	// Link then remove, so that a file created meanwhile is never replaced.
	if err := os.Link(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

// fileChanges adds delete and rename routes for one kind of versioned file.
// Both need an administrator's password and are audited.
func (s *Server) fileChanges(mux *http.ServeMux, route, what, dir string, check func(id string) error, key func(id string) string) {
	mux.HandleFunc("POST /api/"+route+"/{id}/delete", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			Hash     string `json:"hash"`
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		id := r.PathValue("id")
		if err := check(id); err != nil {
			return nil, err
		}
		note(r, id+".yaml")
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		return nil, s.removeVersioned(dir, id, what, q.Hash)
	}))
	mux.HandleFunc("POST /api/"+route+"/{id}/rename", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			To       string `json:"to"`
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		id := r.PathValue("id")
		if err := check(id); err != nil {
			return nil, err
		}
		note(r, id+".yaml", "to "+q.To+".yaml")
		if err := check(q.To); err != nil {
			return nil, err
		}
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		if err := s.renameVersioned(dir, id, q.To, what); err != nil {
			return nil, err
		}
		if err := s.store.NotePlanSave(key(q.To), who.User); err != nil {
			return nil, err
		}
		return map[string]string{"id": q.To}, nil
	}))
}

type fileVersion struct {
	ID string    `json:"id"`
	At time.Time `json:"replacedAt"`
}

// versions lists the earlier versions of dir/id.yaml, newest first.
func versions(dir, id string) ([]fileVersion, error) {
	matches, err := filepath.Glob(filepath.Join(dir, ".versions", id, "*.yaml"))
	if err != nil {
		return nil, err
	}
	out := []fileVersion{}
	for i := len(matches) - 1; i >= 0; i-- {
		v := strings.TrimSuffix(filepath.Base(matches[i]), ".yaml")
		if at, err := time.Parse(versionLayout, v); err == nil {
			out = append(out, fileVersion{v, at})
		}
	}
	return out, nil
}

func versionContent(dir, id, v string) (map[string]string, error) {
	if !versionPattern.MatchString(v) {
		return nil, errNotFound
	}
	data, err := os.ReadFile(filepath.Join(dir, ".versions", id, v+".yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNotFound
	}
	return map[string]string{"yaml": string(data)}, err
}

// savePlan validates, keeps the previous version and replaces the file.
// baseHash is the hash of the content the editor started from, "" for a new plan.
func (s *Server) savePlan(r *http.Request, who Session, id, yaml, baseHash string) (any, error) {
	if _, err := s.planFile(id); err != nil {
		return nil, err
	}
	if len(yaml) > plan.MaxSize {
		return nil, badRequest("the plan is too large")
	}
	res, err := s.runner.Validate(r.Context(), yaml)
	if err != nil {
		return nil, err
	}
	if !res.Valid {
		return nil, &apiError{422, runnerapi.Error{Code: runnerapi.CodeInvalidPlan, Message: "the plan is not valid and was not saved", Issues: res.Errors}}
	}

	if err := s.writeVersioned(s.cfg.PlansDir, id, "plan", yaml, baseHash); err != nil {
		return nil, err
	}
	if err := s.store.NotePlanSave(id, who.User); err != nil {
		return nil, err
	}
	return planDocument{ID: id, Path: filepath.Join(s.cfg.PlansPath, id+".yaml"), YAML: yaml,
		Hash: contentHash([]byte(yaml)), Validation: res, Saved: s.store.PlanSave(id)}, nil
}

func (s *Server) planRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/plans", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		matches, err := filepath.Glob(filepath.Join(s.cfg.PlansDir, "*.yaml"))
		if err != nil {
			return nil, err
		}
		out := []planSummary{}
		for _, m := range matches {
			id := strings.TrimSuffix(filepath.Base(m), ".yaml")
			if !plan.IDPattern.MatchString(id) {
				continue
			}
			data, err := os.ReadFile(m)
			if err != nil {
				return nil, err
			}
			res, err := s.runner.Validate(r.Context(), string(data))
			if err != nil {
				return nil, err
			}
			name := id
			if res.Plan != nil && res.Plan.Name != "" {
				name = res.Plan.Name
			}
			out = append(out, planSummary{ID: id, Name: name, Validation: res})
		}
		// The plan used most comes first: monthly plans before narrower ones.
		slices.SortStableFunc(out, func(a, b planSummary) int {
			steps := func(p planSummary) int {
				if p.Validation.Plan == nil {
					return 0
				}
				return len(p.Validation.Plan.Steps)
			}
			if d := steps(b) - steps(a); d != 0 {
				return d
			}
			return strings.Compare(a.Name, b.Name)
		})
		return out, nil
	}))
	mux.HandleFunc("POST /api/validate", s.authed(func(w http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		var q runnerapi.ValidateRequest
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		return s.runner.Validate(r.Context(), q.YAML)
	}))
	mux.HandleFunc("GET /api/step-types", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return s.runner.StepTypes(r.Context())
	}))
	mux.HandleFunc("GET /api/plans/{id}", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		id := r.PathValue("id")
		data, err := s.readPlan(id)
		if err != nil {
			return nil, err
		}
		res, err := s.runner.Validate(r.Context(), string(data))
		if err != nil {
			return nil, err
		}
		return planDocument{ID: id, Path: filepath.Join(s.cfg.PlansPath, id+".yaml"), YAML: string(data),
			Hash: contentHash(data), Validation: res, Saved: s.store.PlanSave(id)}, nil
	}))
	mux.HandleFunc("PUT /api/plans/{id}", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			YAML string `json:"yaml"`
			Hash string `json:"hash"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		return s.savePlan(r, who, r.PathValue("id"), q.YAML, q.Hash)
	}))
	mux.HandleFunc("GET /api/plans/{id}/versions", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		id := r.PathValue("id")
		if _, err := s.planFile(id); err != nil {
			return nil, err
		}
		return versions(s.cfg.PlansDir, id)
	}))
	mux.HandleFunc("GET /api/plans/{id}/versions/{version}", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		id, v := r.PathValue("id"), r.PathValue("version")
		if _, err := s.planFile(id); err != nil {
			return nil, err
		}
		return versionContent(s.cfg.PlansDir, id, v)
	}))
	s.fileChanges(mux, "plans", "plan", s.cfg.PlansDir, func(id string) error { _, err := s.planFile(id); return err },
		func(id string) string { return id })
	mux.HandleFunc("POST /api/plans/{id}/dryrun", s.member(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return s.runner.Estimate(r.Context(), runnerapi.PlanRequest{Plan: r.PathValue("id")})
	}))
}
