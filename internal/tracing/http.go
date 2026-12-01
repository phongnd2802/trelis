package tracing

import (
	"context"
	"net/http"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/phongnd2802/trelis/internal/buildinfo"
	"github.com/phongnd2802/trelis/internal/prompts"
)

// originalRequestKey carries the request the client sent through otelhttp's
// sanitized copy, so the inner handler can hand the router the original while
// keeping otelhttp's span context.
type originalRequestKey struct{}

// requestSpanKey carries the HTTP middleware's server span. The service
// layer reads it to reach the request's root observation even while a child
// answer span is active.
type requestSpanKey struct{}

// RequestSpan returns the HTTP request's server span that HTTPMiddleware
// stored in ctx. When ctx carries none — a unit test without the middleware,
// or tracing disabled — it returns a non-recording span, so callers write
// nothing. It never falls back to SpanFromContext: the answer's own span is
// usually the active one there.
func RequestSpan(ctx context.Context) trace.Span {
	if span, ok := ctx.Value(requestSpanKey{}).(trace.Span); ok && span != nil {
		return span
	}
	return noop.Span{}
}

// HTTPMiddleware wraps the router so every request is a server span. It is
// installed as the router's first middleware, so it must be a chi-compatible
// func and the router keeps its concrete type for route tests. Probes and the
// Swagger UI are filtered out: they say nothing about the service's work and
// would drown the traces. otelhttp records the raw path at span start, before
// chi has matched a route; Route below overwrites it with the route pattern,
// so a Document ID in a path never reaches an exporter.
//
// The handler gets an empty propagator: a caller's traceparent must not choose
// the trace ID in our logs and Temporal headers, or force sampling on or off.
// The global TraceContext propagator stays installed for the Temporal
// interceptor, which needs it to cross the workflow boundary.
//
// The span also names the build that answered: its Prompt Set Version and the
// linked git revision, so a trace says which prompts and code produced it.
// They are set where the span exists, only while it records.
func HTTPMiddleware(next http.Handler) http.Handler {
	handler := otelhttp.NewHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if span := trace.SpanFromContext(r.Context()); span.IsRecording() {
			span.SetAttributes(
				attribute.String("trelis.prompt_set.version", prompts.SetVersion()),
				attribute.String("trelis.revision", buildinfo.Revision),
			)
		}
		original, ok := r.Context().Value(originalRequestKey{}).(*http.Request)
		// Hand the server span to the service layer: an answer's own span is
		// active while it runs, so SpanFromContext would not find the request's.
		requestCtx := context.WithValue(r.Context(), requestSpanKey{}, trace.SpanFromContext(r.Context()))
		if !ok {
			next.ServeHTTP(w, r.WithContext(requestCtx))
			return
		}
		next.ServeHTTP(w, original.WithContext(requestCtx))
	}), "",
		otelhttp.WithPropagators(propagation.NewCompositeTextMapPropagator()),
		otelhttp.WithFilter(traceRequest),
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string { return r.Method }),
	)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// otelhttp turns these into request attributes before routing; none is
		// on Trelis's allow-list. It reads X-Forwarded-For as the client
		// address and falls back to the peer address, so both the header and
		// RemoteAddr have to leave the sanitized copy. The original request
		// still reaches the router with every field intact.
		sanitized := *r
		sanitized.Header = r.Header.Clone()
		sanitized.Header.Del("User-Agent")
		sanitized.Header.Del("X-Forwarded-For")
		sanitized.Header.Del("Forwarded")
		sanitized.Header.Del("X-Real-Ip")
		sanitized.RemoteAddr = ""
		ctx := context.WithValue(r.Context(), originalRequestKey{}, r)
		handler.ServeHTTP(w, sanitized.WithContext(ctx))
	})
}

// traceRequest reports whether a request should be traced. Probes and Swagger
// are not; everything else is, including unknown paths, which Route names
// "unmatched".
func traceRequest(r *http.Request) bool {
	path := r.URL.Path
	if path == "/healthz" || path == "/readyz" {
		return false
	}
	return path != "/swagger" && !strings.HasPrefix(path, "/swagger/")
}

// Route names the request's span by the route chi matched, not by the path a
// caller typed, and records the route as an attribute. It must run after chi
// has matched the route. A request no route matched gets the fixed name
// "unmatched", so an unknown path is never recorded.
func Route(ctx context.Context, method, pattern string) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	if pattern == "" || pattern == "/*" || pattern == "unmatched" {
		span.SetName("unmatched")
		span.SetAttributes(
			attribute.String("http.route", "unmatched"),
			attribute.String("url.path", "unmatched"),
		)
		return
	}
	span.SetName(method + " " + pattern)
	span.SetAttributes(
		attribute.String("http.route", pattern),
		// otelhttp set this before routing. The pattern is the only path
		// Trelis may export; the raw path can carry a Document ID.
		attribute.String("url.path", pattern),
	)
}

// TagPrincipal records who a request was authenticated as, once
// authentication has run. Langfuse reads langfuse.user.id to group a user's
// traces; trelis.principal.id keeps the same value under Trelis's own name.
func TagPrincipal(ctx context.Context, id string) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() || id == "" {
		return
	}
	span.SetAttributes(
		attribute.String("trelis.principal.id", id),
		attribute.String("langfuse.user.id", id),
	)
}
