package telemetry

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// current is the process's tracer, nil while timelines are off. Atomic
// because the database pool, open before Start, already asks for it.
var current atomic.Pointer[sdktrace.TracerProvider]

// Begin starts a timeline: a request or a job. A traceparent a visitor
// sends is never taken over, so nobody outside can add to a timeline or
// decide what is kept.
func Begin(ctx context.Context, name string, kind trace.SpanKind) (context.Context, trace.Span) {
	p := current.Load()
	if p == nil {
		return ctx, noop.Span{}
	}
	return p.Tracer("hearth").Start(ctx, name, trace.WithNewRoot(), trace.WithSpanKind(kind))
}

// On says whether ctx is inside a timeline that is still being drawn.
func On(ctx context.Context) bool {
	return current.Load() != nil && trace.SpanFromContext(ctx).IsRecording()
}

// Step starts one step (a query, a call) of ctx's timeline, or a span that
// does nothing outside one: work nobody's request or job asked for, such as
// the job lanes looking for work, draws nothing.
func Step(ctx context.Context, name string) trace.Span {
	p := current.Load()
	if p == nil || !trace.SpanFromContext(ctx).IsRecording() {
		return noop.Span{}
	}
	_, span := p.Tracer("hearth").Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient))
	return span
}

// Fail marks a span failed. The error's words stay out: they can name a
// file or a person, and the log has them, scrubbed.
func Fail(span trace.Span) { span.SetStatus(codes.Error, "") }

// ID is the timeline's id for a log line, "" outside one or when it is not
// kept (sampling).
func ID(ctx context.Context) string {
	if current.Load() == nil {
		return ""
	}
	if s := trace.SpanContextFromContext(ctx); s.IsSampled() {
		return s.TraceID().String()
	}
	return ""
}

// Opened ends the timeline of a request that became an event stream: it
// shows how long opening took, not the hours the tab stays, and what the
// stream does later is not added to it.
func Opened(ctx context.Context, name string) {
	if !On(ctx) {
		return
	}
	span := trace.SpanFromContext(ctx)
	span.SetName(name)
	span.End()
}

// Transport is next drawing each request as a step named after the service
// and the method, never the address. nil is the standard transport. No
// traceparent is sent: no service Hearth calls takes one up yet.
func Transport(service string, next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return transport{service, next}
}

type transport struct {
	service string
	next    http.RoundTripper
}

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if !On(r.Context()) {
		return t.next.RoundTrip(r)
	}
	span := Step(r.Context(), t.service+" "+r.Method)
	span.SetAttributes(attribute.String("peer.service", t.service), attribute.String("http.request.method", r.Method))
	resp, err := t.next.RoundTrip(r)
	if err != nil {
		Fail(span)
		span.End()
		return resp, err
	}
	span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
	// 404 is an ordinary "not there" (S3, Qdrant), not a failure.
	if resp.StatusCode >= 400 && resp.StatusCode != http.StatusNotFound {
		Fail(span)
	}
	// The answer is read after this returns (a model's words, a file), and
	// that time is the step's too.
	resp.Body = &body{resp.Body, span}
	return resp, nil
}

// body ends its step when the answer has been read.
type body struct {
	io.ReadCloser
	span trace.Span
}

func (b *body) Close() error {
	b.span.End()
	return b.ReadCloser.Close()
}
