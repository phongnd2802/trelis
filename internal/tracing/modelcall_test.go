package tracing

import (
	"context"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
)

func TestAModelCallSpanNamesThePromptItSent(t *testing.T) {
	recorder := spantest.Capture(t)
	ctx := WithPrompt(context.Background(), "answer")
	_, span := StartModelCall(ctx, ModelCall{
		Role:        "chat",
		Model:       "m",
		Protocol:    "openai-completions",
		Operation:   "chat",
		Observation: ObservationGeneration,
	})
	span.End(Usage{}, 1, 0, nil)

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	for key, want := range map[string]string{
		"trelis.prompt.name":    "answer",
		"trelis.prompt.version": prompts.Version("answer"),
	} {
		value, ok := spantest.Attribute(spans[0], key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
}

func TestAModelCallSpanWithNoPromptCarriesNoPromptAttributes(t *testing.T) {
	recorder := spantest.Capture(t)
	_, span := StartModelCall(context.Background(), ModelCall{
		Role:        "embedding",
		Model:       "e",
		Protocol:    "embeddings",
		Operation:   "embeddings",
		Observation: ObservationEmbedding,
	})
	span.End(Usage{}, 1, 0, nil)

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	for _, key := range []string{"trelis.prompt.name", "trelis.prompt.version"} {
		if value, ok := spantest.Attribute(spans[0], key); ok {
			t.Errorf("a promptless call carries %s = %q", key, value.AsString())
		}
	}
}

func TestAModelCallSpanCarriesTheResponseModel(t *testing.T) {
	recorder := spantest.Capture(t)
	core, logs := observer.New(zap.InfoLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	_, span := StartModelCall(ctx, ModelCall{
		Role:        "chat",
		Model:       "test-chat",
		Protocol:    "openai-completions",
		Operation:   "chat",
		Observation: ObservationGeneration,
	})
	span.Finish(ctx, logger.ModelCall{
		Role:          "chat",
		Model:         "test-chat",
		Protocol:      "openai-completions",
		Attempts:      1,
		ResponseModel: "test-chat-2026-01-01",
	}, nil)

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	if value, ok := spantest.Attribute(spans[0], "gen_ai.response.model"); !ok || value.AsString() != "test-chat-2026-01-01" {
		t.Errorf("gen_ai.response.model = %q (present %v), want test-chat-2026-01-01", value.AsString(), ok)
	}
	entries := logs.FilterMessage("model call").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d model-call lines, want 1", len(entries))
	}
	if got := entries[0].ContextMap()["response_model"]; got != "test-chat-2026-01-01" {
		t.Errorf("log response_model = %v, want test-chat-2026-01-01", got)
	}
}

func TestAModelCallSpanWithoutAResponseModelCarriesNoAttribute(t *testing.T) {
	recorder := spantest.Capture(t)
	core, logs := observer.New(zap.InfoLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	_, span := StartModelCall(ctx, ModelCall{
		Role:        "embedding",
		Model:       "test-embedding",
		Protocol:    "embeddings",
		Operation:   "embeddings",
		Observation: ObservationEmbedding,
	})
	span.Finish(ctx, logger.ModelCall{
		Role:     "embedding",
		Model:    "test-embedding",
		Protocol: "embeddings",
		Attempts: 1,
	}, nil)

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	if value, ok := spantest.Attribute(spans[0], "gen_ai.response.model"); ok {
		t.Errorf("a call with no response model carries gen_ai.response.model = %q", value.AsString())
	}
	entries := logs.FilterMessage("model call").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d model-call lines, want 1", len(entries))
	}
	if got, ok := entries[0].ContextMap()["response_model"]; ok {
		t.Errorf("a call with no response model logs response_model = %v", got)
	}
}
