package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// approvalTool is a fake External Tool whose calls wait for a Tool Approval.
type approvalTool struct {
	fakeTool
	requires bool
}

func (t *approvalTool) RequiresApproval() bool { return t.requires }

// fakeGate answers Tool Approval requests with one fixed resolution and
// records what the turn asked. A nil approval means the tool is already
// allowed for the Conversation.
type fakeGate struct {
	approval   *types.ToolApproval
	status     types.ToolApprovalStatus
	requestErr error
	waitErr    error
	onWait     func()
	requests   []types.ToolApprovalRequest
	waits      []uuid.UUID
}

func (g *fakeGate) Request(_ context.Context, request types.ToolApprovalRequest) (*types.ToolApproval, error) {
	g.requests = append(g.requests, request)
	return g.approval, g.requestErr
}

func (g *fakeGate) Wait(_ context.Context, id uuid.UUID) (types.ToolApprovalStatus, error) {
	g.waits = append(g.waits, id)
	if g.onWait != nil {
		g.onWait()
	}
	return g.status, g.waitErr
}

var _ interfaces.ToolApprovalGate = (*fakeGate)(nil)

func newApprovalGate(status types.ToolApprovalStatus) *fakeGate {
	return &fakeGate{
		approval: &types.ToolApproval{
			ID:        uuid.New(),
			CallID:    "call_1",
			Tool:      "docs__lookup",
			Arguments: json.RawMessage(`{"code":"ABCD"}`),
			ExpiresAt: time.Date(2026, 11, 30, 10, 2, 0, 0, time.UTC),
		},
		status: status,
	}
}

func TestAnApprovalRequiredToolWaitsForItsGate(t *testing.T) {
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "docs__lookup", `{"code":"ABCD"}`),
		reply("The code is ABCD."),
	}}
	turn := begin(t, caller, NewRegistry(external), 8)
	gate := newApprovalGate(types.ToolApprovalApproved)
	var gateCalls int
	gate.onWait = func() {
		gateCalls = len(external.calls)
	}

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), gate, func(event types.AgentEvent) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gateCalls != 0 {
		t.Errorf("tool calls while the gate waited = %d, want the call held until approval", gateCalls)
	}
	if len(external.calls) != 1 {
		t.Errorf("tool calls = %d, want one after approval", len(external.calls))
	}
	if result.Answer != "The code is ABCD." {
		t.Errorf("answer = %q", result.Answer)
	}

	if len(gate.requests) != 1 {
		t.Fatalf("gate requests = %+v, want one", gate.requests)
	}
	wantRequest := types.ToolApprovalRequest{
		CallID:    "call_1",
		Tool:      "docs__lookup",
		Arguments: json.RawMessage(`{"code":"ABCD"}`),
	}
	if gate.requests[0].CallID != wantRequest.CallID || gate.requests[0].Tool != wantRequest.Tool ||
		string(gate.requests[0].Arguments) != string(wantRequest.Arguments) {
		t.Errorf("gate request = %+v, want %+v", gate.requests[0], wantRequest)
	}
	if len(gate.waits) != 1 || gate.waits[0] != gate.approval.ID {
		t.Errorf("gate waits = %v, want %s", gate.waits, gate.approval.ID)
	}

	if len(events) != 4 {
		t.Fatalf("events = %+v, want tool_call, tool_approval, tool_approval_resolved, tool_result", events)
	}
	typesSeen := make([]types.AnswerEventType, len(events))
	for i, event := range events {
		typesSeen[i] = event.Type
	}
	want := []types.AnswerEventType{
		types.AnswerEventToolCall,
		types.AnswerEventToolApproval,
		types.AnswerEventToolApprovalResolved,
		types.AnswerEventToolResult,
	}
	if !slices.Equal(typesSeen, want) {
		t.Errorf("event types = %v, want %v", typesSeen, want)
	}
	approval := events[1].Data.(types.AnswerToolApprovalEvent)
	if approval.ApprovalID != gate.approval.ID || approval.Step != 1 || approval.CallID != "call_1" ||
		approval.Tool != "docs__lookup" || string(approval.Arguments) != `{"code":"ABCD"}` ||
		!approval.ExpiresAt.Equal(gate.approval.ExpiresAt) {
		t.Errorf("tool_approval = %+v, want the stored approval with its arguments and expiry", approval)
	}
	resolved := events[2].Data.(types.AnswerToolApprovalResolvedEvent)
	if resolved.ApprovalID != gate.approval.ID || resolved.CallID != "call_1" ||
		resolved.Status != types.ToolApprovalApproved {
		t.Errorf("tool_approval_resolved = %+v, want approved", resolved)
	}
	finished := events[3].Data.(types.AnswerToolResultEvent)
	if finished.Error != "" || len(finished.Sources) != 0 {
		t.Errorf("tool_result = %+v, want a successful call", finished)
	}
	if !strings.Contains(caller.messages[1][len(caller.messages[1])-1].Content, "found it") {
		t.Errorf("the model did not read the tool result: %+v", caller.messages[1])
	}
}

