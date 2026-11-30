package logctx

import (
	"bytes"
	"context"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestCtxCarriesTheActiveTraceAndSpanIDs(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	defer span.End()

	Ctx(WithContext(ctx, zap.New(core))).Info("hello")

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("logged %d entries, want 1", len(entries))
	}
	fields := entries[0].ContextMap()
	if got, want := fields["trace_id"], span.SpanContext().TraceID().String(); got != want {
		t.Errorf("trace_id = %v, want %s", got, want)
	}
	if got, want := fields["span_id"], span.SpanContext().SpanID().String(); got != want {
		t.Errorf("span_id = %v, want %s", got, want)
	}
}

func TestCtxWithoutASpanAddsNoTraceFields(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)

	Ctx(WithContext(context.Background(), zap.New(core))).Info("hello")

	fields := logs.All()[0].ContextMap()
	if _, ok := fields["trace_id"]; ok {
		t.Error("a context without a span carries trace_id")
	}
	if _, ok := fields["span_id"]; ok {
		t.Error("a context without a span carries span_id")
	}
}

func TestScopedDoesNotAddTraceFields(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	defer span.End()

	Scoped(WithContext(ctx, zap.New(core))).Info("hello")

	fields := logs.All()[0].ContextMap()
	if _, ok := fields["trace_id"]; ok {
		t.Error("Scoped added trace_id")
	}
}

func TestCtxAddsTheTraceFieldsExactlyOnce(t *testing.T) {
	var buffer bytes.Buffer
	core := zapcore.NewCore(
		zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
		zapcore.AddSync(&buffer),
		zapcore.InfoLevel,
	)
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	ctx, span := provider.Tracer("test").Start(context.Background(), "request")
	defer span.End()

	// The request logger is built from Scoped, as requestID does, so storing
	// it must not already carry what Ctx adds.
	scoped := WithContext(ctx, Scoped(WithContext(ctx, zap.New(core))))
	Ctx(scoped).Info("hello")

	if got := strings.Count(buffer.String(), `"trace_id"`); got != 1 {
		t.Errorf("trace_id appears %d times in %s, want once", got, buffer.String())
	}
}
