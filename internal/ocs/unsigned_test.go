package ocs

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"hearth/internal/fault"
	"hearth/internal/files"
)

// A sync app is told it is signed out (401) only when its sign-in was
// refused, never when Hearth could not look it up or asks it to wait.
func TestSignedOutOnlyWhenRefused(t *testing.T) {
	var with error
	mux := http.NewServeMux()
	New(Deps{Log: slog.New(slog.DiscardHandler), Authenticate: func(http.ResponseWriter, *http.Request) (files.User, error) { return files.User{}, with }}).Mount(mux)
	for _, c := range []struct {
		name string
		err  error
		want int
	}{
		{"a wrong password", fault.New(401, "unauthorized", "Sign in"), 401},
		{"not for this", fault.New(403, "scope", "Not with this password"), 401},
		{"too many tries", fault.TooMany(time.Minute), 429},
		{"the database away", errors.New("connection refused"), 503},
	} {
		with = c.err
		for _, path := range []string{"/ocs/v2.php/cloud/user", "/ocs/v2.php/apps/notifications/api/v2/notifications", "/avatar/ada/64"} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
			if w.Code != c.want || (w.Header().Get("Retry-After") != "") != (c.want == 429) {
				t.Errorf("%s, %s: %d, Retry-After %q", c.name, path, w.Code, w.Header().Get("Retry-After"))
			}
		}
	}
}