func TestARejectedToolCallBecomesTheToolErrorAndTheLoopContinues(t *testing.T) {
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "docs__lookup", `{"code":"ABCD"}`),
		reply("I could not look it up."),
	}}
	turn := begin(t, caller, NewRegistry(external), 8)

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), newApprovalGate(types.ToolApprovalRejected),
		func(event types.AgentEvent) { events = append(events, event) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(external.calls) != 0 {
		t.Errorf("tool calls = %d, want none after a rejection", len(external.calls))
	}
	if len(caller.messages) != 2 {
		t.Fatalf("chat calls = %d, want the tool step and the answer", len(caller.messages))
	}
	if got := caller.messages[1][len(caller.messages[1])-1].Content; got != toolApprovalRejectedMessage {
		t.Errorf("tool message = %q, want the rejection", got)
	}
	finished := events[len(events)-1].Data.(types.AnswerToolResultEvent)
	if finished.Error != toolApprovalRejectedMessage {
		t.Errorf("tool_result error = %q, want the rejection", finished.Error)
	}
	if resolved := events[len(events)-2].Data.(types.AnswerToolApprovalResolvedEvent); resolved.Status != types.ToolApprovalRejected {
		t.Errorf("tool_approval_resolved = %+v, want rejected", resolved)
	}
	if result.Answer != "I could not look it up." {
		t.Errorf("answer = %q, want the model's reply after the failed tool", result.Answer)
	}
}

func TestAnExpiredToolApprovalBecomesTheToolErrorAndTheLoopContinues(t *testing.T) {
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "docs__lookup", `{"code":"ABCD"}`),
		reply("The approval never came."),
	}}
	turn := begin(t, caller, NewRegistry(external), 8)

	var events []types.AgentEvent
	if _, err := turn.Run(context.Background(), newApprovalGate(types.ToolApprovalExpired),
		func(event types.AgentEvent) { events = append(events, event) }); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(external.calls) != 0 {
		t.Errorf("tool calls = %d, want none after an expiry", len(external.calls))
	}
	if got := caller.messages[1][len(caller.messages[1])-1].Content; got != toolApprovalExpiredMessage {
		t.Errorf("tool message = %q, want the expiry", got)
	}
	finished := events[len(events)-1].Data.(types.AnswerToolResultEvent)
	if finished.Error != toolApprovalExpiredMessage {
		t.Errorf("tool_result error = %q, want the expiry", finished.Error)
	}
}

