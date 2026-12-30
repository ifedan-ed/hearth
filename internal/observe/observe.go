// Package observe is how Hearth can be watched: structured JSON logs on
// stdout (Alloy ships them to Loki), Prometheus metrics on their own
// address, and errors to GlitchTip (a Sentry-compatible tracker). All of it
// can go to an OpenTelemetry receiver as well (internal/telemetry).
//
// Errors are reported from the log, not from each handler: every place that
// fails already logs at ERROR, so a log handler turns those lines into
// reports and nothing else has to know reporting exists. The web app's
// errors come to Hearth (POST /api/v1/client-errors) and are forwarded with
// a DSN the browser never sees.
package observe

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"hearth/internal/reqctx"
	"hearth/internal/tally"
	"hearth/internal/telemetry"
)

// Logger is the JSON logger at level ("debug", "info", "warn", "error"),
// wrapped so ERROR lines are counted for the weekly summary (internal/tally) and
// also reported when rep is not nil. Every line passes Scrub (scrub.go):
// nothing a person wrote or named reaches the log in clear. A line logged
// with a request's context carries the request's id ("rid"), and its
// timeline's ("trace_id") when timelines are on (internal/telemetry).
func Logger(level string, rep *Reporter) *slog.Logger {
	return newLogger(logTo(), level, rep)
}

// logTo is where Logger's lines go: stdout, where a server's log belongs,
// until LogToStderr.
var logTo = func() io.Writer { return os.Stdout }

// LogToStderr sends the lines of every Logger made after it to stderr.
// A command calls it (cmd/hearth), because its stdout is its answer: the
// restore kit, for one, is saved with `hearth backup kit > kit.json`, and a
// log line in that file made the kit unreadable on the day it was needed.
func LogToStderr() { logTo = func() io.Writer { return os.Stderr } }

// newLogger is Logger writing to w (tests and benchmarks write to
// nowhere). The JSON handler writes each line with one Write to w, so
// stdout is the only I/O a line costs.
func newLogger(w io.Writer, level string, rep *Reporter) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level))
	h := tally.Handler(scrubHandler{telemetry.LogHandler(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: l}))})
	if rep != nil {
		h = &reportingHandler{next: h, rep: rep}
	}
	return slog.New(ridHandler{h})
}

// Revision is the commit the binary was built from (go build records it
// in a git checkout; the image build passes it with -ldflags), or "dev".
var Revision = ""

// Release names this build in reports and on /healthz.
func Release() string {
	if Revision != "" {
		return Revision
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && s.Value != "" {
				return s.Value
			}
		}
	}
	return "dev"
}

var (
	requests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "hearth_http_requests_total", Help: "HTTP requests by route, method and status.",
	}, []string{"route", "method", "status"})
	duration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "hearth_http_request_seconds", Help: "Time to answer, by route and method (event streams left out).",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
	}, []string{"route", "method"})
)

// HTTP counts, times and logs every request the mux answers. The route
// label is the mux's pattern ("/api/v1/teams/{id}"), never the raw path,
// so ids do not each make a new series and no file's name is logged. The
// mux writes the matched pattern into the request it was given; when a
// middleware between this and the mux copies the request (WithContext),
// that is another request, so wrap the mux in Pattern too, which hands
// the pattern back through the request's Info. Without it every request
// such a middleware copied was "unmatched" (2026-12-14: all the native
// apps' API requests, which NativeApps copies to carry the app).
//
// Each request gets an id, sent back as X-Request-Id and put on every line
// logged with its context (an error's "request failed" among them), so a
// person's report of a failure finds its lines. Who asked is the account's
// id, set by the authentication (SetUser), never a name.
//
// Cost (docs/performance.md, "Logging and metrics"): the writer below, the
// id (a random number, 13 characters at most) and the request's context are
// its allocations, and the line is one Write to stdout.
func HTTP(log *slog.Logger, mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		sw.info.ID = strconv.FormatUint(rand.Uint64(), 36)
		sw.ridHeader[0] = sw.info.ID
		w.Header()["X-Request-Id"] = sw.ridHeader[:]
		ctx := reqctx.With(r.Context(), &sw.info)
		var span trace.Span = noop.Span{}
		if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
			ctx, span = telemetry.Begin(ctx, "request", trace.SpanKindServer)
		}
		r = r.WithContext(ctx)
		// A handler that panics: its timeline ends here, failed, and the
		// panic goes on. Otherwise it has ended below.
		defer func() {
			if span.IsRecording() {
				span.SetName(cmp.Or(r.Pattern, sw.info.Pattern, "request"))
				telemetry.Fail(span)
				span.End()
			}
		}()
		mux.ServeHTTP(sw, r)
		route := r.Pattern
		if route == "" {
			route = sw.info.Pattern
		}
		if _, p, ok := strings.Cut(route, " "); ok {
			route = p
		}
		if route == "" {
			route = "unmatched"
		}
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		method := r.Method
		switch method {
		case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions:
		default:
			method = "other"
		}
		if span.IsRecording() {
			span.SetName(method + " " + route)
			span.SetAttributes(attribute.String("http.request.method", method), attribute.String("http.route", route),
				attribute.Int("http.response.status_code", status))
			if status >= 500 {
				telemetry.Fail(span)
			}
			span.End()
		}
		took := time.Since(start)
		requests.WithLabelValues(route, method, statusText(status)).Inc()
		stream := strings.HasPrefix(sw.Header().Get("Content-Type"), "text/event-stream")
		health := route == "/healthz" || route == "/readyz"
		if !stream {
			duration.WithLabelValues(route, method).Observe(took.Seconds())
			if !health {
				tally.Request(route, method, took)
			}
		}
		// One line per request. Health checks (every 30 s from Docker) are
		// left out. The query and the path are never logged: either can
		// name a file, a folder or a search.
		if health {
			return
		}
		h := log.Handler()
		if !h.Enabled(r.Context(), slog.LevelInfo) {
			return
		}
		// Whole milliseconds, as an integer: slog writes a float through
		// encoding/json (an allocation and a reflection a line); the
		// histogram above has the precision.
		rec := slog.NewRecord(time.Now(), slog.LevelInfo, "request", 0)
		rec.AddAttrs(slog.String("method", method), slog.String("route", route), slog.Int("status", status),
			slog.Int64("ms", took.Milliseconds()), slog.Int64("bytes", sw.bytes))
		rec.AddAttrs(slog.String("rid", sw.info.ID))
		if u := sw.info.User(); u != 0 {
			rec.AddAttrs(slog.Int64("user", u))
		}
		// Of the request's context only the timeline: the line has the id.
		_ = h.Handle(trace.ContextWithSpanContext(context.Background(), span.SpanContext()), rec)
	})
}

