package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"hearth/internal/fault"
	"hearth/internal/shares"
)

// Open Cloud Mesh's own endpoints, at the addresses other servers look for
// (not under /api/v1): discovery, and the two calls another server makes
// to offer a share or to tell about one. They are protocol endpoints with
// their own key, the shared secret of the share they name, which the
// shares service checks; nothing else here needs signing in.

// MountOCM puts the OCM endpoints on mux.
func (s *Server) MountOCM(mux *http.ServeMux) {
	discovery := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.shares.Discover())
	}
	mux.HandleFunc("GET /ocm-provider/{$}", discovery)
	mux.HandleFunc("GET /ocm-provider/index.php", discovery)
	mux.HandleFunc("GET /ocm-provider", discovery)
	mux.HandleFunc("GET /.well-known/ocm", discovery)
	mux.HandleFunc("POST /ocm/shares", s.ocmShares)
	mux.HandleFunc("POST /ocm/notifications", s.ocmNotifications)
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
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		s.log.WarnContext(r.Context(), "OCM share unreadable", "err", err)
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Invalid JSON", "validationErrors": []any{}})
		return
	}
	name, err := s.shares.Receive(r.Context(), in)
	if err != nil {
		s.ocmFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"recipientDisplayName": name})
}

func (s *Server) ocmNotifications(w http.ResponseWriter, r *http.Request) {
	var in shares.IncomingNotification
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"message": "Invalid JSON", "validationErrors": []any{}})
		return
	}
	if err := s.shares.Notified(r.Context(), in); err != nil {
		s.ocmFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{})
}
