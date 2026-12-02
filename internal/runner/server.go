package runner

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	"server-backup/internal/runnerapi"
)

// Handler serves the runner API. It is only reachable through the Unix socket.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		reply(w, e.Status(r.Context()), nil)
	})
	handle(mux, "/v1/drives/trust", func(r *http.Request, q runnerapi.TrustRequest) (any, error) {
		return nil, e.Trust(r.Context(), q.UUID, q.Name, q.AcceptRisk)
	})
	handle(mux, "/v1/drives/remove", func(_ *http.Request, q runnerapi.NameRequest) (any, error) {
		return nil, e.RemoveDrive(q.Name)
	})
	handle(mux, "/v1/drives/rename", func(_ *http.Request, q runnerapi.NameRequest) (any, error) {
		return nil, e.RenameDrive(q.Name, q.NewName)
	})
	handle(mux, "/v1/drives/settings", func(_ *http.Request, q runnerapi.DriveSettings) (any, error) {
		return nil, e.SetDrive(q)
	})
	handle(mux, "/v1/validate", func(r *http.Request, q runnerapi.ValidateRequest) (any, error) {
		return e.Validate(r.Context(), []byte(q.YAML))
	})
	handle(mux, "/v1/render", func(r *http.Request, q runnerapi.RenderRequest) (any, error) {
		return e.Render(r.Context(), []byte(q.Template), q.Values)
	})
	mux.HandleFunc("GET /v1/step-types", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, e.StepTypes(), nil)
	})
	mux.HandleFunc("GET /v1/health", func(w http.ResponseWriter, r *http.Request) {
		reply(w, e.Health(r.Context()), nil)
	})
	handle(mux, "/v1/dumps/validate", func(r *http.Request, q runnerapi.ValidateRequest) (any, error) {
		return e.ValidateDumps(r.Context(), []byte(q.YAML))
	})
	handle(mux, "/v1/dumps/run", func(r *http.Request, q runnerapi.DumpRequest) (any, error) {
		return nil, e.RunDump(r.Context(), q.Name)
	})
	mux.HandleFunc("GET /v1/drives/candidates", func(w http.ResponseWriter, r *http.Request) {
		list, err := e.Candidates(r.Context())
		reply(w, list, err)
	})
	handle(mux, "/v1/drives/format", func(r *http.Request, q runnerapi.FormatRequest) (any, error) {
		return e.FormatDrive(r.Context(), q)
	})
	handle(mux, "/v1/drives/trust-encrypted", func(r *http.Request, q runnerapi.TrustEncryptedRequest) (any, error) {
		return nil, e.TrustEncrypted(r.Context(), q)
	})
	handle(mux, "/v1/drives/unlock", func(r *http.Request, q runnerapi.UnlockRequest) (any, error) {
		return nil, e.Unlock(r.Context(), q)
	})
	mux.HandleFunc("GET /v1/config/drives", func(w http.ResponseWriter, _ *http.Request) {
		cfg, err := e.ExportDrives()
		reply(w, cfg, err)
	})
	handle(mux, "/v1/config/drives", func(_ *http.Request, q runnerapi.ImportDrivesRequest) (any, error) {
		return e.ImportDrives(q)
	})
	handle(mux, "/v1/estimate", func(r *http.Request, q runnerapi.PlanRequest) (any, error) {
		return e.DryRun(r.Context(), q)
	})
	handle(mux, "/v1/start", func(r *http.Request, q runnerapi.PlanRequest) (any, error) {
		return e.Start(r.Context(), q)
	})
	handle(mux, "/v1/stop", func(*http.Request, struct{}) (any, error) { return nil, e.Stop() })
	handle(mux, "/v1/eject", func(r *http.Request, q runnerapi.EjectRequest) (any, error) {
		return nil, e.Eject(r.Context(), q.UUID)
	})
	mux.HandleFunc("GET /v1/browse", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		list, err := e.Browse(r.Context(), q.Get("uuid"), q.Get("path"))
		reply(w, list, err)
	})
	handle(mux, "/v1/restore", func(r *http.Request, q runnerapi.RestoreRequest) (any, error) {
		return e.Restore(r.Context(), q)
	})
	handle(mux, "/v1/restore-test", func(r *http.Request, q runnerapi.RestoreTestRequest) (any, error) {
		return e.RestoreTest(r.Context(), q)
	})
	mux.HandleFunc("GET /v1/jobs", func(w http.ResponseWriter, _ *http.Request) {
		jobs, err := e.Jobs()
		reply(w, jobs, err)
	})
	mux.HandleFunc("GET /v1/jobs/{id}/log", func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		chunk, err := e.JobLog(r.PathValue("id"), offset)
		reply(w, chunk, err)
	})
	mux.HandleFunc("GET /v1/runs", func(w http.ResponseWriter, _ *http.Request) {
		runs, err := e.Runs()
		reply(w, runs, err)
	})
	mux.HandleFunc("GET /v1/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		run, err := e.Run(r.PathValue("id"))
		reply(w, run, err)
	})
	mux.HandleFunc("GET /v1/runs/{id}/log", func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
		chunk, err := e.Log(r.PathValue("id"), offset)
		reply(w, chunk, err)
	})
	return mux
}

func handle[T any](mux *http.ServeMux, path string, fn func(*http.Request, T) (any, error)) {
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		var q T
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&q); err != nil {
			reply(w, nil, apiErr(runnerapi.CodeBadRequest, "invalid request: %v", err))
			return
		}
		out, err := fn(r, q)
		reply(w, out, err)
	})
}

var statusFor = map[string]int{
	runnerapi.CodeBadRequest: 400, runnerapi.CodeNotFound: 404, runnerapi.CodeBusy: 409,
	runnerapi.CodeInvalidPlan: 422, runnerapi.CodeNoDrive: 409, runnerapi.CodeUntrustedDrive: 409,
	runnerapi.CodeDriveNotInPlan: 409, runnerapi.CodeDriveFailing: 409,
	runnerapi.CodeNotEmpty: 409, runnerapi.CodeWrongKey: 403,
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		var e *runnerapi.Error
		if !errors.As(err, &e) {
			log.Printf("internal error: %v", err)
			e = apiErr(runnerapi.CodeInternal, "%v", err)
		}
		status := statusFor[e.Code]
		if status == 0 {
			status = 500
		}
		w.WriteHeader(status)
		v = e
	}
	if v == nil {
		v = struct{}{}
	}
	_ = json.NewEncoder(w).Encode(v)
}
