package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"hearth/internal/config"
	"hearth/internal/jobs"
	"hearth/internal/telemetry"
)

// records keeps the log records a test sent, as text.
type records struct {
	mu  sync.Mutex
	all []string
}

func (r *records) OnEmit(_ context.Context, rec *sdklog.Record) error {
	text := rec.Body().String()
	rec.WalkAttributes(func(kv attribute.KeyValue) bool {
		text += " " + string(kv.Key) + "=" + kv.Value.String()
		return true
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = append(r.all, text)
	return nil
}
func (*records) Enabled(context.Context, sdklog.EnabledParameters) bool { return true }
func (*records) Shutdown(context.Context) error                         { return nil }
func (*records) ForceFlush(context.Context) error                       { return nil }

// TestTelemetry: requests and jobs of a whole Hearth are drawn with their
// queries, their log lines are sent, and nothing a person is, wrote, named or searched for is in any
// span or record; nor is a link's token, a request's address or header, or the words
// of an error.
func TestTelemetry(t *testing.T) {
	rec, said := tracetest.NewSpanRecorder(), &records{}
	stop, err := telemetry.StartWith(context.Background(), "hearth", "test", telemetry.Sinks{Spans: rec, Logs: said})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	e := newEnv(t, func(c *config.Config) { c.LogLevel = "info" })
	e.user("quillfeather", false, "user")
	e.setProfile("quillfeather", "Quillfeather Name", "quillfeather@example.com")
	c := e.client()
	must(t, c.signin("quillfeather", pw), 200)
	must(t, c.put("/quillfeather-salary.txt", "quillfeather text"), 200)
	must(t, c.do("GET", "/api/v1/files/list?path=/", nil), 200)
	must(t, c.do("GET", "/api/v1/search?q=quillfeather", nil), 200)
	link := must(t, c.do("POST", "/api/v1/shares", map[string]any{"path": "/quillfeather-salary.txt", "type": "link", "permissions": 1}), 201)
	token, _ := link.body["token"].(string)
	if token == "" {
		t.Fatalf("no token: %s", link.raw)
	}
	e.client().do("GET", "/api/v1/public/"+token, nil)
	c.raw("GET", "/api/v1/files/list?path=/quillfeather-gone", nil, map[string]string{"User-Agent": "quillfeather-agent",
		"Traceparent": "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"})

	e.app.Jobs.Register(jobs.Kind{Name: "test.timeline", MaxAttempts: 1, Handler: func(ctx context.Context, _ json.RawMessage) error {
		_, _ = e.app.Pool.Exec(ctx, "SELECT 'quillfeather' FROM users WHERE username = $1", "quillfeather")
		return jobs.Permanent(errors.New("disk full for quillfeather@example.com"))
	}})
	e.runJobs()
	if _, err := e.app.Jobs.Enqueue(context.Background(), "test.timeline", "", map[string]string{"who": "quillfeather"}, time.Now()); err != nil {
		t.Fatal(err)
	}

	find := func(name string) *tracetest.SpanStub {
		for _, s := range tracetest.SpanStubsFromReadOnlySpans(rec.Ended()) {
			if s.Name == name {
				return &s
			}
		}
		return nil
	}
	for end := time.Now().Add(10 * time.Second); find("job test.timeline") == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the job was not drawn")
		}
	}
	job, list := find("job test.timeline"), find("GET /api/v1/files/list")
	if job.Status.Code.String() != "Error" {
		t.Errorf("the failed job's status: %v", job.Status)
	}
	if list == nil {
		t.Fatal("the listing was not drawn under its route")
	}
	steps, all := map[string]int{}, []string{}
	for _, s := range tracetest.SpanStubsFromReadOnlySpans(rec.Ended()) {
		if s.Parent.IsValid() {
			steps[s.SpanContext.TraceID().String()]++
		}
		if s.SpanContext.TraceID().String() == "0af7651916cd43dd8448eb211c80319c" {
			t.Error("a visitor's traceparent was taken over")
		}
		b, _ := json.Marshal(s)
		all = append(all, string(b))
	}
	said.mu.Lock()
	defer said.mu.Unlock()
	if text := strings.Join(said.all, "\n"); !strings.Contains(text, "/api/v1/files/list") || !strings.Contains(text, "disk full") {
		t.Errorf("the request's line or the job's error was not sent: %s", text)
	}
	for _, one := range append(all, said.all...) {
		for _, secret := range []string{"quillfeather", "Quillfeather", "salary", token, "example.com", "127.0.0.1", c.csrf} {
			if strings.Contains(one, secret) {
				t.Errorf("%q was sent: %s", secret, one)
			}
		}
	}
	for what, s := range map[string]*tracetest.SpanStub{"listing": list, "job": job} {
		if steps[s.SpanContext.TraceID().String()] == 0 {
			t.Errorf("the %s has no queries in it", what)
		}
	}
}
