package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestMeetingProblem names each kind of failed connection test from the
// errors an HTTP client really gives.
func TestMeetingProblem(t *testing.T) {
	get := func(ctx context.Context, url string) error {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		res, err := http.DefaultClient.Do(req)
		if err == nil {
			res.Body.Close()
		}
		return err
	}
	// A certificate nobody trusts (httptest's own).
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer tlsSrv.Close()
	if p := meetingProblem(get(t.Context(), tlsSrv.URL)); p != "certificate" {
		t.Fatalf("untrusted certificate: %q", p)
	}
	// Nothing listening.
	gone := httptest.NewServer(nil)
	addr := gone.URL
	gone.Close()
	if p := meetingProblem(get(t.Context(), addr)); p != "unreachable" {
		t.Fatalf("closed port: %q", p)
	}
	// No answer in time.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if p := meetingProblem(get(ctx, slow.URL)); p != "timeout" {
		t.Fatalf("slow server: %q", p)
	}
	if p := meetingProblem(errors.New("plugNmeet refused isRoomActive")); p != "refused" {
		t.Fatalf("refusal: %q", p)
	}
	if meetingProblem(nil) != "" {
		t.Fatal("success named a problem")
	}

	var gate meetingTests
	now := time.Now()
	if !gate.take("talk", now) || gate.take("talk", now.Add(time.Second)) || !gate.take("plugnmeet", now) ||
		!gate.take("talk", now.Add(meetingTestEvery)) {
		t.Fatal("tests not spaced per service")
	}
}
