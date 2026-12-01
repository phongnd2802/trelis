package router

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/buildinfo"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
)

func TestARequestSpanIsNamedByRouteAndCarriesNoSecrets(t *testing.T) {
	recorder := spantest.Capture(t)
	h := newRouter(keyring{"trelis_alice": alice})

	rec := get(t, h, "/me?token=query-content-marker", "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me = %d, want 200", rec.Code)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if ended.Name() != "GET /me" {
		t.Errorf("span name = %q, want GET /me", ended.Name())
	}
	for key, want := range map[string]string{
		"http.route":          "/me",
		"url.path":            "/me",
		"trelis.principal.id": alice.ID.String(),
		"langfuse.user.id":    alice.ID.String(),
	} {
		value, ok := spantest.Attribute(ended, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
	if _, ok := spantest.Attribute(ended, "url.query"); ok {
		t.Error("the span carries a url.query attribute")
	}
	if _, ok := spantest.Attribute(ended, "url.full"); ok {
		t.Error("the span carries a url.full attribute")
	}
	spantest.AssertNoContent(t, spans, "query-content-marker", "trelis_alice")
}

func TestARequestSpanNamesThePromptSetAndRevision(t *testing.T) {
	recorder := spantest.Capture(t)
	h := newRouter(keyring{"trelis_alice": alice})

	if rec := get(t, h, "/me", "Bearer trelis_alice"); rec.Code != http.StatusOK {
		t.Fatalf("GET /me = %d, want 200", rec.Code)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	for key, want := range map[string]string{
		"trelis.prompt_set.version": prompts.SetVersion(),
		"trelis.revision":           buildinfo.Revision,
	} {
		value, ok := spantest.Attribute(spans[0], key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
}

func TestAnUnknownRouteGetsAFixedSpanName(t *testing.T) {
	recorder := spantest.Capture(t)
	h := newRouter(keyring{"trelis_alice": alice})

	if rec := get(t, h, "/document-content-marker", "Bearer trelis_alice"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /document-content-marker = %d, want 404", rec.Code)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	if spans[0].Name() != "unmatched" {
		t.Errorf("span name = %q, want unmatched", spans[0].Name())
	}
	if value, ok := spantest.Attribute(spans[0], "http.route"); !ok || value.AsString() != "unmatched" {
		t.Errorf("http.route = %q (present %v), want unmatched", value.AsString(), ok)
	}
	spantest.AssertNoContent(t, spans, "document-content-marker")
}

func TestProbesAndSwaggerAreNotTraced(t *testing.T) {
	recorder := spantest.Capture(t)
	h := newRouterWith(keyring{}, true)

	for _, path := range []string{"/healthz", "/readyz", "/swagger/index.html"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
	}
	if spans := recorder.Ended(); len(spans) != 0 {
		t.Fatalf("recorded %d spans for probes and Swagger, want 0", len(spans))
	}
}

const (
	callerTraceID     = "4bf92f3577b34da6a3ce929d0e0e4736"
	callerTraceparent = "00-" + callerTraceID + "-00f067aa0ba902b7-01"
)

func requestWithTraceparent(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer trelis_alice")
	req.Header.Set("traceparent", callerTraceparent)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestACallerTraceparentDoesNotChooseTheRequestTrace(t *testing.T) {
	previousPropagator := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previousPropagator) })
	recorder := spantest.Capture(t)
	h := newRouter(keyring{"trelis_alice": alice})

	if rec := requestWithTraceparent(t, h, "/me"); rec.Code != http.StatusOK {
		t.Fatalf("GET /me = %d, want 200", rec.Code)
	}
	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	if got := spans[0].SpanContext().TraceID().String(); got == callerTraceID {
		t.Errorf("request trace ID = %s, want a new root rather than the caller's traceparent", got)
	}
}

func TestACallerTraceparentDoesNotReachTheLogWhenTracingIsDisabled(t *testing.T) {
	previousProvider, previousPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(noop.NewTracerProvider())
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(previousProvider)
		otel.SetTextMapPropagator(previousPropagator)
	})
	core, logs := observer.New(zap.InfoLevel)
	previousLogger := zap.L()
	zap.ReplaceGlobals(zap.New(core))
	t.Cleanup(func() { zap.ReplaceGlobals(previousLogger) })

	h := newRouter(keyring{"trelis_alice": alice})
	if rec := requestWithTraceparent(t, h, "/me"); rec.Code != http.StatusOK {
		t.Fatalf("GET /me = %d, want 200", rec.Code)
	}

	entries := logs.FilterMessage("http request").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d request records, want 1", len(entries))
	}
	if got, ok := entries[0].ContextMap()["trace_id"]; ok && got == callerTraceID {
		t.Errorf("log trace_id = %v, want the caller's traceparent to be ignored", got)
	}
}

