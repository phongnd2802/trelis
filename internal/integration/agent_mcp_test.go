//go:build integration

package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/phongnd2802/trelis/internal/models/modeltest"
)

// answerStartedPayload is the data body of a started Answer Event.
type answerStartedPayload struct {
	AnswerID string `json:"answer_id"`
}

// toolApprovalEventPayload is the data body of a tool_approval Answer Event.
type toolApprovalEventPayload struct {
	ApprovalID string          `json:"approval_id"`
	Step       int             `json:"step"`
	CallID     string          `json:"call_id"`
	Tool       string          `json:"tool"`
	Arguments  json.RawMessage `json:"arguments"`
	ExpiresAt  time.Time       `json:"expires_at"`
}

// toolApprovalResolvedPayload is the data body of a tool_approval_resolved
// Answer Event.
type toolApprovalResolvedPayload struct {
	ApprovalID string `json:"approval_id"`
	CallID     string `json:"call_id"`
	Status     string `json:"status"`
}

// toolApprovalView is the data body of GET or POST /tool-approvals/{id}.
type toolApprovalView struct {
	ID             string          `json:"id"`
	AnswerID       string          `json:"answer_id"`
	ConversationID *string         `json:"conversation_id"`
	CallID         string          `json:"call_id"`
	Tool           string          `json:"tool"`
	Arguments      json.RawMessage `json:"arguments"`
	Status         string          `json:"status"`
	Remember       bool            `json:"remember"`
	ExpiresAt      time.Time       `json:"expires_at"`
	ResolvedAt     *time.Time      `json:"resolved_at"`
}

// toolApprovalEnvelope is the response of GET or POST /tool-approvals/{id}.
type toolApprovalEnvelope struct {
	Success bool             `json:"success"`
	Data    toolApprovalView `json:"data"`
}

// readUntilAnswerEvent reads frames until the named event arrives and returns
// every frame it read; the last one is that event.
func readUntilAnswerEvent(t *testing.T, reader *bufio.Reader, event string) []answerStreamFrame {
	t.Helper()
	var frames []answerStreamFrame
	for {
		frame, err := readAnswerStreamFrame(reader)
		if err != nil {
			t.Fatalf("read the answer stream waiting for %q: %v", event, err)
		}
		frames = append(frames, frame)
		if frame.Event == event {
			return frames
		}
	}
}

// resolveToolApproval sends POST /tool-approvals/{id}.
func (tr *trelis) resolveToolApproval(t *testing.T, key, id, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, tr.url+"/tool-approvals/"+id, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /tool-approvals/%s: %v", id, err)
	}
	return resp
}

// readToolApproval decodes a GET or POST /tool-approvals/{id} response.
func readToolApproval(t *testing.T, resp *http.Response) toolApprovalEnvelope {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var envelope toolApprovalEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		t.Fatalf("decode the Tool Approval response: %v", err)
	}
	return envelope
}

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

// mcpTestHandler builds the in-process MCP server the MCP tests call. It
// offers two tools: lookup, which the test config allow-lists, and unlisted,
// which it does not.
func mcpTestHandler(t *testing.T, recorder *mcpCallRecorder) http.Handler {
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

	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
}

// startMCPTestServer starts the in-process MCP server over streamable HTTP.
func startMCPTestServer(t *testing.T, recorder *mcpCallRecorder) *httptest.Server {
	t.Helper()
	httpServer := httptest.NewServer(mcpTestHandler(t, recorder))
	t.Cleanup(httpServer.Close)
	return httpServer
}

