package embed

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// fake is a LiteLLM with one embedding model ("embedder") and one chat model;
// each vector is the text's length, so order can be checked.
func fake(t *testing.T) (*httptest.Server, *atomic.Int32, *atomic.Bool) {
	var calls atomic.Int32
	var down atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/model/info":
			_, _ = w.Write([]byte(`{"data":[{"model_name":"embedder","model_info":{"mode":"embedding"}},{"model_name":"chat","model_info":{"mode":"chat"}}]}`))
		case "/v1/embeddings":
			calls.Add(1)
			var in struct {
				Input []string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			var data []map[string]any
			for i, s := range in.Input {
				data = append(data, map[string]any{"index": i, "embedding": []float32{float32(len(s)), 1}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls, &down
}

func TestClient(t *testing.T) {
	srv, calls, down := fake(t)
	ctx := context.Background()
	if err := New(srv.URL, "key", "embedder", 2).Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := New(srv.URL, "key", "chat", 2).Check(ctx); err == nil || !strings.Contains(err.Error(), "not an embedding model") {
		t.Fatalf("chat: %v", err)
	}
	if err := New(srv.URL, "key", "missing", 2).Check(ctx); err == nil || !strings.Contains(err.Error(), "not offered") {
		t.Fatalf("missing: %v", err)
	}

	c := New(srv.URL, "key", "embedder", 2)
	texts := make([]string, 70)
	for i := range texts {
		texts[i] = strings.Repeat("w", i+1)
	}
	vecs, err := c.Embed(ctx, texts)
	if err != nil || len(vecs) != 70 || !c.Healthy() {
		t.Fatalf("embed: %v %d", err, len(vecs))
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("70 texts in batches of %d: %d calls", Batch, n)
	}
	for i := range texts {
		if vecs[i][0] != float32(i+1) {
			t.Fatalf("vector %d out of order", i)
		}
	}
	down.Store(true)
	if _, err := c.Embed(ctx, []string{"a"}); !errors.Is(err, ErrModel) || c.Healthy() {
		t.Fatalf("down: %v", err)
	}
}