func TestRequestSpanDropsPeerAndUserAgentAttributes(t *testing.T) {
	recorder := spantest.Capture(t)
	h := newRouter(keyring{"trelis_alice": alice})

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.RemoteAddr = "203.0.113.7:4321"
	req.Header.Set("Authorization", "Bearer trelis_alice")
	req.Header.Set("User-Agent", "agent-content-marker")
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	req.Header.Set("Forwarded", "for=198.51.100.9")
	req.Header.Set("X-Real-Ip", "198.51.100.9")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me = %d, want 200", rec.Code)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	for _, key := range []string{
		"client.address",
		"network.peer.address",
		"network.peer.port",
		"user_agent.original",
	} {
		if value, ok := spantest.Attribute(spans[0], key); ok {
			t.Errorf("request span carries %s = %q, want it dropped", key, value.AsString())
		}
	}
	if value, ok := spantest.Attribute(spans[0], "http.response.status_code"); !ok || value.AsInt64() != http.StatusOK {
		t.Errorf("http.response.status_code = %v (present %v), want 200", value.AsInterface(), ok)
	}
	spantest.AssertNoContent(t, spans, "agent-content-marker")
}

func TestTheSanitizedRequestIsOnlyForTheSpan(t *testing.T) {
	recorder := spantest.Capture(t)
	var seen struct {
		remoteAddr   string
		userAgent    string
		forwardedFor string
		forwarded    string
		realIP       string
	}
	h := tracing.HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.remoteAddr = r.RemoteAddr
		seen.userAgent = r.UserAgent()
		seen.forwardedFor = r.Header.Get("X-Forwarded-For")
		seen.forwarded = r.Header.Get("Forwarded")
		seen.realIP = r.Header.Get("X-Real-Ip")
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/documents/one", nil)
	req.RemoteAddr = "203.0.113.7:4321"
	req.Header.Set("User-Agent", "original-user-agent")
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	req.Header.Set("Forwarded", "for=198.51.100.9")
	req.Header.Set("X-Real-Ip", "198.51.100.9")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", rec.Code)
	}

	if seen.remoteAddr != req.RemoteAddr {
		t.Errorf("handler RemoteAddr = %q, want the original %q", seen.remoteAddr, req.RemoteAddr)
	}
	if seen.userAgent != "original-user-agent" {
		t.Errorf("handler User-Agent = %q, want the original", seen.userAgent)
	}
	if seen.forwardedFor != "198.51.100.9" || seen.forwarded != "for=198.51.100.9" ||
		seen.realIP != "198.51.100.9" {
		t.Errorf("handler forwarding headers = %q/%q/%q, want the originals",
			seen.forwardedFor, seen.forwarded, seen.realIP)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	for _, key := range []string{
		"client.address",
		"network.peer.address",
		"network.peer.port",
		"user_agent.original",
	} {
		if value, ok := spantest.Attribute(spans[0], key); ok {
			t.Errorf("span carries %s = %q, want it dropped", key, value.AsString())
		}
	}
}
