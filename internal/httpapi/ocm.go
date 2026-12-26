package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"hearth/internal/fault"
	"hearth/internal/ocm"
	"hearth/internal/shares"
)

// Open Cloud Mesh's own endpoints, at the addresses other servers look for
// (not under /api/v1): discovery and this server's keys, and the calls
// another server makes to offer a share or to tell about one. Nobody signs
// in to them: the shares service judges which server a request comes from
// (internal/ocm). Beside them is Hearth's own /ocm/people, for connected
// servers (internal/shares people.go).

// MountOCM puts the OCM endpoints on mux.
func (s *Server) MountOCM(mux Mux) {
	mux.HandleFunc("GET /.well-known/ocm", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.ocm.Document(false))
	})
	older := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.ocm.Document(true))
	}
	mux.HandleFunc("GET /ocm-provider/{$}", older)
	mux.HandleFunc("GET /ocm-provider/index.php", older)
	mux.HandleFunc("GET /ocm-provider", older)
	mux.HandleFunc("GET /ocm/jwks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, s.ocm.Keys())
	})
	mux.HandleFunc("POST /ocm/shares", s.ocmShares)
	mux.HandleFunc("POST /ocm/notifications", s.ocmNotifications)
	mux.HandleFunc("POST /ocm/people", s.ocmPeople)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ocmFail answers in OCM's error shape.
func (s *Server) ocmFail(w http.ResponseWriter, r *http.Request, err error) {
	var f *fault.Error
	if errors.As(err, &f) {
		s.log.WarnContext(r.Context(), "OCM request refused", "path", r.URL.Path, "status", f.Status, "reason", f.Message)
		writeJSON(w, f.Status, map[string]any{"message": f.Message, "validationErrors": []any{}})
		return
	}
	s.log.ErrorContext(r.Context(), "OCM request failed", "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]any{"message": "Internal error"})
}

func (s *Server) ocmShares(w http.ResponseWriter, r *http.Request) {
	var in shares.IncomingShare
	from, err := ocm.Read(r, 64<<10, &in)
	if err != nil {
		s.log.WarnContext(r.Context(), "OCM share unreadable", "err", err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Invalid JSON", "validationErrors": []any{}})
		return
	}
	name, err := s.shares.Receive(r.Context(), from, in)
	if err != nil {
		s.ocmFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"recipientDisplayName": name})
}

func (s *Server) ocmNotifications(w http.ResponseWriter, r *http.Request) {
	var in shares.IncomingNotification
	from, err := ocm.Read(r, 64<<10, &in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Invalid JSON", "validationErrors": []any{}})
		return
	}
	if err := s.shares.Notified(r.Context(), from, in); err != nil {
		s.ocmFail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) ocmPeople(w http.ResponseWriter, r *http.Request) {
	var in shares.PeopleRequest
	from, err := ocm.Read(r, 16<<10, &in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Invalid JSON", "validationErrors": []any{}})
		return
	}
	out, err := s.shares.AnswerPeople(r.Context(), from, in)
	if err != nil {
		s.ocmFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
