package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"hearth/internal/reqctx"
	"hearth/internal/telemetry"
)

// lines decodes the JSON lines written to buf.
func lines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not JSON: %q", l)
		}
		out = append(out, m)
	}
	return out
}

// The request line: route template, status, size, time, request id and the
// account's id; never the path, the query or a name in it. A line the
// handler logs with the request's context carries the same id, and the
// answer names it in X-Request-Id.
func TestRequestLine(t *testing.T) {
	var buf bytes.Buffer
	log := newLogger(&buf, "info", nil)
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /remote.php/dav/files/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		reqctx.SetUser(r.Context(), 7)
		log.ErrorContext(r.Context(), "request failed", "err", errors.New("disk full"))
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("nope"))
	})
	h := HTTP(log, mux)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("PUT", "/remote.php/dav/files/dan/Taxes%202026/salary.pdf?token=abc", nil))
	got := lines(t, &buf)
	if len(got) != 2 {
		t.Fatalf("%d lines: %s", len(got), buf.String())
	}
	errLine, req := got[0], got[1]
	rid := w.Header().Get("X-Request-Id")
	if rid == "" || req["rid"] != rid || errLine["rid"] != rid {
		t.Fatalf("request id: header %q, request line %v, error line %v", rid, req["rid"], errLine["rid"])
	}
	if req["route"] != "/remote.php/dav/files/{rest...}" || req["status"] != float64(500) || req["bytes"] != float64(4) ||
		req["user"] != float64(7) || req["method"] != "PUT" {
		t.Fatalf("request line: %v", req)
	}
	if _, ok := req["ms"].(float64); !ok { // JSON numbers decode as float64
		t.Fatalf("no time: %v", req)
	}
	for _, secret := range []string{"salary", "Taxes", "dan/", "token", "abc"} {
		if strings.Contains(buf.String(), secret) {
			t.Fatalf("%q reached the log: %s", secret, buf.String())
		}
	}
}

func TestPrivateInvitationRequestLog(t *testing.T) {
	for _, path := range []string{"/p/booking/", "/p/book/", "/p/poll/", "/meet/", "/api/v1/talk/meet/", "/api/v1/meeting-connections/"} {
		var buf bytes.Buffer
		mux := http.NewServeMux()
		mux.HandleFunc("GET "+path+"{item}", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "/meet/privateLocation")
			w.WriteHeader(http.StatusSeeOther)
		})
		r := httptest.NewRequest("GET", path+"privateItem?state=privateState&code=privateCode", nil)
		r.Header.Set("Referer", "https://hearth.test/p/booking/privateSource")
		r.Header.Set("X-Talk-Guest", "privateGuest")
		HTTP(newLogger(&buf, "info", nil), Pattern(mux)).ServeHTTP(httptest.NewRecorder(), r)
		got := lines(t, &buf)
		if len(got) != 1 || got[0]["route"] != path+"{item}" || got[0]["status"] != float64(303) ||
			strings.Contains(buf.String(), "private") {
			t.Errorf("unexpected access log for %s", path)
		}
	}
}

// Health checks are not logged; a request nobody signed has no user.
func TestHealthAndAnonymous(t *testing.T) {
	var buf bytes.Buffer
	log := newLogger(&buf, "info", nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {})
	h := HTTP(log, mux)
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/healthz", nil))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/files/x", nil))
	got := lines(t, &buf)
	if len(got) != 1 || got[0]["route"] != "/" {
		t.Fatalf("lines: %s", buf.String())
	}
	if _, ok := got[0]["user"]; ok {
		t.Fatalf("an unsigned request has a user: %v", got[0])
	}
}

