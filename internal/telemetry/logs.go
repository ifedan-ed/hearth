package telemetry

import (
	"context"
	"log/slog"
	"runtime"
	"strconv"
	"strings"

	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
)

// LogHandler is next that also sends each line to the OpenTelemetry
// receiver, with the timeline it belongs to. It comes after the scrubbing
// (internal/observe), so a record says what the line says. Until Start, and
// with logs off, only next has the line. An ERROR also carries where it
// happened, under the names OpenTelemetry gives an exception: that is an
// error report to whatever reads it.
func LogHandler(next slog.Handler) slog.Handler {
	return logHandler{next, otelslog.NewHandler("hearth")}
}

type logHandler struct{ next, out slog.Handler }

func (h logHandler) Enabled(ctx context.Context, l slog.Level) bool { return h.next.Enabled(ctx, l) }

func (h logHandler) Handle(ctx context.Context, rec slog.Record) error {
	err := h.next.Handle(ctx, rec)
	if !h.out.Enabled(ctx, rec.Level) {
		return err
	}
	if rec.Level >= slog.LevelError {
		said := rec.Message
		rec.Attrs(func(a slog.Attr) bool {
			if a.Key == "err" {
				said = a.Value.String()
				return false
			}
			return true
		})
		rec = rec.Clone()
		rec.AddAttrs(slog.String("exception.type", rec.Message), slog.String("exception.message", said),
			slog.String("exception.stacktrace", stack()))
	}
	_ = h.out.Handle(ctx, rec)
	return err
}

func (h logHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return logHandler{h.next.WithAttrs(a), h.out.WithAttrs(a)}
}

func (h logHandler) WithGroup(name string) slog.Handler {
	return logHandler{h.next.WithGroup(name), h.out.WithGroup(name)}
}

// browser is the logger of errors in people's browsers, a scope of its own
// so that they are told from the server's.
var browser = otel.Logger("hearth-web")

// BrowserErrorsOn says whether BrowserError sends anything.
func BrowserErrorsOn() bool {
	return browser.Enabled(context.Background(), otellog.EnabledParameters{Severity: otellog.SeverityError})
}

// BrowserError sends an error of the web app. The caller has taken out what
// could name a person (observe.WebErrors).
func BrowserError(ctx context.Context, screen, release, message, stack string) {
	var rec otellog.Record
	rec.SetSeverity(otellog.SeverityError)
	rec.SetSeverityText("ERROR")
	rec.SetBody(attribute.StringValue("error in the web app"))
	rec.AddAttributes(attribute.String("screen", screen), attribute.String("release", release),
		attribute.String("exception.type", "Error"), attribute.String("exception.message", message),
		attribute.String("exception.stacktrace", stack))
	browser.Emit(ctx, rec)
}

// stack is where this goroutine is: function, file and line. Not
// debug.Stack, which also prints what each call was given, a person's id
// among it.
func stack() string {
	pc := make([]uintptr, 64)
	frames := runtime.CallersFrames(pc[:runtime.Callers(2, pc)])
	var b strings.Builder
	for {
		f, more := frames.Next()
		b.WriteString(f.Function + "\n\t" + f.File + ":" + strconv.Itoa(f.Line) + "\n")
		if !more {
			return b.String()
		}
	}
}
