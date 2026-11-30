// Package tracing instruments Trelis with OpenTelemetry. Spans carry metadata
// only — IDs, roles, model names, protocols, registered tool names, counts,
// sizes, durations, statuses and classified causes — never prompts, messages,
// completions, tool arguments or results, Document or Chunk text, queries,
// file names, API keys or vendor error bodies (ADR-0014). It exports over
// OTLP/HTTP, which Langfuse accepts as one backend; when tracing is disabled
// it installs a no-op provider and opens no connection.
package tracing

import (
	"context"
	"encoding/base64"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/logger"
)

// tracerName names the instrumentation scope every Trelis span uses.
const tracerName = "github.com/phongnd2802/trelis"

// otelErrorInterval bounds how often one OTel error is logged. A Langfuse
// outage must not fill the log with one record per failed batch.
const otelErrorInterval = time.Minute

// Tracer returns the tracer every Trelis span is created from.
func Tracer() trace.Tracer { return otel.Tracer(tracerName) }

// Setup installs the global tracer provider and propagator. With tracing
// disabled it installs a no-op provider and returns a shutdown that does
// nothing: no exporter is built and no connection is opened. With it enabled
// the exporter posts protobuf to <endpoint>/v1/traces with Langfuse's Basic
// auth and ingestion-version headers; the returned shutdown flushes the batch
// processor and must run before the process exits. environment is the
// deployment environment recorded on every span.
func Setup(ctx context.Context, cfg config.Tracing, environment string) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.TraceContext{})
	if !cfg.Enabled {
		otel.SetTracerProvider(noop.NewTracerProvider())
		return func(context.Context) error { return nil }, nil
	}

	endpoint := strings.TrimRight(cfg.Endpoint, "/")
	if !strings.HasSuffix(endpoint, "/v1/traces") {
		endpoint += "/v1/traces"
	}
	exporter, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(endpoint),
		otlptracehttp.WithHeaders(map[string]string{
			"Authorization": "Basic " + base64.StdEncoding.EncodeToString(
				[]byte(cfg.PublicKey+":"+cfg.SecretKey)),
			// Without this Langfuse may take up to ten minutes to show a
			// trace it has already ingested.
			"x-langfuse-ingestion-version": "4",
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("tracing: build OTLP exporter: %w", err)
	}

	attributes := []attribute.KeyValue{
		semconv.ServiceName(cfg.ServiceName),
		// Langfuse reads the older deployment.environment key; the semantic
		// convention moved it to .name, so both are recorded.
		semconv.DeploymentEnvironmentName(environment),
		attribute.String("deployment.environment", environment),
	}
	if version := buildVersion(); version != "" {
		attributes = append(attributes, semconv.ServiceVersion(version))
	}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(resource.NewSchemaless(attributes...)),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.TraceIDRatioBased(cfg.SampleRatio))),
	)
	otel.SetTracerProvider(provider)
	limiter := &otelErrorLimiter{interval: otelErrorInterval}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) { limiter.report() }))
	return provider.Shutdown, nil
}

// buildVersion is the main module's version when the binary carries one. A
// development build reports "(devel)", which says nothing and is left off.
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return ""
	}
	return info.Main.Version
}

// otelErrorLimiter logs the first OTel error of a window and counts the rest,
// so an unreachable backend costs one WARN a minute. It never logs the
// underlying error: an exporter error can carry a response body. The OTel
// error handler also sees SDK errors other than export failures, so the record
// is named for the whole handler, not only exports.
type otelErrorLimiter struct {
	mu         sync.Mutex
	interval   time.Duration
	now        func() time.Time
	last       time.Time
	suppressed int
}

func (l *otelErrorLimiter) report() {
	now := l.now
	if now == nil {
		now = time.Now
	}
	nowAt := now()
	l.mu.Lock()
	if !l.last.IsZero() && nowAt.Sub(l.last) < l.interval {
		l.suppressed++
		l.mu.Unlock()
		return
	}
	suppressed := l.suppressed
	l.suppressed = 0
	l.last = nowAt
	l.mu.Unlock()

	fields := []zap.Field{zap.String("cause", "otel_error")}
	if suppressed > 0 {
		fields = append(fields, zap.Int("suppressed", suppressed))
	}
	logger.Ctx(context.Background()).Warn("tracing error", fields...)
}
