package embed

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestHealthy: nothing is said against a model nobody asked yet, nor for a
// call its own caller gave up (a search typed over); one that fails is.
func TestHealthy(t *testing.T) {
	asked, down := make(chan struct{}, 1), false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		asked <- struct{}{}
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := New(srv.URL, "key", "embedder", 1)
	if !c.Healthy() {
		t.Fatal("not answering before any call")
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-asked; cancel() }()
	if _, err := c.Embed(ctx, []string{"a"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("given up: %v", err)
	}
	if !c.Healthy() {
		t.Fatal("a call given up counts against the model")
	}
	down = true
	if _, err := c.Embed(context.Background(), []string{"a"}); !errors.Is(err, ErrModel) || c.Healthy() {
		t.Fatalf("down: %v, healthy %v", err, c.Healthy())
	}
}