func TestAnApprovalRequiredToolIsOnlyOfferedToAStreamedAnswer(t *testing.T) {
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	builtin := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{}}
	registry := NewRegistry(builtin, external)

	streamedCaller := &scriptedCaller{replies: []*types.ChatResponse{reply("streamed answer")}}
	streamed := begin(t, streamedCaller, registry, 8)
	if got := toolNames(streamedCaller.tools[0]); !slices.Equal(got, []string{"chunk_search", "docs__lookup"}) {
		t.Errorf("streamed tools = %v, want both tools", got)
	}
	if _, err := streamed.Run(context.Background(), nil, nil); err != nil {
		t.Fatalf("streamed Run: %v", err)
	}

	jsonCaller := &scriptedCaller{replies: []*types.ChatResponse{reply("json answer")}}
	jsonTurn := beginJSON(t, jsonCaller, registry, 8)
	if got := toolNames(jsonCaller.tools[0]); !slices.Equal(got, []string{"chunk_search"}) {
		t.Errorf("JSON tools = %v, want only the built-in tool", got)
	}
	if _, err := jsonTurn.Run(context.Background(), nil, nil); err != nil {
		t.Fatalf("JSON Run: %v", err)
	}
}

func TestAToolWithoutApprovalNeverTouchesTheGate(t *testing.T) {
	builtin := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{Text: "found"}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"thuế"}`),
		reply("found [1]"),
	}}
	turn := begin(t, caller, NewRegistry(builtin), 8)
	gate := newApprovalGate(types.ToolApprovalApproved)

	if _, err := turn.Run(context.Background(), gate, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(gate.requests) != 0 || len(gate.waits) != 0 {
		t.Errorf("gate calls = %d requests and %d waits, want none for a built-in tool",
			len(gate.requests), len(gate.waits))
	}
	if len(builtin.calls) != 1 {
		t.Errorf("tool calls = %d, want the built-in tool to run", len(builtin.calls))
	}
}

func TestAToolAllowedForTheConversationRunsWithoutApprovalEvents(t *testing.T) {
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "docs__lookup", `{"code":"ABCD"}`),
		reply("The code is ABCD."),
	}}
	turn := begin(t, caller, NewRegistry(external), 8)
	gate := &fakeGate{approval: nil}

	var events []types.AgentEvent
	if _, err := turn.Run(context.Background(), gate, func(event types.AgentEvent) {
		events = append(events, event)
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(external.calls) != 1 {
		t.Errorf("tool calls = %d, want the allowed tool to run at once", len(external.calls))
	}
	if len(events) != 2 || events[0].Type != types.AnswerEventToolCall || events[1].Type != types.AnswerEventToolResult {
		t.Errorf("events = %+v, want only the call and its result", events)
	}
}

func TestAnApprovalRequiredToolWithNoGateIsRefused(t *testing.T) {
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "docs__lookup", `{"code":"ABCD"}`),
		reply("I could not look it up."),
	}}
	turn := begin(t, caller, NewRegistry(external), 8)

	var events []types.AgentEvent
	if _, err := turn.Run(context.Background(), nil, func(event types.AgentEvent) {
		events = append(events, event)
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(external.calls) != 0 {
		t.Errorf("tool calls = %d, want a refused call never run", len(external.calls))
	}
	if got := caller.messages[1][len(caller.messages[1])-1].Content; got != toolApprovalUnavailableMessage {
		t.Errorf("tool message = %q, want the unavailable tool", got)
	}
	finished := events[len(events)-1].Data.(types.AnswerToolResultEvent)
	if finished.Error != toolApprovalUnavailableMessage {
		t.Errorf("tool_result error = %q, want the unavailable tool", finished.Error)
	}
}

func TestAnApprovalRequestFailureEndsTheAnswer(t *testing.T) {
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "docs__lookup", `{"code":"ABCD"}`),
		reply("unreachable"),
	}}
	turn := begin(t, caller, NewRegistry(external), 8)
	gate := newApprovalGate(types.ToolApprovalApproved)
	gate.requestErr = context.DeadlineExceeded

	if _, err := turn.Run(context.Background(), gate, nil); err == nil ||
		!strings.Contains(err.Error(), "request tool approval") {
		t.Fatalf("Run = %v, want the failed approval request", err)
	}
	if len(external.calls) != 0 || len(caller.messages) != 1 {
		t.Errorf("tool calls = %d, chat calls = %d; want the answer to stop before the tool",
			len(external.calls), len(caller.messages))
	}
}
