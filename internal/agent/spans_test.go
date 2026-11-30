package agent

import (
	"context"
	"testing"

	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
)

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
