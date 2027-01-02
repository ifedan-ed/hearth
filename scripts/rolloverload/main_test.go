package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The load counts what it sends and tells a refused request from a
// served one: against a stand-in that answers everything, nothing
// fails; against one that refuses writes for a moment, each refused
// write is counted and printed; and so is a write that never gets an
// answer.
func TestLoadCountsFailures(t *testing.T) {
	var refuse, hang atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch {
		case r.URL.Path == "/api/v1/auth/signin":
			_, _ = w.Write([]byte(`{"csrf":"tok"}`))
		case r.URL.Path == "/api/v1/events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond) // then the server ends it
		case r.Method == "PUT" && hang.Load():
			<-r.Context().Done() // never answers
		case r.Method == "PUT" && refuse.Load():
			http.Error(w, "back in a minute", http.StatusServiceUnavailable)
		default:
			if r.Method != "GET" && r.Header.Get("X-CSRF-Token") != "tok" {
				http.Error(w, "no token", http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	load := func(d time.Duration) (*tally, string) {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		p, err := signIn(context.Background(), srv.URL, "alice", "pw")
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		tl := &tally{out: &out}
		run(ctx, p, tl, time.Hour)
		return tl, out.String()
	}
	ok, said := load(500 * time.Millisecond)
	if ok.failed.Load() != 0 || ok.requests.Load() < 10 || ok.streams.Load() < 2 || ok.uploads.Load() != 1 {
		t.Fatalf("a server that answers everything: %d failed of %d, %d streams, %d uploads\n%s", ok.failed.Load(), ok.requests.Load(), ok.streams.Load(), ok.uploads.Load(), said)
	}
	refuse.Store(true)
	bad, said := load(300 * time.Millisecond)
	if bad.failed.Load() == 0 || !strings.Contains(said, "FAILED PUT") || !strings.Contains(said, "503") {
		t.Fatalf("a server that refuses writes: %d failed\n%s", bad.failed.Load(), said)
	}
	hang.Store(true)
	defer func(d time.Duration) { patience = d }(patience)
	patience = 50 * time.Millisecond
	stuck, said := load(500 * time.Millisecond)
	if stuck.failed.Load() == 0 || !strings.Contains(said, "note-") {
		t.Fatalf("a server that never answers a write: %d failed\n%s", stuck.failed.Load(), said)
	}
}
