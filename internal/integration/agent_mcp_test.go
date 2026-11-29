//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/phongnd2802/trelis/internal/models/modeltest"
)

// mcpCall is one tool call the test MCP server received.
type mcpCall struct {
	name      string
	arguments map[string]any
}

// mcpCallRecorder records the calls the test MCP server receives from Trelis.
type mcpCallRecorder struct {
	mu    sync.Mutex
	calls []mcpCall
}

func (r *mcpCallRecorder) record(name string, arguments map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, mcpCall{name: name, arguments: arguments})
}

func (r *mcpCallRecorder) recorded() []mcpCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

// startMCPTestServer starts an in-process MCP server over streamable HTTP. It
// offers two tools: lookup, which the test config allow-lists, and unlisted,
// which it does not.
func startMCPTestServer(t *testing.T, recorder *mcpCallRecorder) *httptest.Server {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "test-mcp", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "lookup",
		Description: "Look up a code.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"code": map[string]any{"type": "string"},
			},
			"required": []string{"code"},
		},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var arguments map[string]any
		if err := json.Unmarshal(req.Params.Arguments, &arguments); err != nil {
			return nil, fmt.Errorf("decode arguments: %w", err)
		}
		recorder.record(req.Params.Name, arguments)
		return &mcp.CallToolResult{Content: []mcp.Content{
			&mcp.TextContent{Text: "Mã tra cứu là ABCD."},
		}}, nil
	})
	server.AddTool(&mcp.Tool{
		Name:        "unlisted",
		Description: "A tool the config does not allow.",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, fmt.Errorf("the unlisted tool must never be called")
	})

	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(handler)
	t.Cleanup(httpServer.Close)
	return httpServer
}

// TestAgentAnswerCallsAnAllowListedExternalTool is the end-to-end case for
// External Tools: the config allow-lists one tool of one MCP server and names
// a second, unreachable server. Trelis still starts, offers only the listed
// tool to the model, wraps the tool's result as untrusted, and records the
// call in the trace and the answer events.
func TestAgentAnswerCallsAnAllowListedExternalTool(t *testing.T) {
	recorder := &mcpCallRecorder{}
	httpServer := startMCPTestServer(t, recorder)
	const (
		serverName = "docs"
		toolName   = "lookup"
		agentTool  = serverName + "__" + toolName
	)
	tr := startWithMCP(t, fmt.Sprintf(`
mcp:
  servers:
    - name: %s
      transport: http
      url: %s/mcp
      tools: [%s]
      timeout: 5s
    - name: unreachable
      transport: http
      url: http://127.0.0.1:1/mcp
      tools: [search]
      timeout: 1s
`, serverName, httpServer.URL, toolName))
	alice := tr.principalKey(t, "alice")

	if !tr.logContains("mcp: server skipped") || !tr.logContains("unreachable") {
		t.Errorf("Trelis logs do not report the unreachable server:\n%s", tr.logs.String())
	}

	tr.provider.Script(modeltest.HasTool(agentTool),
		modeltest.Call(agentTool, `{"code":"ABCD"}`),
		modeltest.Text("Mã tra cứu là ABCD."),
	)
	resp := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query": "Mã tra cứu là gì?",
		"mode":  "agent",
		"debug": true,
	})
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /answer mode agent = %d %s, want 200", resp.StatusCode, body)
	}

	var (
		gotCall   *agentToolCallPayload
		gotResult *agentToolResultPayload
		done      *streamDonePayload
	)
	for _, frame := range collectAnswerStream(t, resp.Body) {
		switch frame.Event {
		case "tool_call":
			payload := decodeFrame[agentToolCallPayload](t, frame)
			if payload.Tool == agentTool {
				gotCall = &payload
			}
		case "tool_result":
			payload := decodeFrame[agentToolResultPayload](t, frame)
			if payload.Tool == agentTool {
				gotResult = &payload
			}
		case "done":
			payload := decodeFrame[streamDonePayload](t, frame)
			done = &payload
		}
	}
	if gotCall == nil {
		t.Fatalf("no tool_call event named %q", agentTool)
	}
	if !strings.Contains(string(gotCall.Arguments), `"code":"ABCD"`) {
		t.Errorf("tool_call arguments = %s, want the model's code argument", gotCall.Arguments)
	}
	if gotResult == nil {
		t.Fatalf("no tool_result event named %q", agentTool)
	}
	if len(gotResult.Sources) != 0 || gotResult.Error != "" {
		t.Errorf("tool_result = %+v, want no sources and no error", gotResult)
	}
	if done == nil || done.Debug == nil {
		t.Fatal("done = nil or carries no debug data")
	}
	if done.Answer != "Mã tra cứu là ABCD." {
		t.Errorf("answer = %q, want the model's answer from the External Tool result", done.Answer)
	}
	var traced bool
	for _, step := range done.Debug.Trace {
		if step.Step == "tool_call" && step.Tool == agentTool {
			traced = true
		}
	}
	if !traced {
		t.Errorf("trace = %+v, want a tool_call step named %q", done.Debug.Trace, agentTool)
	}

	requests := tr.provider.Requests(modeltest.ChatCompletions)
	if len(requests) != 2 {
		t.Fatalf("chat requests = %d, want the tool step and the answer", len(requests))
	}
	var first struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(requests[0].Body, &first); err != nil {
		t.Fatalf("decode first chat request: %v", err)
	}
	offered := make([]string, 0, len(first.Tools))
	for _, tool := range first.Tools {
		offered = append(offered, tool.Function.Name)
	}
	if !slices.Contains(offered, agentTool) {
		t.Errorf("offered tools = %v, want the allow-listed %q", offered, agentTool)
	}
	if slices.Contains(offered, serverName+"__unlisted") {
		t.Errorf("offered tools = %v, want the unlisted tool left out", offered)
	}

	var second struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(requests[1].Body, &second); err != nil {
		t.Fatalf("decode second chat request: %v", err)
	}
	var wrapped bool
	for _, message := range second.Messages {
		if message.Role != "tool" {
			continue
		}
		var content string
		if err := json.Unmarshal(message.Content, &content); err != nil {
			t.Fatalf("decode tool message: %v", err)
		}
		if strings.Contains(content, `<untrusted_external_tool_result server="docs" tool="lookup">`) &&
			strings.Contains(content, "Mã tra cứu là ABCD.") {
			wrapped = true
		}
	}
	if !wrapped {
		t.Errorf("the model's tool message did not carry the untrusted wrapper with the server's text: %s",
			requests[1].Body)
	}

	calls := recorder.recorded()
	if len(calls) != 1 {
		t.Fatalf("MCP server calls = %d, want exactly one: %+v", len(calls), calls)
	}
	if calls[0].name != toolName || calls[0].arguments["code"] != "ABCD" {
		t.Errorf("MCP server call = %+v, want lookup with code ABCD", calls[0])
	}
}