// chatTools decodes the function names one chat request offers.
func chatTools(t *testing.T, body []byte) []string {
	t.Helper()
	var request struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatalf("decode chat request tools: %v", err)
	}
	names := make([]string, 0, len(request.Tools))
	for _, tool := range request.Tools {
		names = append(names, tool.Function.Name)
	}
	return names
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
		gotCall     *agentToolCallPayload
		gotApproval *toolApprovalEventPayload
		gotResolved *toolApprovalResolvedPayload
		gotResult   *agentToolResultPayload
		done        *streamDonePayload
	)
	reader := bufio.NewReader(resp.Body)
	for {
		frame, err := readAnswerStreamFrame(reader)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read the answer stream: %v", err)
		}
		switch frame.Event {
		case "tool_call":
			payload := decodeFrame[agentToolCallPayload](t, frame)
			if payload.Tool == agentTool {
				gotCall = &payload
			}
		case "tool_approval":
			payload := decodeFrame[toolApprovalEventPayload](t, frame)
			if payload.Tool == agentTool {
				gotApproval = &payload
			}
			approvalResp := tr.resolveToolApproval(t, alice, payload.ApprovalID, `{"decision":"approve"}`)
			if approvalResp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(approvalResp.Body)
				t.Fatalf("POST /tool-approvals/%s = %d %s, want 200", payload.ApprovalID, approvalResp.StatusCode, body)
			}
			approved := readToolApproval(t, approvalResp)
			if approved.Data.Status != "approved" {
				t.Errorf("resolved approval = %+v, want approved", approved.Data)
			}
		case "tool_approval_resolved":
			payload := decodeFrame[toolApprovalResolvedPayload](t, frame)
			gotResolved = &payload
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
	if gotApproval == nil {
		t.Fatalf("no tool_approval event named %q", agentTool)
	}
	if gotApproval.Step != 1 || gotApproval.CallID != gotCall.CallID ||
		!strings.Contains(string(gotApproval.Arguments), `"code":"ABCD"`) || gotApproval.ExpiresAt.IsZero() {
		t.Errorf("tool_approval = %+v, want the model's call, its arguments and an expiry", gotApproval)
	}
	if gotResolved == nil || gotResolved.Status != "approved" || gotResolved.ApprovalID != gotApproval.ApprovalID {
		t.Errorf("tool_approval_resolved = %+v, want the approved request", gotResolved)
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
	offered := chatTools(t, requests[0].Body)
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

// TestAToolApprovalSurvivesAReconnectAndCanBeRemembered is the end-to-end case
// for Tool Approval: a streamed Agent Answer's External Tool call waits, the
// client drops and resumes to see the pending approval again, another
// Principal cannot resolve it, approving it with remember runs the call once,
// the next answer in the same Conversation calls the tool without a new
// approval, a rejection in another Conversation reaches the model as the tool
// error, and a JSON answer never offers the External Tool at all.
func TestAToolApprovalSurvivesAReconnectAndCanBeRemembered(t *testing.T) {
	recorder := &mcpCallRecorder{}
	httpServer := startMCPTestServer(t, recorder)
	const (
		serverName = "docs"
		toolName   = "lookup"
		agentTool  = serverName + "__" + toolName
	)
	tr := startWithMCP(t, fmt.Sprintf(`
mcp:
  approval_timeout: 30s
  servers:
    - name: %s
      transport: http
      url: %s/mcp
      tools: [%s]
      timeout: 5s
`, serverName, httpServer.URL, toolName))
	alice, bob := tr.principalKey(t, "alice"), tr.principalKey(t, "bob")

	tr.provider.Script(modeltest.HasTool(agentTool),
		modeltest.Call(agentTool, `{"code":"ABCD"}`),
		modeltest.Text("Mã tra cứu là ABCD."),
		modeltest.Call(agentTool, `{"code":"ABCD"}`),
		modeltest.Text("Mã tra cứu vẫn là ABCD."),
		modeltest.Call(agentTool, `{"code":"ABCD"}`),
		modeltest.Text("Tôi không tra cứu được."),
	)
	tr.provider.Script(modeltest.HasTool("chunk_search"),
		modeltest.Text("JSON answer without External Tools."),
	)

	conversationID := tr.createConversation(t, alice)
	otherConversationID := tr.createConversation(t, alice)

	// The first answer reaches the gated tool and stops before running it.
	first := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query":           "Mã tra cứu là gì?",
		"mode":            "agent",
		"conversation_id": conversationID,
	})
	if first.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(first.Body)
		t.Fatalf("POST /answer mode agent = %d %s, want 200", first.StatusCode, body)
	}
	reader := bufio.NewReader(first.Body)
	frames := readUntilAnswerEvent(t, reader, "tool_approval")
	approvalFrame := frames[len(frames)-1]
	approval := decodeFrame[toolApprovalEventPayload](t, approvalFrame)
	lastBeforeApproval := strconv.FormatInt(approvalFrame.ID-1, 10)
	var started struct {
		AnswerID string `json:"answer_id"`
	}
	if err := json.Unmarshal(frames[0].Data, &started); err != nil || started.AnswerID == "" {
		t.Fatalf("started event = %s (%v), want the answer ID", frames[0].Data, err)
	}
	_ = first.Body.Close()

	if calls := recorder.recorded(); len(calls) != 0 {
		t.Fatalf("MCP server calls before approval = %d, want the call held: %+v", len(calls), calls)
	}

	// The pending approval is readable, and the SSE event replays.
	pending := readToolApproval(t, tr.get(t, "/tool-approvals/"+approval.ApprovalID, alice))
	if pending.Data.Status != "pending" || pending.Data.AnswerID != started.AnswerID ||
		pending.Data.CallID != approval.CallID || pending.Data.Tool != agentTool ||
		!strings.Contains(string(pending.Data.Arguments), `"code"`) ||
		pending.Data.ConversationID == nil || *pending.Data.ConversationID != conversationID ||
		pending.Data.ResolvedAt != nil {
		t.Errorf("pending approval = %+v, want the stored pending request", pending.Data)
	}

	resumed := tr.answerEvents(t, context.Background(), alice, started.AnswerID, lastBeforeApproval)
	replayed := readUntilAnswerEvent(t, bufio.NewReader(resumed.Body), "tool_approval")
	_ = resumed.Body.Close()
	if got := decodeFrame[toolApprovalEventPayload](t, replayed[len(replayed)-1]); got.ApprovalID != approval.ApprovalID {
		t.Errorf("replayed approval = %+v, want %s", got, approval.ApprovalID)
	}

	// Another Principal gets the same 404 for reading and resolving it, and
	// the approval stays pending.
	foreignGet := tr.get(t, "/tool-approvals/"+approval.ApprovalID, bob)
	foreignGetBody, _ := io.ReadAll(foreignGet.Body)
	_ = foreignGet.Body.Close()
	foreignPost := tr.resolveToolApproval(t, bob, approval.ApprovalID, `{"decision":"approve"}`)
	foreignPostBody, _ := io.ReadAll(foreignPost.Body)
	_ = foreignPost.Body.Close()
	if foreignGet.StatusCode != http.StatusNotFound || foreignPost.StatusCode != http.StatusNotFound ||
		string(foreignGetBody) != string(foreignPostBody) {
		t.Errorf("foreign GET = %d %s, foreign POST = %d %s; want the same 404",
			foreignGet.StatusCode, foreignGetBody, foreignPost.StatusCode, foreignPostBody)
	}
	if still := readToolApproval(t, tr.get(t, "/tool-approvals/"+approval.ApprovalID, alice)); still.Data.Status != "pending" {
		t.Errorf("status after a foreign decision = %q, want still pending", still.Data.Status)
	}

	// Alice approves it for the rest of the Conversation.
	approved := tr.resolveToolApproval(t, alice, approval.ApprovalID,
		`{"decision":"approve","remember":true}`)
	resolvedApproval := readToolApproval(t, approved)
	if approved.StatusCode != http.StatusOK {
		t.Fatalf("POST /tool-approvals = %d, want 200", approved.StatusCode)
	}
	if resolvedApproval.Data.Status != "approved" || !resolvedApproval.Data.Remember ||
		resolvedApproval.Data.ResolvedAt == nil {
		t.Errorf("resolved approval = %+v, want approved, remembered and resolved", resolvedApproval.Data)
	}

	// The answer continues: the call runs once and the stream finishes.
	final := tr.answerEvents(t, context.Background(), alice, started.AnswerID, lastBeforeApproval)
	finalFrames := collectAnswerStream(t, final.Body)
	_ = final.Body.Close()
	var (
		sawResolved bool
		sawResult   bool
		done        *streamDonePayload
	)
	for _, frame := range finalFrames {
		switch frame.Event {
		case "tool_approval_resolved":
			payload := decodeFrame[toolApprovalResolvedPayload](t, frame)
			sawResolved = payload.ApprovalID == approval.ApprovalID && payload.Status == "approved"
		case "tool_result":
			payload := decodeFrame[agentToolResultPayload](t, frame)
			if payload.Tool == agentTool && payload.Error == "" && len(payload.Sources) == 0 {
				sawResult = true
			}
		case "done":
			payload := decodeFrame[streamDonePayload](t, frame)
			done = &payload
		}
	}
	if !sawResolved || !sawResult || done == nil || done.Answer != "Mã tra cứu là ABCD." {
		t.Errorf("resolved = %v, result = %v, done = %+v; want the approved call and its answer",
			sawResolved, sawResult, done)
	}
	if calls := recorder.recorded(); len(calls) != 1 {
		t.Fatalf("MCP server calls after approval = %d, want the one approved call", len(calls))
	}

	// The next answer in the same Conversation runs the tool with no approval
	// event at all.
	second := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query":           "và mã đó thì sao?",
		"mode":            "agent",
		"conversation_id": conversationID,
	})
	if second.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(second.Body)
		t.Fatalf("second POST /answer = %d %s, want 200", second.StatusCode, body)
	}
	var (
		secondApprovals int
		secondDone      *streamDonePayload
	)
	for _, frame := range collectAnswerStream(t, second.Body) {
		switch frame.Event {
		case "tool_approval", "tool_approval_resolved":
			secondApprovals++
		case "done":
			payload := decodeFrame[streamDonePayload](t, frame)
			secondDone = &payload
		}
	}
	_ = second.Body.Close()
	if secondApprovals != 0 {
		t.Errorf("second answer sent %d approval events, want the remembered tool to run at once", secondApprovals)
	}
	if secondDone == nil || secondDone.Answer != "Mã tra cứu vẫn là ABCD." {
		t.Errorf("second answer = %+v, want the tool's next result", secondDone)
	}
	if calls := recorder.recorded(); len(calls) != 2 {
		t.Errorf("MCP server calls = %d, want the remembered call to run", len(calls))
	}

	// A rejection in another Conversation reaches the model as the tool error,
	// and the server is never called.
	third := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query":           "Mã tra cứu là gì?",
		"mode":            "agent",
		"conversation_id": otherConversationID,
	})
	if third.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(third.Body)
		t.Fatalf("third POST /answer = %d %s, want 200", third.StatusCode, body)
	}
	thirdReader := bufio.NewReader(third.Body)
	thirdFrames := readUntilAnswerEvent(t, thirdReader, "tool_approval")
	thirdApproval := decodeFrame[toolApprovalEventPayload](t, thirdFrames[len(thirdFrames)-1])
	rejected := tr.resolveToolApproval(t, alice, thirdApproval.ApprovalID, `{"decision":"reject"}`)
	if rejected.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(rejected.Body)
		t.Fatalf("POST reject = %d %s, want 200", rejected.StatusCode, body)
	}
	_ = rejected.Body.Close()
	var (
		rejection string
		thirdDone *streamDonePayload
	)
	for _, frame := range collectAnswerStream(t, thirdReader) {
		switch frame.Event {
		case "tool_result":
			payload := decodeFrame[agentToolResultPayload](t, frame)
			if payload.Tool == agentTool {
				rejection = payload.Error
			}
		case "done":
			payload := decodeFrame[streamDonePayload](t, frame)
			thirdDone = &payload
		}
	}
	_ = third.Body.Close()
	if rejection != "the asking Principal rejected this External Tool call" {
		t.Errorf("tool_result error = %q, want the rejection", rejection)
	}
	if thirdDone == nil || thirdDone.Answer != "Tôi không tra cứu được." {
		t.Errorf("third answer = %+v, want the model's answer after the rejection", thirdDone)
	}
	if calls := recorder.recorded(); len(calls) != 2 {
		t.Errorf("MCP server calls after a rejection = %d, want the rejected call never run", len(calls))
	}

	// A JSON Agent Answer has no channel for an approval request, so it does
	// not offer the External Tool.
	jsonResp := tr.post(t, "/answer", alice, map[string]any{
		"query": "Mã tra cứu là gì?",
		"mode":  "agent",
	})
	if jsonResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(jsonResp.Body)
		t.Fatalf("JSON POST /answer = %d %s, want 200", jsonResp.StatusCode, body)
	}
	var jsonAnswer answerView
	if err := json.NewDecoder(jsonResp.Body).Decode(&jsonAnswer); err != nil {
		t.Fatalf("decode the JSON answer: %v", err)
	}
	_ = jsonResp.Body.Close()
	if jsonAnswer.Data.Answer != "JSON answer without External Tools." {
		t.Errorf("JSON answer = %q, want the scripted answer", jsonAnswer.Data.Answer)
	}
	requests := tr.provider.Requests(modeltest.ChatCompletions)
	last := requests[len(requests)-1]
	for _, tool := range chatTools(t, last.Body) {
		if tool == agentTool {
			t.Errorf("the JSON answer offered %q, want no External Tool", agentTool)
		}
	}
}