// Pattern wraps the mux, under every middleware HTTP wraps, so the
// pattern it matched reaches HTTP's route label even when a middleware
// passed the mux a copy of the request (see HTTP).
func Pattern(mux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		if i := reqctx.From(r.Context()); i != nil {
			i.Pattern = r.Pattern
		}
	})
}

// statusText is a status code's label without an allocation for the
// common ones.
func statusText(code int) string {
	switch code {
	case 200:
		return "200"
	case 204:
		return "204"
	case 206:
		return "206"
	case 207:
		return "207"
	case 304:
		return "304"
	case 404:
		return "404"
	}
	return strconv.Itoa(code)
}

// statusWriter notes the status and the bytes sent, and carries the
// request's reqctx.Info (one allocation for both; the context holds a
// pointer to info). Unwrap keeps
// http.ResponseController (flushing the event stream) working through it;
// ReadFrom keeps the server's sendfile path for files copied into it.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
	info   reqctx.Info
	// ridHeader backs X-Request-Id's value, so the header takes no
	// allocation of its own.
	ridHeader [1]string
}

// WriteHeader notes the first final status: an informational answer
// ahead of it (103 Early Hints, internal/web's Hint) is not the request's.
func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 && code >= 200 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// ReadFrom hands a copy to the underlying writer (the server's own uses
// sendfile for a file), counting what went.
func (w *statusWriter) ReadFrom(src io.Reader) (int64, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := io.Copy(w.ResponseWriter, src)
	w.bytes += n
	return n, err
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// ridHandler puts the request id on every line logged with a request's
// context, and the timeline's id on a request's or a job's.
type ridHandler struct{ next slog.Handler }

func (h ridHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h ridHandler) Handle(ctx context.Context, rec slog.Record) error {
	if ctx != nil {
		if id := reqctx.ID(ctx); id != "" {
			rec.AddAttrs(slog.String("rid", id))
		}
		if id := telemetry.ID(ctx); id != "" {
			rec.AddAttrs(slog.String("trace_id", id))
		}
	}
	return h.next.Handle(ctx, rec)
}

func (h ridHandler) WithAttrs(a []slog.Attr) slog.Handler { return ridHandler{h.next.WithAttrs(a)} }

func (h ridHandler) WithGroup(name string) slog.Handler { return ridHandler{h.next.WithGroup(name)} }

// MetricsServer serves /metrics on addr until ctx ends.
func MetricsServer(ctx context.Context, addr string, log *slog.Logger) {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("metrics server stopped", "err", err)
	}
}

// RequestTotals is this process's requests answered and, of them, the
// answers with a 5xx status, since it started (health checks left out): the sums of
// hearth_http_requests_total, read from the counters themselves so the
// request path carries nothing more for them. Administration, System
// (internal/sysinfo) takes it every 10 s and turns two readings into a
// rate; it walks every route's series once, a few hundred at most
// (route templates are a bounded set).
func RequestTotals() (all, errors uint64) {
	ch := make(chan prometheus.Metric, 64)
	go func() {
		requests.Collect(ch)
		close(ch)
	}()
	var m dto.Metric
	for c := range ch {
		m.Reset()
		if c.Write(&m) != nil || m.Counter == nil {
			continue
		}
		n := uint64(m.Counter.GetValue())
		server, health := false, false
		for _, l := range m.Label {
			switch l.GetName() {
			case "status":
				server = strings.HasPrefix(l.GetValue(), "5")
			case "route":
				health = l.GetValue() == "/healthz" || l.GetValue() == "/readyz"
			}
		}
		if health {
			continue // Docker's checks every 30 s are nobody's requests
		}
		all += n
		if server {
			errors += n
		}
	}
	return all, errors
}
