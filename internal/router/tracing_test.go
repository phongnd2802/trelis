package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/agent"
	"github.com/phongnd2802/trelis/internal/application/service"
	"github.com/phongnd2802/trelis/internal/buildinfo"
	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/models/chat"
	"github.com/phongnd2802/trelis/internal/models/modeltest"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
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

// spanNamed returns the one span with name, failing when there is none or
// more than one.
func spanNamed(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	span, ok := spantest.Find(spans, name)
	if !ok {
		t.Fatalf("no span named %s among %d spans", name, len(spans))
	}
	return span
}

// assertObservationContent checks a root span's observation pair: the question
// and, when non-empty, the answer, both as the plain text Langfuse shows.
func assertObservationContent(t *testing.T, span sdktrace.ReadOnlySpan, question, answer string) {
	t.Helper()
	if value, ok := spantest.Attribute(span, "langfuse.observation.input"); !ok || value.AsString() != question {
		t.Errorf("observation input = %q (present %v), want %q", value.AsString(), ok, question)
	}
	if answer == "" {
		if value, ok := spantest.Attribute(span, "langfuse.observation.output"); ok {
			t.Errorf("root span carries observation output = %q, want none", value.AsString())
		}
		return
	}
	if value, ok := spantest.Attribute(span, "langfuse.observation.output"); !ok || value.AsString() != answer {
		t.Errorf("observation output = %q (present %v), want %q", value.AsString(), ok, answer)
	}
}

// assertNoContentAttributes fails when any span carries one of the four
// content attributes, whatever span it is.
func assertNoContentAttributes(t *testing.T, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	for _, span := range spans {
		for _, key := range []string{
			"langfuse.observation.input",
			"langfuse.observation.output",
			"langfuse.trace.input",
			"langfuse.trace.output",
		} {
			if value, ok := spantest.Attribute(span, key); ok {
				t.Errorf("span %q carries %s = %q with capture off", span.Name(), key, value.AsString())
			}
		}
	}
}

func TestAJSONPipelineAnswerPutsTheQuestionAndAnswerOnTheRequestSpan(t *testing.T) {
	recorder := spantest.Capture(t)
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "The election was in 2024 [1]."})
	chatClient, err := chat.NewChat("models.chat", config.ChatRole{
		Protocol: api.APIOpenAICompletions,
		Endpoint: config.Endpoint{BaseURL: provider.URL(), Model: "test-chat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	retrieval := &stubRetrieval{result: &types.RetrievalResult{
		Results: []types.RetrievedChunk{{Content: "The election was in 2024."}},
		Trace:   []types.TraceStep{},
	}}
	h := newAnswerRouter(service.NewAnswerService(retrieval, chat.Generator(chatClient), nil, nil))

	rec := postJSON(t, h, "/answer", `{"query":"When was the election?"}`, "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", rec.Code, rec.Body)
	}

	root := spanNamed(t, recorder.Ended(), "POST /answer")
	assertObservationContent(t, root, "When was the election?", "The election was in 2024 [1].")
	for _, key := range []string{"langfuse.trace.input", "langfuse.trace.output"} {
		if value, ok := spantest.Attribute(root, key); ok {
			t.Errorf("the request span carries %s = %q, want only the observation pair", key, value.AsString())
		}
	}
}

func TestAJSONAgentAnswerPutsTheQuestionAndAnswerOnTheRequestSpan(t *testing.T) {
	recorder := spantest.Capture(t)
	caller := &scriptedToolCaller{replies: []*types.ChatResponse{{
		Content: "The election was in 2024.", FinishReason: "stop",
	}}}
	engine := agent.NewEngine(agent.NewRegistry(), caller, 8)
	h := newAnswerRouter(service.NewAnswerService(nil, nil, nil, nil, service.WithAgentEngine(engine)))

	rec := postJSON(t, h, "/answer",
		`{"query":"When was the election?","mode":"agent"}`, "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", rec.Code, rec.Body)
	}

	root := spanNamed(t, recorder.Ended(), "POST /answer")
	assertObservationContent(t, root, "When was the election?", "The election was in 2024.")
}

