package tracing

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/protobuf/proto"

	"github.com/phongnd2802/trelis/internal/buildinfo"
	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
)

func floatPtr(v float64) *float64 { return &v }

func TestDisabledTracingRecordsNothing(t *testing.T) {
	recorder := spantest.Capture(t)
	shutdown, err := Setup(context.Background(), config.Tracing{ServiceName: "trelis"}, "development")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	_, span := Tracer().Start(context.Background(), "should not be recorded")
	span.End()
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if spans := recorder.Ended(); len(spans) != 0 {
		t.Fatalf("recorded %d spans while tracing is disabled, want 0", len(spans))
	}
}

func TestSetupSendsLangfuseHeadersToTheTracesPath(t *testing.T) {
	type received struct {
		path          string
		authorization string
		ingestion     string
		contentType   string
		body          []byte
	}
	var (
		mu   sync.Mutex
		got  received
		seen bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = received{
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			ingestion:     r.Header.Get("x-langfuse-ingestion-version"),
			contentType:   r.Header.Get("Content-Type"),
			body:          body,
		}
		seen = true
		mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		_, _ = w.Write([]byte{})
	}))
	defer server.Close()

	previousProvider := otel.GetTracerProvider()
	previousPropagator := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(previousProvider)
		otel.SetTextMapPropagator(previousPropagator)
	})

	shutdown, err := Setup(context.Background(), config.Tracing{
		Enabled:     true,
		Endpoint:    server.URL,
		ServiceName: "trelis-test",
		SampleRatio: 1,
		PublicKey:   "pk-lf-public",
		SecretKey:   "sk-lf-secret",
	}, "test")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	_, span := Tracer().Start(context.Background(), "exported")
	span.End()
	flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := shutdown(flushCtx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !seen {
		t.Fatal("the exporter sent no request")
	}
	if got.path != "/v1/traces" {
		t.Errorf("path = %q, want /v1/traces", got.path)
	}
	if got.authorization != "Basic cGstbGYtcHVibGljOnNrLWxmLXNlY3JldA==" {
		t.Errorf("Authorization = %q, want Basic public:secret", got.authorization)
	}
	if got.ingestion != "4" {
		t.Errorf("x-langfuse-ingestion-version = %q, want 4", got.ingestion)
	}
	if !strings.Contains(got.contentType, "protobuf") {
		t.Errorf("Content-Type = %q, want an OTLP protobuf body", got.contentType)
	}
	var request coltracepb.ExportTraceServiceRequest
	if err := proto.Unmarshal(got.body, &request); err != nil {
		t.Fatalf("decode OTLP request: %v", err)
	}
	if len(request.ResourceSpans) == 0 {
		t.Fatal("OTLP request carries no resource spans")
	}
	foundService := false
	foundVersion := false
	for _, attr := range request.ResourceSpans[0].Resource.Attributes {
		switch {
		case attr.Key == "service.name" && attr.Value.GetStringValue() == "trelis-test":
			foundService = true
		case attr.Key == "service.version" && attr.Value.GetStringValue() == buildinfo.Revision:
			foundVersion = true
		}
	}
	if !foundService {
		t.Error("OTLP resource carries no service.name=trelis-test")
	}
	if !foundVersion {
		t.Errorf("OTLP resource carries no service.version=%s", buildinfo.Revision)
	}
}

func TestModelCallSpanHasUsageAndCost(t *testing.T) {
	recorder := spantest.Capture(t)
	ctx, span := StartModelCall(context.Background(), ModelCall{
		Role:        "chat",
		Model:       "gpt-4o-mini",
		Protocol:    "openai-completions",
		Operation:   "chat",
		Observation: ObservationGeneration,
		Price: config.Price{
			InputPerMillion:  floatPtr(0.15),
			OutputPerMillion: floatPtr(0.6),
		},
	})
	_ = ctx
	span.End(Usage{InputTokens: 1000, OutputTokens: 500, HasInput: true, HasOutput: true}, 1, 0, nil)

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if ended.Name() != "chat gpt-4o-mini" {
		t.Errorf("span name = %q, want chat gpt-4o-mini", ended.Name())
	}
	for key, want := range map[string]any{
		"trelis.model.role":          "chat",
		"gen_ai.request.model":       "gpt-4o-mini",
		"trelis.model.protocol":      "openai-completions",
		"gen_ai.operation.name":      "chat",
		"langfuse.observation.type":  "generation",
		"trelis.model.attempts":      int64(1),
		"gen_ai.usage.input_tokens":  int64(1000),
		"gen_ai.usage.output_tokens": int64(500),
		"gen_ai.usage.cost":          0.00045,
	} {
		value, ok := spantest.Attribute(ended, key)
		if !ok {
			t.Errorf("span has no %s", key)
			continue
		}
		if got := value.AsInterface(); got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}

	usage := attributeJSON(t, ended, "langfuse.observation.usage_details")
	if usage["input"] != float64(1000) || usage["output"] != float64(500) || usage["total"] != float64(1500) {
		t.Errorf("usage_details = %v, want input 1000, output 500, total 1500", usage)
	}
	cost := attributeJSON(t, ended, "langfuse.observation.cost_details")
	if cost["input"] != 0.00015 || cost["output"] != 0.0003 || cost["total"] != 0.00045 {
		t.Errorf("cost_details = %v, want input 0.00015, output 0.0003, total 0.00045", cost)
	}
}

