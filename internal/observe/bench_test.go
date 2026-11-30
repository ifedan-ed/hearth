package observe

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

// benchLogger is the production logger writing to nowhere.
func benchLogger() *slog.Logger {
	return newLogger(io.Discard, "info", nil)
}

// BenchmarkHTTP is the request path's own cost: the middleware around a
// mux route that answers 2 KB, logging the request line.
func BenchmarkHTTP(b *testing.B) {
	body := make([]byte, 2048)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	h := HTTP(benchLogger(), mux)
	req := httptest.NewRequest("GET", "/api/v1/files/42", nil)
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
	}
}

// BenchmarkBare is the same route without the middleware, for scale.
func BenchmarkBare(b *testing.B) {
	body := make([]byte, 2048)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
	req := httptest.NewRequest("GET", "/api/v1/files/42", nil)
	b.ReportAllocs()
	for b.Loop() {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
	}
}