// TestRestrictedDocumentsBlockExternalTools is the end-to-end case for
// ADR-0004 rule 4: an answer that reads a Restricted Document refuses every
// later External Tool call without asking for a Tool Approval, while an answer
// that reads only everyone Documents still calls the tool after Alice approves
// it. A Conversation whose earlier turn cited the Restricted Document blocks
// the tool from its first chat call.
func TestRestrictedDocumentsBlockExternalTools(t *testing.T) {
	recorder := &mcpCallRecorder{}
	httpServer := startMCPTestServer(t, recorder)
	const (
		serverName = "docs"
		toolName   = "lookup"
		agentTool  = serverName + "__" + toolName
		blocked    = "External Tools are blocked for the rest of this answer because it read a Restricted Document"
	)
	tr := startWithMCP(t, fmt.Sprintf(`
mcp:
  approval_timeout: 30s
  servers:
    - name: %s
      transport: http
      url: %s/mcp
      tools: [%s]
      timeout: 5s
`, serverName, httpServer.URL, toolName))
	alice := tr.principalKey(t, "alice")

	restrictedID := tr.upload(t, alice, "restricted.md", "# Restricted\n\nThe zetalock code is 1234.\n")
	everyoneID := tr.uploadBytesWithFields(t, alice, "public.md",
		[]byte("# Public\n\nThe omegapass code is 5678.\n"), map[string]string{"everyone": "true"})
	for _, doc := range []struct{ name, id string }{
		{"Restricted Document", restrictedID},
		{"everyone Document", everyoneID},
	} {
		if got := tr.waitForIngest(t, alice, doc.id); got.ParseStatus != "completed" {
			t.Fatalf("%s parse_status = %q (%q), want completed", doc.name, got.ParseStatus, got.ParseError)
		}
	}

	const (
		restrictedQuery = "What is the zetalock code?"
		publicQuery     = "What is the omegapass code?"
		followUpQuery   = "And what was that code again?"
	)
	conversationID := tr.createConversation(t, alice)

	// The first answer reads the Restricted Document and asks for the
	// External Tool in the same step. The search runs, then the tool call is
	// refused before any approval.
	tr.provider.Script(modeltest.All(modeltest.HasTool(agentTool), modeltest.Contains(restrictedQuery)),
		modeltest.Reply{ToolCalls: []modeltest.ToolCall{
			{Name: "chunk_search", Arguments: `{"query":"zetalock"}`},
			{Name: agentTool, Arguments: `{"code":"ABCD"}`},
		}})
	tr.provider.Reply(modeltest.All(modeltest.Contains(restrictedQuery), modeltest.LastRole("tool")),
		modeltest.Text("The zetalock code is 1234 [1]."))

	beforeFirst := tr.provider.CallCount(modeltest.ChatCompletions)
	first := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query":            restrictedQuery,
		"mode":             "agent",
		"conversation_id":  conversationID,
		"retrieval_config": map[string]any{"techniques": []string{"bm25"}},
		"debug":            true,
	})
	if first.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(first.Body)
		t.Fatalf("first POST /answer = %d %s, want 200", first.StatusCode, body)
	}
	var (
		firstAnswerID  string
		firstApprovals int
		firstCalls     []string
		firstResult    *agentToolResultPayload
		firstDone      *streamDonePayload
	)
	for _, frame := range collectAnswerStream(t, first.Body) {
		switch frame.Event {
		case "started":
			started := decodeFrame[answerStartedPayload](t, frame)
			firstAnswerID = started.AnswerID
		case "tool_approval", "tool_approval_resolved":
			firstApprovals++
		case "tool_call":
			payload := decodeFrame[agentToolCallPayload](t, frame)
			firstCalls = append(firstCalls, payload.Tool)
		case "tool_result":
			payload := decodeFrame[agentToolResultPayload](t, frame)
			if payload.Tool == agentTool {
				firstResult = &payload
			}
		case "done":
			payload := decodeFrame[streamDonePayload](t, frame)
			firstDone = &payload
		}
	}
	_ = first.Body.Close()
	if firstApprovals != 0 {
		t.Errorf("first answer sent %d approval events, want the blocked call refused before any", firstApprovals)
	}
	if want := []string{"chunk_search", agentTool}; !slices.Equal(firstCalls, want) {
		t.Errorf("first answer tool calls = %v, want %v", firstCalls, want)
	}
	if firstResult == nil || firstResult.Error != blocked || len(firstResult.Sources) != 0 {
		t.Errorf("first answer's External Tool result = %+v, want the block and no source", firstResult)
	}
	if firstDone == nil || firstDone.Debug == nil {
		t.Fatal("first answer's done carries no debug data")
	}
	var firstBlocked bool
	for _, step := range firstDone.Debug.Trace {
		if step.Tool == agentTool && step.Blocked == "restricted_document" {
			firstBlocked = true
		}
	}
	if !firstBlocked {
		t.Errorf("first answer trace = %+v, want the blocked External Tool step", firstDone.Debug.Trace)
	}
	if calls := recorder.recorded(); len(calls) != 0 {
		t.Fatalf("MCP server calls after the blocked answer = %d, want none: %+v", len(calls), calls)
	}
	if firstAnswerID == "" {
		t.Fatal("first answer's started event named no answer_id")
	}
	var approvalRows int
	if err := tr.pgConn(t).QueryRow(context.Background(),
		"SELECT count(*) FROM tool_approvals WHERE answer_id = $1", firstAnswerID).Scan(&approvalRows); err != nil {
		t.Fatalf("count the blocked answer's Tool Approvals: %v", err)
	}
	if approvalRows != 0 {
		t.Errorf("tool_approvals rows for the blocked answer = %d, want none", approvalRows)
	}

	// The next chat call no longer offers the External Tool.
	requests := tr.provider.Requests(modeltest.ChatCompletions)
	if beforeFirst+2 != len(requests) {
		t.Fatalf("first answer chat requests = %d, want the tool step and the answer", len(requests)-beforeFirst)
	}
	if offered := chatTools(t, requests[beforeFirst].Body); !slices.Contains(offered, agentTool) {
		t.Errorf("first answer's first call offered %v, want %q", offered, agentTool)
	}
	if offered := chatTools(t, requests[beforeFirst+1].Body); slices.Contains(offered, agentTool) {
		t.Errorf("first answer's blocked call offered %v, want no External Tool", offered)
	}

	// A search that finds only the everyone Document leaves the External Tool
	// offered and gated: Alice approves it and the server is called.
	tr.provider.Script(modeltest.All(modeltest.HasTool(agentTool), modeltest.Contains(publicQuery)),
		modeltest.Reply{ToolCalls: []modeltest.ToolCall{
			{Name: "chunk_search", Arguments: `{"query":"omegapass"}`},
			{Name: agentTool, Arguments: `{"code":"ABCD"}`},
		}},
		modeltest.Text("The omegapass code is 5678 [1]."))

	second := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query":            publicQuery,
		"mode":             "agent",
		"retrieval_config": map[string]any{"techniques": []string{"bm25"}},
		"debug":            true,
	})
	if second.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(second.Body)
		t.Fatalf("second POST /answer = %d %s, want 200", second.StatusCode, body)
	}
	var (
		secondApproved bool
		secondCalled   bool
		secondDone     *streamDonePayload
		secondSources  []citationView
	)
	secondReader := bufio.NewReader(second.Body)
	for {
		frame, err := readAnswerStreamFrame(secondReader)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read the second answer stream: %v", err)
		}
		switch frame.Event {
		case "tool_approval":
			payload := decodeFrame[toolApprovalEventPayload](t, frame)
			if payload.Tool != agentTool {
				continue
			}
			resp := tr.resolveToolApproval(t, alice, payload.ApprovalID, `{"decision":"approve"}`)
			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("approve %s = %d %s, want 200", payload.ApprovalID, resp.StatusCode, body)
			}
			if approved := readToolApproval(t, resp); approved.Data.Status == "approved" {
				secondApproved = true
			}
		case "tool_result":
			payload := decodeFrame[agentToolResultPayload](t, frame)
			switch payload.Tool {
			case "chunk_search":
				secondSources = payload.Sources
			case agentTool:
				secondCalled = payload.Error == ""
			}
		case "done":
			payload := decodeFrame[streamDonePayload](t, frame)
			secondDone = &payload
		}
	}
	_ = second.Body.Close()
	if !secondApproved {
		t.Error("second answer never sent an approved Tool Approval")
	}
	if !secondCalled {
		t.Error("second answer did not run the approved External Tool")
	}
	if len(secondSources) == 0 {
		t.Fatal("second answer's search surfaced no source")
	}
	for _, source := range secondSources {
		if source.DocumentID != everyoneID {
			t.Errorf("second answer's search source = %+v, want only the everyone Document", source)
		}
	}
	if secondDone == nil || secondDone.Answer != "The omegapass code is 5678 [1]." {
		t.Errorf("second answer = %+v, want the scripted answer", secondDone)
	}
	if calls := recorder.recorded(); len(calls) != 1 {
		t.Fatalf("MCP server calls after the approved answer = %d, want exactly one: %+v", len(calls), calls)
	}

	// The first answer's Conversation turn cited the Restricted Document, so
	// the follow-up blocks External Tools from its first chat call.
	beforeFollowUp := tr.provider.CallCount(modeltest.ChatCompletions)
	tr.provider.Reply(modeltest.Contains(followUpQuery), modeltest.Text("The zetalock code is 1234."))
	third := tr.streamAnswer(t, context.Background(), alice, map[string]any{
		"query":            followUpQuery,
		"mode":             "agent",
		"conversation_id":  conversationID,
		"retrieval_config": map[string]any{"techniques": []string{"bm25"}},
		"debug":            true,
	})
	if third.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(third.Body)
		t.Fatalf("follow-up POST /answer = %d %s, want 200", third.StatusCode, body)
	}
	var (
		thirdApprovals int
		thirdDone      *streamDonePayload
	)
	for _, frame := range collectAnswerStream(t, third.Body) {
		switch frame.Event {
		case "tool_approval", "tool_approval_resolved":
			thirdApprovals++
		case "done":
			payload := decodeFrame[streamDonePayload](t, frame)
			thirdDone = &payload
		}
	}
	_ = third.Body.Close()
	if thirdApprovals != 0 {
		t.Errorf("follow-up sent %d approval events, want the Restricted history to block from the start", thirdApprovals)
	}
	if thirdDone == nil || thirdDone.Answer != "The zetalock code is 1234." {
		t.Errorf("follow-up answer = %+v, want the scripted answer", thirdDone)
	}
	if calls := recorder.recorded(); len(calls) != 1 {
		t.Errorf("MCP server calls after the follow-up = %d, want the blocked call never run", len(calls))
	}
	requests = tr.provider.Requests(modeltest.ChatCompletions)
	if beforeFollowUp >= len(requests) {
		t.Fatal("follow-up made no chat request")
	}
	if offered := chatTools(t, requests[beforeFollowUp].Body); slices.Contains(offered, agentTool) {
		t.Errorf("follow-up's first chat call offered %v, want no External Tool", offered)
	}
}