func attributeJSON(t *testing.T, span interface{ Attributes() []attribute.KeyValue }, key string) map[string]float64 {
	t.Helper()
	for _, attr := range span.Attributes() {
		if string(attr.Key) != key {
			continue
		}
		var out map[string]float64
		if err := json.Unmarshal([]byte(attr.Value.AsString()), &out); err != nil {
			t.Fatalf("%s is not JSON: %v", key, err)
		}
		return out
	}
	t.Fatalf("span has no %s", key)
	return nil
}

func TestModelCallFailureUsesAFixedCause(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		cause string
	}{
		{"provider", &api.HTTPError{StatusCode: http.StatusBadGateway, Body: "content-marker"}, "provider_error"},
		{"canceled", context.Canceled, "canceled"},
		{"timeout", context.DeadlineExceeded, "timeout"},
		{"other", errors.New("content-marker"), "error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := spantest.Capture(t)
			_, span := StartModelCall(context.Background(), ModelCall{
				Role: "chat", Model: "m", Protocol: "openai-completions",
				Operation: "chat", Observation: ObservationGeneration,
			})
			span.End(Usage{}, 1, api.HTTPStatusCode(tc.err), tc.err)
			ended := recorder.Ended()[0]
			if ended.Status().Description != tc.cause {
				t.Errorf("status description = %q, want %q", ended.Status().Description, tc.cause)
			}
			spantest.AssertNoContent(t, recorder.Ended(), "content-marker")
		})
	}
}

func TestModelCallRetryIsAnEvent(t *testing.T) {
	recorder := spantest.Capture(t)
	_, span := StartModelCall(context.Background(), ModelCall{
		Role: "embedding", Model: "e", Protocol: "embeddings",
		Operation: "embeddings", Observation: ObservationEmbedding,
	})
	span.Retry(2)
	span.Retry(3)
	span.End(Usage{}, 3, 0, nil)
	ended := recorder.Ended()[0]
	if len(ended.Events()) != 2 {
		t.Fatalf("events = %d, want 2 retries", len(ended.Events()))
	}
	for i, event := range ended.Events() {
		if event.Name != "retry" {
			t.Errorf("event %d = %q, want retry", i, event.Name)
		}
		want := int64(i + 2)
		if len(event.Attributes) != 1 || event.Attributes[0].Value.AsInt64() != want {
			t.Errorf("retry %d attributes = %v, want attempt %d", i, event.Attributes, want)
		}
	}
}

func TestOTelErrorLimiterLogsOneWarningPerWindow(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	previous := zap.L()
	zap.ReplaceGlobals(zap.New(core))
	t.Cleanup(func() { zap.ReplaceGlobals(previous) })

	now := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	limiter := &otelErrorLimiter{interval: time.Minute, now: func() time.Time { return now }}
	limiter.report()
	limiter.report()
	limiter.report()
	if entries := logs.FilterMessage("tracing error").All(); len(entries) != 1 {
		t.Fatalf("logged %d warnings in one window, want 1", len(entries))
	}
	now = now.Add(61 * time.Second)
	limiter.report()
	entries := logs.FilterMessage("tracing error").All()
	if len(entries) != 2 {
		t.Fatalf("logged %d warnings after the window, want 2", len(entries))
	}
	if got := entries[1].ContextMap()["suppressed"]; got != int64(2) {
		t.Errorf("suppressed = %v, want 2", got)
	}
	for _, entry := range entries {
		if got := entry.ContextMap()["cause"]; got != "otel_error" {
			t.Errorf("cause = %v, want otel_error", got)
		}
		if _, ok := entry.ContextMap()["error"]; ok {
			t.Error("a tracing warning carries the OTel error, want a fixed cause only")
		}
	}
}
