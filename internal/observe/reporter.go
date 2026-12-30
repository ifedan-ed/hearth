package observe

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/getsentry/sentry-go"
	"golang.org/x/time/rate"

	"hearth/internal/httpapi"
	"hearth/internal/telemetry"
)

// Reporter sends errors to GlitchTip. nil reports nothing, so callers never
// check whether reporting is on.
type Reporter struct {
	client *sentry.Client
}

// NewReporter makes a reporter for dsn; "" turns it off (nil).
func NewReporter(dsn, environment string) (*Reporter, error) {
	if dsn == "" {
		return nil, nil
	}
	c, err := newClient(dsn, environment)
	if err != nil {
		return nil, fmt.Errorf("ERROR_REPORTS_SERVER_DSN: %w", err)
	}
	return &Reporter{client: c}, nil
}

func newClient(dsn, environment string) (*sentry.Client, error) {
	return sentry.NewClient(sentry.ClientOptions{
		Dsn: dsn, Environment: environment, Release: Release(),
		// Nothing about a person or a request leaves the server: no user,
		// no headers, cookies, bodies or queries.
		SendDefaultPII:       false,
		BeforeSend:           func(ev *sentry.Event, _ *sentry.EventHint) *sentry.Event { return scrub(ev) },
		DisableClientReports: true,
		HTTPTransport:        http.DefaultTransport,
		Integrations: func(in []sentry.Integration) []sentry.Integration {
			out := in[:0]
			for _, i := range in {
				if i.Name() != "Modules" { // every dependency's version on every report
					out = append(out, i)
				}
			}
			return out
		},
	})
}

// Flush waits briefly for queued reports, at shutdown.
func (r *Reporter) Flush() {
	if r != nil {
		r.client.Flush(3 * time.Second)
	}
}

// secrets are shapes that should never reach a report even if a log line
// carried them: addresses, bearer tokens, queries and private links.
// A meeting token is only 22 characters. Match the route too.
var secrets = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.-]+|[A-Za-z0-9_\-]{32,}|\?[^\s"']*|(?i:/(?:meet|join|p|s|api/v1/(?:talk/meet|meeting-connections|public))/)[^\s"'<>]*`)

func redact(s string) string { return secrets.ReplaceAllString(s, "[redacted]") }

func scrub(ev *sentry.Event) *sentry.Event {
	ev.User = sentry.User{}
	ev.Request = nil
	ev.ServerName = ""
	ev.Message = redact(ev.Message)
	for i := range ev.Exception {
		ev.Exception[i].Value = redact(ev.Exception[i].Value)
	}
	for _, b := range ev.Breadcrumbs {
		b.Message, b.Data = redact(b.Message), nil
	}
	return ev
}

// identity keys name a person and stay out of reports.
var identity = map[string]bool{"user": true, "username": true, "email": true, "ip": true, "login": true}

// reportingHandler reports every ERROR line it logs.
type reportingHandler struct {
	next  slog.Handler
	rep   *Reporter
	attrs []slog.Attr
}

func (h *reportingHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

func (h *reportingHandler) Handle(ctx context.Context, rec slog.Record) error {
	err := h.next.Handle(ctx, rec)
	if rec.Level >= slog.LevelError {
		h.capture(rec)
	}
	return err
}

func (h *reportingHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return &reportingHandler{next: h.next.WithAttrs(a), rep: h.rep, attrs: append(append([]slog.Attr{}, h.attrs...), a...)}
}

func (h *reportingHandler) WithGroup(name string) slog.Handler {
	return &reportingHandler{next: h.next.WithGroup(name), rep: h.rep, attrs: h.attrs}
}

// capture files the line under its message (so reports group by where they
// were logged), with its "err" as the value.
func (h *reportingHandler) capture(rec slog.Record) {
	ev := sentry.NewEvent()
	ev.Level = sentry.LevelError
	value := rec.Message
	extra := map[string]any{}
	add := func(a slog.Attr) bool {
		if identity[a.Key] {
			return true
		}
		// The log's own policy first (scrub.go): a path or a name is a
		// pseudonym in the report as on the line.
		if out, ok := scrubAttr(a); ok {
			a = out
		}
		if a.Key == "err" {
			value = a.Value.String()
		} else {
			extra[a.Key] = redact(a.Value.String())
		}
		return true
	}
	for _, a := range h.attrs {
		add(a)
	}
	rec.Attrs(add)
	if len(extra) > 0 {
		ev.Contexts = map[string]sentry.Context{"log": extra}
	}
	ev.Exception = []sentry.Exception{{Type: rec.Message, Value: value, Stacktrace: sentry.NewStacktrace()}}
	h.rep.client.CaptureEvent(ev, nil, nil)
}

// WebErrors forwards the web app's reports with the web DSN. A shared
// limit (a burst of 20, then one every 5 seconds per instance) keeps a page
// stuck in an error loop, or someone posting junk, from flooding the
// tracker; reports past it are dropped.
type WebErrors struct {
	client *sentry.Client
	limit  *rate.Limiter
}

// NewWebErrors makes the forwarder to dsn and to the OpenTelemetry receiver,
// whichever are set; nil when neither is. Called after telemetry.Start.
func NewWebErrors(dsn, environment string) (*WebErrors, error) {
	if dsn == "" && !telemetry.BrowserErrorsOn() {
		return nil, nil
	}
	var c *sentry.Client
	if dsn != "" {
		var err error
		if c, err = newClient(dsn, environment); err != nil {
			return nil, fmt.Errorf("ERROR_REPORTS_WEB_DSN: %w", err)
		}
	}
	return &WebErrors{client: c, limit: rate.NewLimiter(rate.Every(5*time.Second), 20)}, nil
}

var screenName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)

// Report forwards one report (httpapi.ClientErrorSink).
func (w *WebErrors) Report(ctx context.Context, e httpapi.ClientError) {
	if w == nil || !w.limit.Allow() {
		return
	}
	// Keep only the screen name, including for browsers still sending
	// the entire path. An invitation's secret can be a path segment.
	path, _, _ := strings.Cut(strings.TrimPrefix(e.Path, "/"), "/")
	if !screenName.MatchString(path) {
		path = ""
	}
	message, stack := redact(e.Message), redact(e.Stack)
	telemetry.BrowserError(ctx, "/"+path, redact(e.Release), message, stack)
	if w.client == nil {
		return
	}
	ev := sentry.NewEvent()
	ev.Level = sentry.LevelError
	ev.Platform = "javascript"
	if e.Release != "" {
		ev.Release = e.Release
	}
	ev.Tags = map[string]string{"path": "/" + path}
	ev.Exception = []sentry.Exception{{Type: "Error", Value: message}}
	if stack != "" {
		ev.Contexts = map[string]sentry.Context{"browser": {"stack": stack}}
	}
	w.client.CaptureEvent(ev, nil, nil)
}

// Flush waits briefly for queued reports, at shutdown.
func (w *WebErrors) Flush() {
	if w != nil && w.client != nil {
		w.client.Flush(3 * time.Second)
	}
}
