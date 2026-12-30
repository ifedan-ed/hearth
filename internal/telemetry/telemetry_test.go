package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// keep turns timelines on for the test and hands back what they drew.
func keep(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	stop, err := StartWith(context.Background(), "hearth", "test", Sinks{Spans: rec})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return rec
}

func TestOffDrawsNothing(t *testing.T) {
	ctx := context.Background()
	got, span := Begin(ctx, "request", trace.SpanKindServer)
	if got != ctx || span.IsRecording() || On(got) || ID(got) != "" || Step(got, "x").IsRecording() {
		t.Fatal("something is drawn with timelines off")
	}
}

// A call is a step of its request with the service's name and the status,
// until its answer is read; the address, the headers and the bodies are
// not in it, and the service is told nothing.
func TestCallSaysNothingOfItsAddress(t *testing.T) {
	var sent http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = r.Header.Clone()
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, "salary answer")
	}))
	defer srv.Close()
	rec := keep(t)
	ctx, span := Begin(context.Background(), "request", trace.SpanKindServer)
	c := &http.Client{Transport: Transport("office", nil)}
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/salary/dan?token=salary", strings.NewReader("salary"))
	req.Header.Set("Authorization", "Bearer salary")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(rec.Ended()); n != 0 {
		t.Fatalf("%d steps ended before the answer was read", n)
	}
	_ = res.Body.Close()
	span.End()
	got := tracetest.SpanStubsFromReadOnlySpans(rec.Ended())
	if len(got) != 2 || got[0].Name != "office POST" || got[0].Parent.SpanID() != got[1].SpanContext.SpanID() || got[0].Status.Code.String() != "Error" {
		t.Fatalf("spans: %+v", got)
	}
	all, _ := json.Marshal(got)
	for _, secret := range []string{"salary", "127.0.0.1", "Bearer"} {
		if strings.Contains(string(all), secret) {
			t.Errorf("%q is in a span: %s", secret, all)
		}
	}
	if sent.Get("Traceparent") != "" {
		t.Error("a traceparent was sent")
	}
}

// Outside a timeline, and after one ended (an open event stream), nothing
// is added.
func TestNothingOutsideATimeline(t *testing.T) {
	rec := keep(t)
	if Step(context.Background(), "ClaimJobs").IsRecording() {
		t.Error("a step without a timeline")
	}
	ctx, _ := Begin(context.Background(), "request", trace.SpanKindServer)
	Opened(ctx, "GET event stream")
	if Step(ctx, "Later").IsRecording() || len(rec.Ended()) != 1 || rec.Ended()[0].Name() != "GET event stream" {
		t.Errorf("after the stream opened: %v", rec.Ended())
	}
}

// receiver starts timelines sent to url, as a server with the setting does.
func receiver(t *testing.T, url string) (stop func()) {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", url)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-key=k")
	stop, err := Start(context.Background(), Signals{true, true, true}, "hearth", "test", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return stop
}

// All three kinds arrive at their standard addresses with the receiver's
// key before the stop returns: a timeline, a log line that names it and
// says an error's place, and a number of /metrics under its own name.
func TestSendsToTheReceiver(t *testing.T) {
	var mu sync.Mutex
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got[r.URL.Path] += r.Header.Get("X-Key") + " " + string(b)
		mu.Unlock()
	}))
	defer srv.Close()
	stop := receiver(t, srv.URL)
	log := slog.New(LogHandler(slog.DiscardHandler))
	if log.Enabled(context.Background(), slog.LevelError) {
		t.Error("the receiver has lines the log does not")
	}
	log = slog.New(LogHandler(slog.NewJSONHandler(io.Discard, nil)))
	ctx, span := Begin(context.Background(), "GET /files/{id}", trace.SpanKindServer)
	log.ErrorContext(ctx, "request failed", "err", errors.New("disk full"))
	log.DebugContext(ctx, "too fine")
	BrowserError(ctx, "/meet", "r1", "is not a function", "at a.js")
	span.End()
	stop()
	mu.Lock()
	defer mu.Unlock()
	id := span.SpanContext().TraceID()
	for path, wants := range map[string][]string{
		"/v1/traces":  {"k ", "GET /files/{id}", string(id[:])},
		"/v1/logs":    {"k ", "request failed", "exception.message", "disk full", "exception.stacktrace", "telemetry_test.go", string(id[:]), "hearth-web", "is not a function"},
		"/v1/metrics": {"k ", "go_goroutines"},
	} {
		for _, want := range wants {
			if !strings.Contains(got[path], want) {
				t.Errorf("%s has no %q (%d bytes)", path, want, len(got[path]))
			}
		}
	}
	if strings.Contains(got["/v1/logs"], "too fine") {
		t.Error("a line under the log's level was sent")
	}
	if strings.Contains(got["/v1/logs"], "0x") {
		t.Error("the stack says what the calls were given")
	}
}

// A receiver that never answers, or is not there, holds up neither the
// requests (far more spans than the queue takes) nor the stop.
func TestReceiverNeverHoldsUp(t *testing.T) {
	hang := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer slow.Close()
	defer close(hang)
	gone := httptest.NewServer(nil)
	gone.Close()
	for name, url := range map[string]string{"slow": slow.URL, "gone": gone.URL} {
		t.Run(name, func(t *testing.T) {
			stop := receiver(t, url)
			log := slog.New(LogHandler(slog.NewJSONHandler(io.Discard, nil)))
			start := time.Now()
			for range 50_000 {
				ctx, span := Begin(context.Background(), "request", trace.SpanKindServer)
				log.InfoContext(ctx, "request")
				span.End()
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("50,000 requests took %v", took)
			}
			start = time.Now()
			stop()
			if took := time.Since(start); took > flushTime+3*time.Second {
				t.Errorf("the stop took %v", took)
			}
		})
	}
}
