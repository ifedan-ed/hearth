package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"hearth/internal/fault"
	"hearth/internal/ocm"
	"hearth/internal/shares"
	"hearth/internal/talk"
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
	mux.HandleFunc("POST /ocm/invite-accepted", s.ocmTalk(s.invites, (*talk.Service).InviteAccepted))
	mux.HandleFunc("POST /ocm/talk/update", s.ocmTalk(s.talk, (*talk.Service).Updated))
	mux.HandleFunc("POST /ocm/talk/say", s.ocmTalk(s.talk, (*talk.Service).Said))
	mux.HandleFunc("POST /ocm/talk/keys", s.ocmTalk(s.talk, (*talk.Service).KeysAsked))
	mux.HandleFunc("POST /ocm/talk/file", s.ocmTalkFile)
	mux.HandleFunc("POST /ocm/talk/attach", s.ocmTalkAttach)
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
		writeJSON(w, f.Status, map[string]any{"code": f.Code, "message": f.Message, "validationErrors": []any{}})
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
	if in.ResourceType == talk.OfferType && s.talk != nil {
		name := talk.OfferedTo(from)
		err := s.shares.OfferAllowed(r.Context(), name)
		if err == nil {
			err = s.talk.Offered(r.Context(), from)
		}
		if err != nil {
			s.ocmFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"recipientDisplayName": name})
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
	if in.ResourceType == talk.OfferType && s.talk != nil {
		err = s.talk.Answered(r.Context(), from)
	} else {
		err = s.shares.Notified(r.Context(), from, in)
	}
	if err != nil {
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

// ocmTalk answers one of the calls the servers of a chat make to each
// other (internal/talk servers.go).
func (s *Server) ocmTalk(service *talk.Service, answer func(*talk.Service, context.Context, ocm.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var any json.RawMessage
		from, err := ocm.Read(r, talk.FarBody, &any)
		if err != nil || service == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"message": "Invalid JSON"})
			return
		}
		out, err := answer(service, r.Context(), from)
		if err != nil {
			s.ocmFail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// ocmTalkFile gives another server an attachment of a chat it has a copy of.
func (s *Server) ocmTalkFile(w http.ResponseWriter, r *http.Request) {
	from, err := ocm.ReadBytes(r, 16<<10)
	if err != nil || s.talk == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "Invalid JSON"})
		return
	}
	data, err := s.talk.Fetched(r.Context(), from)
	if err != nil {
		s.ocmFail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

// ocmTalkAttach keeps an attachment somebody of another server puts in a
// chat numbered here.
func (s *Server) ocmTalkAttach(w http.ResponseWriter, r *http.Request) {
	if s.talk == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"message": "No Talk"})
		return
	}
	id, err := s.talk.Attach(r.Context(), r.URL.Query(), func(limit int64) (ocm.Request, error) { return ocm.ReadBytes(r, limit) })
	if err != nil {
		s.ocmFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"id": id})
}
