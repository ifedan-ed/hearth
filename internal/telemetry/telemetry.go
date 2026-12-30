// Package telemetry sends what Hearth has to say about itself to any
// OpenTelemetry receiver over OTLP/HTTP, set up with OpenTelemetry's own
// variables (docs/manual/admin/monitoring.md, "Sending everything to an
// OpenTelemetry receiver"): timelines of requests and jobs (spans.go), the
// log and its errors (logs.go), and the numbers of /metrics. Another
// monitoring tool is another address, never a change here.
//
// Off (no address set) nothing is started. On, each kind goes into a
// bounded queue that a goroutine of its own sends in batches; when the
// receiver is slow or gone, what does not fit is dropped and nobody waits.
//
// Nothing about a person is in any of it. Spans carry only what the code
// itself names (a route template, a query's name, a job's kind, a status);
// log records are the lines internal/observe has scrubbed; the numbers have
// no label that names anyone.
package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	prombridge "go.opentelemetry.io/contrib/bridges/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"golang.org/x/time/rate"
)

// Signals are the kinds that are sent (config.Config.Telemetry).
type Signals struct{ Traces, Logs, Metrics bool }

// Any says whether anything is sent.
func (s Signals) Any() bool { return s.Traces || s.Logs || s.Metrics }

// flushTime bounds the last send when the process stops.
const flushTime = 2 * time.Second

// Start sends the signals of this process, which appears as service unless
// OTEL_SERVICE_NAME says otherwise. Addresses, headers, sampling and batch
// sizes are read from OpenTelemetry's variables by its own packages. The
// returned function sends what is left and stops.
func Start(ctx context.Context, on Signals, service, release string, log *slog.Logger) (stop func(), err error) {
	// The client is the standard one, which dials through netguard. A
	// failed send is a warning, at most one in five minutes.
	client := &http.Client{Timeout: 10 * time.Second}
	failed := rate.Sometimes{Interval: 5 * time.Minute}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		failed.Do(func() { log.Warn("telemetry not sent", "err", err) })
	}))
	var to Sinks
	if on.Traces {
		x, err := otlptracehttp.New(ctx, otlptracehttp.WithHTTPClient(client))
		if err != nil {
			return nil, err
		}
		to.Spans = sdktrace.NewBatchSpanProcessor(x)
	}
	if on.Logs {
		x, err := otlploghttp.New(ctx, otlploghttp.WithHTTPClient(client))
		if err != nil {
			return nil, err
		}
		to.Logs = sdklog.NewBatchProcessor(x)
	}
	if on.Metrics {
		x, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithHTTPClient(client))
		if err != nil {
			return nil, err
		}
		// What /metrics shows, under the same names.
		to.Metrics = sdkmetric.NewPeriodicReader(x, sdkmetric.WithProducer(prombridge.NewMetricProducer()))
	}
	return StartWith(ctx, service, release, to)
}

// Sinks are where each kind goes; nil leaves a kind off.
type Sinks struct {
	Spans   sdktrace.SpanProcessor
	Logs    sdklog.Processor
	Metrics sdkmetric.Reader
}

// StartWith is Start with the places things go to: tests keep them.
func StartWith(ctx context.Context, service, release string, to Sinks) (stop func(), err error) {
	// Only these name the process: no host name, command line or user.
	res, err := resource.New(ctx,
		resource.WithAttributes(attribute.String("service.name", service), attribute.String("service.version", release)),
		resource.WithFromEnv())
	if err != nil {
		return nil, err
	}
	var ends []func(context.Context) error
	if to.Spans != nil {
		p := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(to.Spans), sdktrace.WithResource(res))
		current.Store(p)
		ends = append(ends, func(ctx context.Context) error {
			current.CompareAndSwap(p, nil)
			return p.Shutdown(ctx)
		})
	}
	if to.Logs != nil {
		p := sdklog.NewLoggerProvider(sdklog.WithProcessor(to.Logs), sdklog.WithResource(res))
		otel.SetLoggerProvider(p) // LogHandler's records go to it from here on
		ends = append(ends, p.Shutdown)
	}
	if to.Metrics != nil {
		ends = append(ends, sdkmetric.NewMeterProvider(sdkmetric.WithReader(to.Metrics), sdkmetric.WithResource(res)).Shutdown)
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), flushTime)
		defer cancel()
		var all sync.WaitGroup
		for _, end := range ends {
			all.Go(func() { _ = end(ctx) })
		}
		all.Wait()
	}, nil
}