func TestAStreamedPipelineAnswerShowsItsQuestionOnTheRootAndBothOnItsAnswer(t *testing.T) {
	recorder := spantest.Capture(t)
	svc := service.NewAnswerService(
		&stubRetrieval{result: &types.RetrievalResult{
			Results: []types.RetrievedChunk{{Content: "The election was in 2024."}},
			Trace:   []types.TraceStep{},
		}},
		&stubStreamGenerator{chunks: []types.StreamResponse{
			{ResponseType: types.ResponseTypeAnswer, Content: "Answer."},
			{ResponseType: types.ResponseTypeAnswer, Done: true, FinishReason: "stop"},
		}}, nil, nil)
	h := newAnswerRouter(svc)

	rec := postAnswerWithAccept(t, h, `{"query":"When was the election?"}`,
		"text/event-stream", "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want an opened stream", rec.Code, rec.Body)
	}
	if err := svc.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	spans := recorder.Ended()
	assertObservationContent(t, spanNamed(t, spans, "POST /answer"), "When was the election?", "")
	answer := spanNamed(t, spans, "answer")
	for key, want := range map[string]string{
		"langfuse.observation.input":  "When was the election?",
		"langfuse.observation.output": "Answer.",
		"langfuse.trace.input":        "When was the election?",
		"langfuse.trace.output":       "Answer.",
	} {
		value, ok := spantest.Attribute(answer, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
}

func TestAStreamedAgentAnswerShowsItsQuestionOnTheRootAndBothOnItsAnswer(t *testing.T) {
	recorder := spantest.Capture(t)
	caller := &scriptedToolCaller{replies: []*types.ChatResponse{{
		Content: "Answer.", FinishReason: "stop",
	}}}
	engine := agent.NewEngine(agent.NewRegistry(), caller, 8)
	svc := service.NewAnswerService(nil, nil, nil, nil, service.WithAgentEngine(engine))
	h := newAnswerRouter(svc)

	rec := postAnswerWithAccept(t, h, `{"query":"When was the election?","mode":"agent"}`,
		"text/event-stream", "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want an opened stream", rec.Code, rec.Body)
	}
	if err := svc.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	spans := recorder.Ended()
	assertObservationContent(t, spanNamed(t, spans, "POST /answer"), "When was the election?", "")
	answer := spanNamed(t, spans, "agent answer")
	for key, want := range map[string]string{
		"langfuse.observation.input":  "When was the election?",
		"langfuse.observation.output": "Answer.",
		"langfuse.trace.input":        "When was the election?",
		"langfuse.trace.output":       "Answer.",
	} {
		value, ok := spantest.Attribute(answer, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
}

func TestNoAnswerContentIsWrittenWhenCaptureIsOff(t *testing.T) {
	restore := tracing.ConfigureContent(false, 262144)
	t.Cleanup(restore)
	recorder := spantest.Capture(t)
	provider := modeltest.NewFakeProvider(t)
	provider.Reply(modeltest.Any(), modeltest.Reply{Text: "Answer [1]."})
	chatClient, err := chat.NewChat("models.chat", config.ChatRole{
		Protocol: api.APIOpenAICompletions,
		Endpoint: config.Endpoint{BaseURL: provider.URL(), Model: "test-chat"},
	})
	if err != nil {
		t.Fatal(err)
	}
	retrieval := &stubRetrieval{result: &types.RetrievalResult{
		Results: []types.RetrievedChunk{{Content: "The election was in 2024."}},
		Trace:   []types.TraceStep{},
	}}
	h := newAnswerRouter(service.NewAnswerService(retrieval, chat.Generator(chatClient), nil, nil))

	rec := postJSON(t, h, "/answer", `{"query":"question-content-marker"}`, "Bearer trelis_alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /answer = %d %s, want 200", rec.Code, rec.Body)
	}

	assertNoContentAttributes(t, recorder.Ended())
	spantest.AssertNoContent(t, recorder.Ended(), "question-content-marker", "Answer [1].")
}
