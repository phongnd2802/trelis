// Package logctx carries the request-scoped zap logger in a context. It is a
// leaf so packages the logger itself depends on (config imports models/api)
// can read the logger without importing internal/logger, which would cycle.
package logctx

import (
	"context"

	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
)

type key struct{}

// WithContext returns ctx carrying l, so code that has the ctx logs through
// Ctx and keeps the request's fields.
func WithContext(ctx context.Context, l *zap.Logger) context.Context {
	return context.WithValue(ctx, key{}, l)
}

// Scoped returns the logger stored in ctx, or the global logger when ctx
// carries none. It does not add the active span's trace fields; Ctx does, once
// per use. A caller that stores a logger with WithContext uses Scoped, so the
// stored logger does not already carry the fields Ctx would add again.
func Scoped(ctx context.Context) *zap.Logger {
	if scoped, ok := ctx.Value(key{}).(*zap.Logger); ok && scoped != nil {
		return scoped
	}
	return zap.L()
}

// Ctx returns the request-scoped logger, or the global logger when ctx
// carries none. A context with an active span also carries that span's
// trace_id and span_id, so a log line and a Langfuse trace join on the same
// two values.
func Ctx(ctx context.Context) *zap.Logger {
	l := Scoped(ctx)
	if spanContext := trace.SpanContextFromContext(ctx); spanContext.IsValid() {
		l = l.With(
			zap.String("trace_id", spanContext.TraceID().String()),
			zap.String("span_id", spanContext.SpanID().String()),
		)
	}
	return l
}
