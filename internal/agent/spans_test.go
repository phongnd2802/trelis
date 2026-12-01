package agent

import (
	"context"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/models/chat"
	"github.com/phongnd2802/trelis/internal/models/modeltest"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
)

func TestAnAgentAnswerSpanCarriesTheToolsetVersionAndPromptNames(t *testing.T) {
	const snapshot = "test-chat-2026-01-01"
	recorder := spantest.Capture(t)
	provider := modeltest.NewFakeProvider(t)
	toolCall := modeltest.Call("chunk_search", `{"query":"thuế"}`)
	toolCall.Model = snapshot
	provider.Script(modeltest.HasTool("chunk_search"), toolCall)
	provider.Script(modeltest.Any(), modeltest.Reply{Text: "the answer", Model: snapshot})
	modelRole := config.ChatRole{
		Protocol: api.APIOpenAICompletions,
		Endpoint: config.Endpoint{BaseURL: provider.URL(), Model: "test-chat"},
	}
	c, err := chat.NewChat("models.chat", modelRole)
	if err != nil {
		t.Fatal(err)
	}
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{source("Điều 1.")},
	}}
	registry := NewRegistry(search)
	engine := NewEngine(registry, chat.Generator(c), 1)

	ctx, answerSpan := tracing.Start(context.Background(), "agent answer")
	turn, err := engine.Begin(ctx, &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "Thuế TNCN là gì?"},
		Mode:             types.AnswerModeAgent,
	}, nil, false)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	result, err := turn.Run(ctx, nil, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	tracing.End(answerSpan, nil)

	spans := recorder.Ended()
	answer, ok := spantest.Find(spans, "agent answer")
	if !ok {
		t.Fatalf("no span named agent answer among %d spans", len(spans))
	}
	wantVersion := toolsetVersion(registry.Definitions(false))
	if value, ok := spantest.Attribute(answer, "trelis.toolset.version"); !ok || value.AsString() != wantVersion {
		t.Errorf("trelis.toolset.version = %q (present %v), want %s", value.AsString(), ok, wantVersion)
	}

	var chatSpans []sdktrace.ReadOnlySpan
	for _, span := range spans {
		if span.Name() == "chat test-chat" {
			chatSpans = append(chatSpans, span)
		}
	}
	if len(chatSpans) != 2 {
		t.Fatalf("recorded %d chat spans, want the first call and the forced one", len(chatSpans))
	}
	for i, want := range []string{promptAgent, promptAgentMaxSteps} {
		if value, ok := spantest.Attribute(chatSpans[i], "trelis.prompt.name"); !ok || value.AsString() != want {
			t.Errorf("chat span %d prompt name = %q (present %v), want %s", i, value.AsString(), ok, want)
		}
		if value, ok := spantest.Attribute(chatSpans[i], "trelis.prompt.version"); !ok || value.AsString() != prompts.Version(want) {
			t.Errorf("chat span %d prompt version = %q (present %v), want %s", i, value.AsString(), ok, prompts.Version(want))
		}
		if value, ok := spantest.Attribute(chatSpans[i], "gen_ai.response.model"); !ok || value.AsString() != snapshot {
			t.Errorf("chat span %d response model = %q (present %v), want %s", i, value.AsString(), ok, snapshot)
		}
	}

	tool, ok := spantest.FindByAttribute(spans, "tool", "trelis.tool.name", "chunk_search")
	if !ok {
		t.Fatalf("no tool span for chunk_search among %d spans", len(spans))
	}
	for _, key := range []string{"trelis.prompt.name", "trelis.prompt.version"} {
		if value, ok := spantest.Attribute(tool, key); ok {
			t.Errorf("the tool span carries %s = %q", key, value.AsString())
		}
	}

	for _, step := range result.Trace {
		if step.Step != types.TraceStepAgentStep {
			continue
		}
		if step.ResponseModel != snapshot {
			t.Errorf("agent_step response_model = %q, want %s", step.ResponseModel, snapshot)
		}
	}
}

func TestABuiltInToolCallIsOneSpan(t *testing.T) {
	recorder := spantest.Capture(t)
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{source("document-content-marker")},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"query-content-marker"}`),
		reply("the answer"),
	}}
	turn := beginJSON(t, caller, NewRegistry(search), 8)

	if _, err := turn.Run(context.Background(), nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}

	spans := recorder.Ended()
	span, ok := spantest.FindByAttribute(spans, "tool", "trelis.tool.name", "chunk_search")
	if !ok {
		t.Fatalf("no tool span for chunk_search among %d spans", len(spans))
	}
	for key, want := range map[string]string{
		"trelis.tool.kind":    "built-in",
		"trelis.tool.name":    "chunk_search",
		"trelis.tool.outcome": "ok",
	} {
		value, ok := spantest.Attribute(span, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
	if _, ok := spantest.Attribute(span, "trelis.tool.mcp_server"); ok {
		t.Error("a built-in tool span carries an MCP server")
	}
	spantest.AssertNoContent(t, spans, "query-content-marker", "document-content-marker")
}

// externalFakeTool is a fake External Tool: it needs a Tool Approval and its
// name carries the MCP server, as the real external tools' names do.
type externalFakeTool struct{ fakeTool }

func (t *externalFakeTool) RequiresApproval() bool { return true }

func TestAnExternalToolCallNamesItsServer(t *testing.T) {
	recorder := spantest.Capture(t)
	lookup := &externalFakeTool{fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{
		Text: "document-content-marker",
	}}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "docs__lookup", `{"query":"query-content-marker"}`),
		reply("the answer"),
	}}
	turn := begin(t, caller, NewRegistry(lookup), 8)

	if _, err := turn.Run(context.Background(), nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}

	spans := recorder.Ended()
	span, ok := spantest.FindByAttribute(spans, "tool", "trelis.tool.name", "docs__lookup")
	if !ok {
		t.Fatalf("no tool span for docs__lookup among %d spans", len(spans))
	}
	for key, want := range map[string]string{
		"trelis.tool.kind":       "external",
		"trelis.tool.name":       "docs__lookup",
		"trelis.tool.mcp_server": "docs",
		"trelis.tool.outcome":    "error",
	} {
		value, ok := spantest.Attribute(span, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
	spantest.AssertNoContent(t, spans, "query-content-marker", "document-content-marker")
}

func TestAnUnknownToolNameNeverReachesTheSpan(t *testing.T) {
	recorder := spantest.Capture(t)
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "model-output-content-marker", `{"query":"argument-content-marker"}`),
		reply("the answer"),
	}}
	turn := beginJSON(t, caller, NewRegistry(), 8)

	if _, err := turn.Run(context.Background(), nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}

	spans := recorder.Ended()
	span, ok := spantest.Find(spans, "tool")
	if !ok {
		t.Fatalf("no span named tool among %d spans", len(spans))
	}
	if value, ok := spantest.Attribute(span, "trelis.tool.name"); ok {
		t.Errorf("an unknown tool's name reached the span as %q", value.AsString())
	}
	if value, ok := spantest.Attribute(span, "trelis.tool.mcp_server"); ok {
		t.Errorf("an unknown tool's MCP server reached the span as %q", value.AsString())
	}
	if value, ok := spantest.Attribute(span, "trelis.tool.outcome"); !ok || value.AsString() != "unavailable" {
		t.Errorf("outcome = %q (present %v), want unavailable", value.AsString(), ok)
	}
	spantest.AssertNoContent(t, spans, "model-output-content-marker", "argument-content-marker")
}