// The scrubbing policy, line by line (scrub.go).
func TestScrub(t *testing.T) {
	var buf bytes.Buffer
	log := newLogger(&buf, "info", nil)
	log.Warn("virus found", "path", "Holiday/beach.jpg", "user", "dan", "file", 12)
	log.Warn("virus found", "path", "Holiday/beach.jpg", "user", int64(3))
	log.Warn("mail not queued", "to", "dan@example.com", "token", "s3cr3t", "err", errors.New("refused for dan@example.com?x=1"))
	log.Warn("engine refused", "body", strings.Repeat("x", 2000))
	log.Warn("bot not reached", "url", "https://bot.example.com/hook/s3cr3t", "signature", "sha256=abc")
	got := lines(t, &buf)
	p := got[0]["path"].(string)
	if !strings.HasPrefix(p, "~") || len(p) != 9 || got[1]["path"] != p {
		t.Fatalf("path pseudonym %q, then %v", p, got[1]["path"])
	}
	if got[0]["user"] == "dan" || got[1]["user"] != float64(3) || got[0]["file"] != float64(12) {
		t.Fatalf("user and file: %v %v", got[0], got[1])
	}
	if got[2]["token"] != "[redacted]" || got[2]["err"] != "refused for [redacted][redacted]" {
		t.Fatalf("secrets: %v", got[2])
	}
	if strings.Contains(buf.String(), "example.com") || strings.Contains(buf.String(), "beach") {
		t.Fatalf("a name reached the log: %s", buf.String())
	}
	if b := got[3]["body"].(string); len(b) > maxText+4 {
		t.Fatalf("body not cut: %d bytes", len(b))
	}
	if got[4]["url"] != "[redacted]" || got[4]["signature"] != "[redacted]" {
		t.Fatalf("a bot's address or signature: %v", got[4])
	}
}

// A file copied into the response keeps the server's sendfile path
// (ReadFrom) and is counted.
func TestReadFromCounted(t *testing.T) {
	var buf bytes.Buffer
	log := newLogger(&buf, "info", nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /f", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(io.ReaderFrom); !ok {
			t.Error("the writer hides ReadFrom")
		}
		http.ServeContent(w, r, "f", time.Time{}, bytes.NewReader(make([]byte, 5000)))
	})
	HTTP(log, mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/f", nil))
	if got := lines(t, &buf); got[0]["bytes"] != float64(5000) {
		t.Fatalf("bytes: %v", got[0])
	}
}

// A middleware between HTTP and the mux that copies the request (as
// NativeApps does to carry the app) still leaves the mux's pattern as the
// route, through Pattern; without Pattern it is "unmatched".
func TestRouteThroughCopyingMiddleware(t *testing.T) {
	type key struct{}
	copying := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), key{}, "app")))
		})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/v1/files/content", func(w http.ResponseWriter, r *http.Request) {})
	for _, c := range []struct {
		h    http.Handler
		want string
	}{
		{copying(Pattern(mux)), "/api/v1/files/content"},
		{copying(mux), "unmatched"},
	} {
		var buf bytes.Buffer
		HTTP(newLogger(&buf, "info", nil), c.h).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("PUT", "/api/v1/files/content?path=x", nil))
		if got := lines(t, &buf); len(got) != 1 || got[0]["route"] != c.want {
			t.Fatalf("want route %q: %s", c.want, buf.String())
		}
	}
}

// With timelines on, the request line and the lines logged inside the
// request name the timeline; a health check has none.
func TestTimelineInLog(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	stop, err := telemetry.StartWith(context.Background(), "hearth", "test", telemetry.Sinks{Spans: rec})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	var buf bytes.Buffer
	log := newLogger(&buf, "info", nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /files/{name}", func(_ http.ResponseWriter, r *http.Request) { log.InfoContext(r.Context(), "inside") })
	mux.HandleFunc("GET /healthz", func(http.ResponseWriter, *http.Request) {})
	h := HTTP(log, mux)
	for _, path := range []string{"/files/salary.pdf", "/healthz"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
	}
	got, spans := lines(t, &buf), rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "GET /files/{name}" {
		t.Fatalf("spans: %v", spans)
	}
	id := spans[0].SpanContext().TraceID().String()
	if len(got) != 2 || got[0]["trace_id"] != id || got[1]["trace_id"] != id {
		t.Fatalf("timeline %s, lines %v", id, got)
	}
}

// A handler that panics has a timeline too, failed, and the panic goes on.
func TestTimelineOfAPanic(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	stop, err := telemetry.StartWith(context.Background(), "hearth", "test", telemetry.Sinks{Spans: rec})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /files/{name}", func(http.ResponseWriter, *http.Request) { panic("salary.pdf") })
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		HTTP(newLogger(io.Discard, "info", nil), mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/files/salary.pdf", nil))
	}()
	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "GET /files/{name}" || spans[0].Status().Code != codes.Error {
		t.Fatalf("spans: %v", spans)
	}
}
