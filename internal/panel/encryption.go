package panel

// Encrypted drives. The runner does the work and enforces which drives may be
// formatted; the panel checks who is asking. Recovery keys pass through here
// and are never stored or logged.

import (
	"net/http"

	"server-backup/internal/runnerapi"
)

func (s *Server) encryptionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/drives/candidates", s.authed(func(_ http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		return s.runner.Candidates(r.Context())
	}))
	// Erasing a drive needs the password as well as the typed confirmation.
	mux.HandleFunc("POST /api/drives/format", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			runnerapi.FormatRequest
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		note(r, q.Name, "confirmed: "+q.Confirm)
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		return s.runner.FormatDrive(r.Context(), q.FormatRequest)
	}))
	mux.HandleFunc("POST /api/drives/trust-encrypted", s.authed(func(w http.ResponseWriter, r *http.Request, who Session) (any, error) {
		var q struct {
			runnerapi.TrustEncryptedRequest
			Password string `json:"password"`
		}
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		note(r, q.Name, "key "+q.Mode)
		if err := s.confirm(r, who, q.Password); err != nil {
			return nil, err
		}
		return nil, s.runner.TrustEncrypted(r.Context(), q.TrustEncryptedRequest)
	}))
	mux.HandleFunc("POST /api/drives/unlock", s.authed(func(w http.ResponseWriter, r *http.Request, _ Session) (any, error) {
		var q runnerapi.UnlockRequest
		if err := decode(w, r, &q); err != nil {
			return nil, err
		}
		note(r, q.UUID)
		// Guessing is hopeless against a 160-bit key; this only limits noise.
		release, ok := s.limit.attempt(timeNow(), limit{"unlock:" + clientIP(r).String(), maxFailures})
		if !ok {
			return nil, errTooMany
		}
		err := s.runner.Unlock(r.Context(), q)
		if err == nil {
			release()
		}
		return nil, err
	}))
}
