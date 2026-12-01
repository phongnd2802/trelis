package service

import (
	"testing"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/models/chat"
	"github.com/phongnd2802/trelis/internal/models/embedding"
	"github.com/phongnd2802/trelis/internal/models/modeltest"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
)

func TestAPipelineAnswerStampsEachChatCallWithItsPrompt(t *testing.T) {
	const snapshot = "test-chat-2026-01-01"
	recorder := spantest.Capture(t)
	provider := modeltest.NewFakeProvider(t)
	provider.Script(modeltest.Any(),
		modeltest.Reply{Text: "rewritten question", Model: snapshot},
		modeltest.Reply{Text: "Answer [1].", Model: snapshot})

	modelRole := config.ChatRole{
		Protocol: api.APIOpenAICompletions,
		Endpoint: config.Endpoint{BaseURL: provider.URL(), Model: "test-chat"},
	}
	chatClient, err := chat.NewChat("models.chat", modelRole)
	if err != nil {
		t.Fatal(err)
	}
	embedder, err := embedding.New(config.EmbeddingRole{
		Endpoint:  config.Endpoint{BaseURL: provider.URL(), Model: "test-embedding"},
		BatchSize: 8,
	})
	if err != nil {
		t.Fatal(err)
	}
	documentID := uuid.New()
	chunks := &fakeChunkSearch{denseMatches: []*types.ChunkMatch{{
		Chunk: &types.Chunk{
			ID:         uuid.New(),
			DocumentID: documentID,
			Content:    "Điều 1. Phạm vi điều chỉnh.",
		},
	}}}
	documents := &fakeReadableDocuments{readable: []uuid.UUID{documentID}}
	generator := chat.Generator(chatClient)
	retrieval := NewRetrievalService(documents, chunks, embedder, nil, generator)
	svc := NewAnswerService(retrieval, generator, nil, documents)

	req := answerRequest("question-content-marker", true)
	req.RetrievalConfig = &types.RetrievalConfig{
		Techniques: []types.RetrievalTechnique{
			types.RetrievalTechniqueQueryRewrite,
			types.RetrievalTechniqueDense,
		},
	}
	req.History = []types.ConversationTurn{{Question: "an earlier question", Answer: "an earlier answer"}}
	got, err := svc.Answer(callerContext(uuid.New()), req)
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}

	spans := recorder.Ended()
	seen := make(map[string]bool)
	for _, span := range spans {
		if span.Name() != "chat test-chat" {
			continue
		}
		value, ok := spantest.Attribute(span, "trelis.prompt.name")
		if !ok {
			t.Fatalf("chat span carries no prompt name")
		}
		name := value.AsString()
		seen[name] = true
		if got, ok := spantest.Attribute(span, "trelis.prompt.version"); !ok || got.AsString() != prompts.Version(name) {
			t.Errorf("prompt %s version = %q (present %v), want %s", name, got.AsString(), ok, prompts.Version(name))
		}
		if got, ok := spantest.Attribute(span, "gen_ai.response.model"); !ok || got.AsString() != snapshot {
			t.Errorf("prompt %s response model = %q (present %v), want %s", name, got.AsString(), ok, snapshot)
		}
	}
	for _, want := range []string{"answer", "rewrite"} {
		if !seen[want] {
			t.Errorf("no chat span carries the %s prompt: seen %v", want, seen)
		}
	}

	embeddingSpans := 0
	for _, span := range spans {
		if span.Name() != "embedding test-embedding" {
			continue
		}
		embeddingSpans++
		for _, key := range []string{"trelis.prompt.name", "trelis.prompt.version"} {
			if value, ok := spantest.Attribute(span, key); ok {
				t.Errorf("the retrieval embedding call carries %s = %q", key, value.AsString())
			}
		}
	}
	if embeddingSpans != 1 {
		t.Fatalf("recorded %d embedding spans, want the dense query's one", embeddingSpans)
	}

	if got.Debug == nil {
		t.Fatal("debug = nil, want the trace")
	}
	for _, name := range []string{types.TraceStepRewriteQuery, types.TraceStepGenerate} {
		found := false
		for _, step := range got.Debug.Trace {
			if step.Step != name {
				continue
			}
			found = true
			if step.ResponseModel != snapshot {
				t.Errorf("%s response_model = %q, want %s", name, step.ResponseModel, snapshot)
			}
		}
		if !found {
			t.Errorf("debug trace has no %s step", name)
		}
	}
}
