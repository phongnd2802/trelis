package rerank

import (
	"context"
	"testing"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/models/modeltest"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
)

func spanRole(provider *modeltest.FakeProvider) config.RerankRole {
	return config.RerankRole{Endpoint: config.Endpoint{
		BaseURL: provider.URL(),
		Model:   "test-rerank",
		Price:   config.Price{InputPerMillion: floatPtr(1)},
	}}
}

func floatPtr(v float64) *float64 { return &v }

func TestARerankSpanCarriesTheResponseModel(t *testing.T) {
	cases := []struct {
		name  string
		model string
		want  bool
	}{
		{name: "snapshot", model: "test-rerank-2026-01-01", want: true},
		{name: "omitted", model: "", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := modeltest.NewFakeProvider(t)
			provider.RerankModel(tc.model)
			recorder := spantest.Capture(t)
			reranker, err := New(spanRole(provider))
			if err != nil {
				t.Fatal(err)
			}

			if _, err := reranker.Rerank(context.Background(), "query", []string{"document"}); err != nil {
				t.Fatalf("Rerank: %v", err)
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

func TestARerankCallIsOneSpanWithItsUsage(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	recorder := spantest.Capture(t)
	reranker, err := New(spanRole(provider))
	if err != nil {
		t.Fatal(err)
	}

	query := "query-content-marker"
	documents := []string{"document-content-marker one", "document-content-marker two"}
	if _, err := reranker.Rerank(context.Background(), query, documents); err != nil {
		t.Fatalf("Rerank: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if ended.Name() != "rerank test-rerank" {
		t.Errorf("span name = %q, want rerank test-rerank", ended.Name())
	}
	for key, want := range map[string]any{
		"trelis.model.role":         "rerank",
		"gen_ai.request.model":      "test-rerank",
		"gen_ai.operation.name":     "rerank",
		"langfuse.observation.type": "span",
		"trelis.model.attempts":     int64(1),
		"gen_ai.usage.input_tokens": int64(5),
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
	for _, key := range []string{
		"langfuse.observation.input",
		"langfuse.observation.output",
		"langfuse.trace.input",
		"langfuse.trace.output",
	} {
		if value, ok := spantest.Attribute(ended, key); ok {
			t.Errorf("a rerank span carries %s = %q, want no content", key, value.AsString())
		}
	}
	spantest.AssertNoContent(t, spans, "query-content-marker", "document-content-marker")
}

func TestARerankFailureSpanCarriesNoContent(t *testing.T) {
	provider := modeltest.NewFakeProvider(t)
	provider.FailNextBody(modeltest.Rerank, 503, 1, "vendor-body-marker")
	recorder := spantest.Capture(t)
	reranker, err := New(spanRole(provider), WithRetry(api.Retry{MaxAttempts: 1}))
	if err != nil {
		t.Fatal(err)
	}

	if _, err := reranker.Rerank(context.Background(), "query-content-marker", []string{"document-content-marker"}); err == nil {
		t.Fatal("Rerank succeeded against a failing provider")
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	ended := spans[0]
	if got := ended.Status().Description; got != "provider_error" {
		t.Errorf("status description = %q, want provider_error", got)
	}
	if value, ok := spantest.Attribute(ended, "http.response.status_code"); !ok || value.AsInt64() != 503 {
		t.Errorf("http.response.status_code = %v (present %v), want 503", value.AsInterface(), ok)
	}
	spantest.AssertNoContent(t, spans, "query-content-marker", "document-content-marker", "vendor-body-marker")
}
