package httpapi

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"hearth/internal/config"
)

func TestPrivateInvitationHeaders(t *testing.T) {
	s := &Server{cfg: &config.Config{PublicURL: &url.URL{Scheme: "https", Host: "hearth.test"}}}
	h := s.SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	for _, path := range []string{
		"/p/booking/example/event.ics", "/p/book/visit?move=example", "/p/booking/example/cancel",
		"/p/poll/example", "/p/zones?return=private", "/p/calendar/example", "/meet/example", "/join/example",
		"/api/v1/talk/meet/example", "/s/example",
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("missing private response policy on %s", path)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/calendar", nil))
	if w.Header().Get("Referrer-Policy") != "same-origin" {
		t.Error("ordinary page policy changed")
	}
}
