package mailprov

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"hearth/internal/jobs"
	"hearth/internal/testenv"
)

func TestOwnershipSignoutRetry(t *testing.T) {
	const address = "shop@example.org"
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Account string }
		if r.Method != "POST" || r.URL.Path != "/api/hearth/end-sign-ins" || r.Header.Get("Authorization") != "Bearer fixture" ||
			json.NewDecoder(r.Body).Decode(&in) != nil || in.Account != address {
			t.Error("wrong sign-out request")
		}
		if calls.Add(1) <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	pool, log := testenv.Postgres(t), slog.New(slog.DiscardHandler)
	runner := jobs.New(pool, log, 1)
	s := New(Deps{Pool: pool, Jobs: runner, Channel: true, Client: NewClient(server.URL, "fixture", nil), Log: log})
	s.RegisterJobs(runner)

	// A disconnected caller cannot cancel the notification or its handoff.
	ctx := t.Context()
	request, cancel := context.WithCancel(ctx)
	cancel()
	before := time.Now()
	s.endOwnershipSignins(request, address)
	var payload []byte
	err := pool.QueryRow(ctx, `SELECT payload FROM jobs WHERE kind=$1 AND state='pending'`, kindEndSignins).Scan(&payload)
	if err != nil || calls.Load() != 1 {
		t.Fatalf("initial calls %d, queued retry: %v", calls.Load(), err)
	}
	var queued pendingSignout
	if err := json.Unmarshal(payload, &queued); err != nil || queued.Account != address ||
		queued.Until.Before(before.Add(5*time.Minute)) || queued.Until.After(time.Now().Add(5*time.Minute)) {
		t.Fatalf("wrong retry payload: %+v, %v", queued, err)
	}
	if err := s.retrySignout(ctx, payload); !errors.Is(err, ErrUnavailable) || jobs.IsPermanent(err) {
		t.Fatalf("expected a retryable outage, got %v", err)
	}
	if err := s.retrySignout(ctx, payload); err != nil || calls.Load() != 3 {
		t.Fatalf("recovery after %d calls: %v", calls.Load(), err)
	}
	queued.Until = time.Now().Add(-time.Second)
	expired, err := json.Marshal(queued)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.retrySignout(ctx, expired); err != nil || calls.Load() != 3 {
		t.Fatalf("expired retry reached Mail or failed: %d calls, %v", calls.Load(), err)
	}
}
