package embedding

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/models/modeltest"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
)

func spanRole(provider *modeltest.FakeProvider) config.EmbeddingRole {
	return config.EmbeddingRole{
		Endpoint: config.Endpoint{
			BaseURL: provider.URL(),
			Model:   "test-embedding",
			Price:   config.Price{InputPerMillion: floatPtr(0.02)},
		},
		BatchSize: 2,
	}
}

func floatPtr(v float64) *float64 { return &v }

func TestAnEmbedBatchIsOneSpanWithItsUsageAndCost(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	recorder := spantest.Capture(t)
	embedder, err := New(spanRole(provider))
	if err != nil {
		t.Fatal(err)
	}

	texts := []string{"input-content-marker one", "input-content-marker two"}
	vectors, err := embedder.Embed(context.Background(), texts)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vectors) != len(texts) {
		t.Fatalf("Embed returned %d vectors, want %d", len(vectors), len(texts))
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if ended.Name() != "embedding test-embedding" {
		t.Errorf("span name = %q, want embedding test-embedding", ended.Name())
	}
	for key, want := range map[string]any{
		"trelis.model.role":         "embedding",
		"gen_ai.request.model":      "test-embedding",
		"gen_ai.operation.name":     "embeddings",
		"langfuse.observation.type": "embedding",
		"trelis.model.attempts":     int64(1),
		"gen_ai.usage.input_tokens": int64(4),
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
	if _, ok := spantest.Attribute(ended, "gen_ai.usage.output_tokens"); ok {
		t.Error("an embeddings span carries output_tokens")
	}
	if _, ok := spantest.Attribute(ended, "gen_ai.usage.cost"); !ok {
		t.Error("a priced embedding span carries no cost")
	}
	for _, key := range []string{
		"langfuse.observation.input",
		"langfuse.observation.output",
		"langfuse.trace.input",
		"langfuse.trace.output",
	} {
		if value, ok := spantest.Attribute(ended, key); ok {
			t.Errorf("an embedding span carries %s = %q, want no content", key, value.AsString())
		}
	}
	spantest.AssertNoContent(t, spans, "input-content-marker")
}

func TestAnEmbeddingSpanCarriesTheResponseModel(t *testing.T) {
	cases := []struct {
		name  string
		model string
		want  bool
	}{
		{name: "snapshot", model: "test-embedding-2026-01-01", want: true},
		{name: "omitted", model: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := modeltest.NewFakeProvider(t)
			provider.EmbeddingsModel(tc.model)
			recorder := spantest.Capture(t)
			embedder, err := New(spanRole(provider))
			if err != nil {
				t.Fatal(err)
			}

			if _, err := embedder.Embed(context.Background(), []string{"text"}); err != nil {
				t.Fatalf("Embed: %v", err)
			}

			spans := recorder.Ended()
			if len(spans) != 1 {
				t.Fatalf("recorded %d spans, want 1", len(spans))
			}
			value, ok := spantest.Attribute(spans[0], "gen_ai.response.model")
			if tc.want && (!ok || value.AsString() != tc.model) {
				t.Errorf("gen_ai.response.model = %q (present %v), want %s", value.AsString(), ok, tc.model)
			}
			if !tc.want && ok {
				t.Errorf("span carries gen_ai.response.model = %q", value.AsString())
			}
		})
	}
}

func TestRetriesOnAnEmbedCallAreEvents(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.FailNext(modeltest.Embeddings, 500, 2)
	recorder := spantest.Capture(t)
	embedder, err := New(spanRole(provider), WithRetry(3, time.Millisecond, time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := embedder.Embed(context.Background(), []string{"input-content-marker"}); err != nil {
		t.Fatalf("Embed: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if value, ok := spantest.Attribute(ended, "trelis.model.attempts"); !ok || value.AsInt64() != 3 {
		t.Errorf("attempts = %v (present %v), want 3", value.AsInterface(), ok)
	}
	events := ended.Events()
	if len(events) != 2 {
		t.Fatalf("retry events = %d, want 2", len(events))
	}
	for i, event := range events {
		if event.Name != "retry" || len(event.Attributes) != 1 ||
			event.Attributes[0].Value.AsInt64() != int64(i+2) {
			t.Errorf("event %d = %+v, want retry with attempt %d", i, event, i+2)
		}
	}
}

func TestZeroEmbeddingUsageIsNotReported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"test-embedding","data":[{"embedding":[0.1,0.2]}],`+
			`"usage":{"prompt_tokens":0,"total_tokens":0}}`)
	}))
	t.Cleanup(server.Close)
	recorder := spantest.Capture(t)
	core, logs := observer.New(zap.InfoLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	embedder, err := New(config.EmbeddingRole{
		Endpoint: config.Endpoint{
			BaseURL: server.URL + "/v1",
			Model:   "test-embedding",
			Price:   config.Price{InputPerMillion: floatPtr(0.02)},
		},
		BatchSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := embedder.Embed(ctx, []string{"input-content-marker"}); err != nil {
		t.Fatalf("Embed: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	for _, key := range []string{
		"gen_ai.usage.input_tokens",
		"langfuse.observation.usage_details",
		"gen_ai.usage.cost",
		"langfuse.observation.cost_details",
	} {
		if value, ok := spantest.Attribute(spans[0], key); ok {
			t.Errorf("zero usage span carries %s = %v, want no usage", key, value.AsInterface())
		}
	}
	entries := logs.FilterMessage("model call").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d model-call lines, want 1", len(entries))
	}
	if value, ok := entries[0].ContextMap()["input_tokens"]; ok {
		t.Errorf("zero usage log carries input_tokens = %v, want none", value)
	}
}

func TestAnEmbedFailureSpanCarriesNoContent(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.FailNextBody(modeltest.Embeddings, 429, 1, "vendor-body-marker")
	recorder := spantest.Capture(t)
	embedder, err := New(spanRole(provider), WithRetry(1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := embedder.Embed(context.Background(), []string{"input-content-marker"}); err == nil {
		t.Fatal("Embed succeeded against a failing provider")
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if got := ended.Status().Description; got != "provider_error" {
		t.Errorf("status description = %q, want provider_error", got)
	}
	if value, ok := spantest.Attribute(ended, "http.response.status_code"); !ok || value.AsInt64() != 429 {
		t.Errorf("http.response.status_code = %v (present %v), want 429", value.AsInterface(), ok)
	}
	spantest.AssertNoContent(t, spans, "input-content-marker", "vendor-body-marker")
}
