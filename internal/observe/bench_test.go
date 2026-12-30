package observe

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"

	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"hearth/internal/telemetry"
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

// BenchmarkHTTPTelemetry is BenchmarkHTTP with timelines and logs on, sent
// in batches to a receiver that costs nothing.
func BenchmarkHTTPTelemetry(b *testing.B) {
	stop, err := telemetry.StartWith(context.Background(), "hearth", "bench", telemetry.Sinks{
		Spans: sdktrace.NewBatchSpanProcessor(tracetest.NewNoopExporter()), Logs: sdklog.NewBatchProcessor(nowhere{})})
	if err != nil {
		b.Fatal(err)
	}
	defer stop()
	BenchmarkHTTP(b)
}

// BenchmarkHTTPReceiver sends to a real address over OTLP: one that
// answers, and one that is gone.
func BenchmarkHTTPReceiver(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }))
	defer srv.Close()
	for name, url := range map[string]string{"answers": srv.URL, "gone": "http://127.0.0.1:1"} {
		b.Run(name, func(b *testing.B) {
			b.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", url)
			stop, err := telemetry.Start(context.Background(), telemetry.Signals{Traces: true, Logs: true}, "hearth", "bench", slog.New(slog.DiscardHandler))
			if err != nil {
				b.Fatal(err)
			}
			defer stop()
			BenchmarkHTTP(b)
			var m runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&m)
			b.ReportMetric(float64(m.HeapAlloc)/(1<<20), "MB-held")
		})
	}
}

// nowhere takes log records and does nothing.
type nowhere struct{}

func (nowhere) Export(context.Context, []sdklog.Record) error { return nil }
func (nowhere) Shutdown(context.Context) error                { return nil }
func (nowhere) ForceFlush(context.Context) error              { return nil }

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
