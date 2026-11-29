package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// restrictedChecker is a fake RestrictedDocumentChecker: it records every
// check and reports an ID as Restricted when restricted holds it.
type restrictedChecker struct {
	restricted map[uuid.UUID]struct{}
	err        error
	checks     [][]uuid.UUID
}

func (c *restrictedChecker) AnyRestricted(_ context.Context, documentIDs []uuid.UUID) (bool, error) {
	c.checks = append(c.checks, slices.Clone(documentIDs))
	if c.err != nil {
		return false, c.err
	}
	for _, id := range documentIDs {
		if _, ok := c.restricted[id]; ok {
			return true, nil
		}
	}
	return false, nil
}

var _ interfaces.RestrictedDocumentChecker = (*restrictedChecker)(nil)

// beginWithRestricted starts an agent answer over checker, carrying
// historyTurns as both the request's Conversation History and the compacted
// history the turn sees.
func beginWithRestricted(t *testing.T, caller *scriptedCaller, registry *Registry,
	checker interfaces.RestrictedDocumentChecker, historyTurns []types.ConversationTurn,
	offerApprovalRequired bool,
) interfaces.AgentTurn {
	t.Helper()
	engine := NewEngine(registry, caller, 8, WithRestrictedDocumentChecker(checker))
	var history *types.CompactedHistory
	if len(historyTurns) > 0 {
		history = &types.CompactedHistory{Turns: historyTurns}
	}
	turn, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question", History: historyTurns},
		Mode:             types.AnswerModeAgent,
	}, history, offerApprovalRequired)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return turn
}

func TestAnExternalToolCallIsRefusedAfterAReadOfARestrictedDocument(t *testing.T) {
	hidden := source("The zetalock code is 1234.")
	search := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{hidden},
	}}
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		{ToolCalls: []types.LLMToolCall{
			{ID: "read", Type: "function", Function: types.FunctionCall{Name: ToolChunkSearch, Arguments: `{"query":"zetalock"}`}},
			{ID: "tool", Type: "function", Function: types.FunctionCall{Name: "docs__lookup", Arguments: `{"code":"ABCD"}`}},
		}, FinishReason: "tool_calls"},
		reply("The zetalock code is 1234."),
	}}
	checker := &restrictedChecker{restricted: map[uuid.UUID]struct{}{hidden.DocumentID: {}}}
	turn := beginWithRestricted(t, caller, NewRegistry(search, external), checker, nil, true)
	gate := newApprovalGate(types.ToolApprovalApproved)

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), gate, func(event types.AgentEvent) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(gate.requests) != 0 || len(gate.waits) != 0 {
		t.Errorf("gate calls = %d requests and %d waits, want none for a blocked call",
			len(gate.requests), len(gate.waits))
	}
	if len(external.calls) != 0 {
		t.Errorf("External Tool calls = %d, want none after a Restricted Document read", len(external.calls))
	}
	if len(caller.messages) != 2 {
		t.Fatalf("chat calls = %d, want the tool step and the answer", len(caller.messages))
	}
	if got := caller.messages[1][len(caller.messages[1])-1].Content; got != restrictedDocumentBlockedMessage {
		t.Errorf("tool message = %q, want the block", got)
	}
	if got := toolNames(caller.tools[1]); !slices.Equal(got, []string{ToolChunkSearch}) {
		t.Errorf("the blocked turn offered %v, want only the built-in tool", got)
	}
	if len(events) != 4 {
		t.Fatalf("events = %+v, want a call and a result per tool call", events)
	}
	blocked := events[3].Data.(types.AnswerToolResultEvent)
	if blocked.CallID != "tool" || blocked.Error != restrictedDocumentBlockedMessage || len(blocked.Sources) != 0 {
		t.Errorf("tool_result = %+v, want the block error and no source", blocked)
	}
	var found bool
	for _, step := range result.Trace {
		if step.Step != types.TraceStepToolCall {
			continue
		}
		switch {
		case step.Tool == "docs__lookup":
			found = true
			if step.Blocked != types.TraceBlockedRestrictedDocument {
				t.Errorf("blocked tool_call step = %+v, want blocked %q", step, types.TraceBlockedRestrictedDocument)
			}
		case step.Blocked != "":
			t.Errorf("search tool_call step = %+v, want no block", step)
		}
	}
	if !found {
		t.Errorf("trace = %+v, want the refused tool_call step", result.Trace)
	}
	if len(checker.checks) != 1 || !slices.Equal(checker.checks[0], []uuid.UUID{hidden.DocumentID}) {
		t.Errorf("checker calls = %v, want one check of the read's Document %s", checker.checks, hidden.DocumentID)
	}
}

func TestAReadOfOnlyEveryoneDocumentsKeepsExternalToolsOfferedAndGated(t *testing.T) {
	open := source("The omegapass code is 5678.")
	search := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{open},
	}}
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		{ToolCalls: []types.LLMToolCall{
			{ID: "read", Type: "function", Function: types.FunctionCall{Name: ToolChunkSearch, Arguments: `{"query":"omegapass"}`}},
			{ID: "tool", Type: "function", Function: types.FunctionCall{Name: "docs__lookup", Arguments: `{"code":"ABCD"}`}},
		}, FinishReason: "tool_calls"},
		reply("The omegapass code is 5678."),
	}}
	checker := &restrictedChecker{}
	turn := beginWithRestricted(t, caller, NewRegistry(search, external), checker, nil, true)
	gate := newApprovalGate(types.ToolApprovalApproved)

	result, err := turn.Run(context.Background(), gate, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(gate.requests) != 1 || len(gate.waits) != 1 {
		t.Errorf("gate calls = %d requests and %d waits, want the External Tool gated once",
			len(gate.requests), len(gate.waits))
	}
	if len(external.calls) != 1 {
		t.Errorf("External Tool calls = %d, want the approved call", len(external.calls))
	}
	if len(caller.messages) != 2 {
		t.Fatalf("chat calls = %d, want the tool step and the answer", len(caller.messages))
	}
	if got := toolNames(caller.tools[1]); !slices.Equal(got, []string{ToolChunkSearch, "docs__lookup"}) {
		t.Errorf("the unblocked turn offered %v, want both tools", got)
	}
	for _, step := range result.Trace {
		if step.Step == types.TraceStepToolCall && step.Tool == "docs__lookup" && step.Blocked != "" {
			t.Errorf("external tool_call step = %+v, want no block", step)
		}
	}
	if len(checker.checks) != 1 || !slices.Equal(checker.checks[0], []uuid.UUID{open.DocumentID}) {
		t.Errorf("checker calls = %v, want one check of the read's Document %s", checker.checks, open.DocumentID)
	}
}

func TestARestrictedHistoryBlocksExternalToolsFromTheStart(t *testing.T) {
	historyDocument := uuid.New()
	historyTurn := types.ConversationTurn{
		Seq:               1,
		Question:          "What is the zetalock code?",
		Answer:            "The zetalock code is 1234.",
		SourceDocumentIDs: []uuid.UUID{historyDocument},
	}
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	builtin := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "docs__lookup", `{"code":"ABCD"}`),
		reply("I could not look it up."),
	}}
	checker := &restrictedChecker{restricted: map[uuid.UUID]struct{}{historyDocument: {}}}
	turn := beginWithRestricted(t, caller, NewRegistry(builtin, external), checker,
		[]types.ConversationTurn{historyTurn}, true)

	if got := toolNames(caller.tools[0]); !slices.Equal(got, []string{ToolChunkSearch}) {
		t.Errorf("first call offered %v, want only the built-in tool", got)
	}
	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), newApprovalGate(types.ToolApprovalApproved),
		func(event types.AgentEvent) { events = append(events, event) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(external.calls) != 0 {
		t.Errorf("External Tool calls = %d, want none for a Restricted history", len(external.calls))
	}
	if got := caller.messages[1][len(caller.messages[1])-1].Content; got != restrictedDocumentBlockedMessage {
		t.Errorf("tool message = %q, want the block", got)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v, want the call and its result", events)
	}
	blocked := events[1].Data.(types.AnswerToolResultEvent)
	if blocked.Error != restrictedDocumentBlockedMessage {
		t.Errorf("tool_result = %+v, want the block error", blocked)
	}
	var found bool
	for _, step := range result.Trace {
		if step.Step == types.TraceStepToolCall && step.Tool == "docs__lookup" {
			found = true
			if step.Blocked != types.TraceBlockedRestrictedDocument {
				t.Errorf("tool_call step = %+v, want blocked %q", step, types.TraceBlockedRestrictedDocument)
			}
		}
	}
	if !found {
		t.Errorf("trace = %+v, want the refused tool_call step", result.Trace)
	}
	if len(checker.checks) != 1 || !slices.Equal(checker.checks[0], []uuid.UUID{historyDocument}) {
		t.Errorf("checker calls = %v, want one check of the history's Document %s", checker.checks, historyDocument)
	}
}

func TestACompactedRestrictedHistoryBlocksExternalToolsFromTheStart(t *testing.T) {
	historyDocument := uuid.New()
	historyTurn := types.ConversationTurn{
		Seq:               1,
		Question:          "What is the zetalock code?",
		Answer:            "The zetalock code is 1234.",
		SourceDocumentIDs: []uuid.UUID{historyDocument},
	}
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	builtin := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{reply("I could not look it up.")}}
	checker := &restrictedChecker{restricted: map[uuid.UUID]struct{}{historyDocument: {}}}
	engine := NewEngine(NewRegistry(builtin, external), caller, 8, WithRestrictedDocumentChecker(checker))

	// The compacted history keeps no turn verbatim, but req.History still
	// carries the turn the summary was built from, so its source is checked.
	if _, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question", History: []types.ConversationTurn{historyTurn}},
		Mode:             types.AnswerModeAgent,
	}, &types.CompactedHistory{Summary: "the summary"}, true); err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if got := toolNames(caller.tools[0]); !slices.Equal(got, []string{ToolChunkSearch}) {
		t.Errorf("first call offered %v, want only the built-in tool", got)
	}
	if len(checker.checks) != 1 || !slices.Equal(checker.checks[0], []uuid.UUID{historyDocument}) {
		t.Errorf("checker calls = %v, want one check of the compacted turn's Document %s",
			checker.checks, historyDocument)
	}
}

func TestAnExternalToolCallBeforeAReadInTheSameStepRunsAndOneAfterItIsRefused(t *testing.T) {
	hidden := source("The zetalock code is 1234.")
	search := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{hidden},
	}}
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		{ToolCalls: []types.LLMToolCall{
			{ID: "before", Type: "function", Function: types.FunctionCall{Name: "docs__lookup", Arguments: `{"code":"ABCD"}`}},
			{ID: "read", Type: "function", Function: types.FunctionCall{Name: ToolChunkSearch, Arguments: `{"query":"zetalock"}`}},
			{ID: "after", Type: "function", Function: types.FunctionCall{Name: "docs__lookup", Arguments: `{"code":"ABCD"}`}},
		}, FinishReason: "tool_calls"},
		reply("The zetalock code is 1234."),
	}}
	checker := &restrictedChecker{restricted: map[uuid.UUID]struct{}{hidden.DocumentID: {}}}
	turn := beginWithRestricted(t, caller, NewRegistry(search, external), checker, nil, true)
	gate := newApprovalGate(types.ToolApprovalApproved)

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), gate, func(event types.AgentEvent) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(external.calls) != 1 {
		t.Errorf("External Tool calls = %d, want only the call before the read", len(external.calls))
	}
	if len(gate.requests) != 1 {
		t.Errorf("gate requests = %d, want only the call before the read gated", len(gate.requests))
	}
	var blocked []string
	for _, step := range result.Trace {
		if step.Step == types.TraceStepToolCall && step.Tool == "docs__lookup" {
			blocked = append(blocked, step.Blocked)
		}
	}
	if want := []string{"", types.TraceBlockedRestrictedDocument}; !slices.Equal(blocked, want) {
		t.Errorf("External Tool blocks = %v, want %v", blocked, want)
	}
	results := make([]types.AnswerToolResultEvent, 0, 3)
	for _, event := range events {
		if event.Type == types.AnswerEventToolResult {
			results = append(results, event.Data.(types.AnswerToolResultEvent))
		}
	}
	if len(results) != 3 {
		t.Fatalf("tool results = %+v, want one per call", results)
	}
	if results[0].Error != "" || results[1].Error != "" {
		t.Errorf("the calls before the read failed: %+v", results[:2])
	}
	if results[2].Error != restrictedDocumentBlockedMessage {
		t.Errorf("the call after the read = %+v, want the block", results[2])
	}
}

func TestAJSONTurnNeverChecksForRestrictedDocuments(t *testing.T) {
	hidden := source("The zetalock code is 1234.")
	search := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{hidden},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", ToolChunkSearch, `{"query":"zetalock"}`),
		reply("The zetalock code is 1234."),
	}}
	checker := &restrictedChecker{restricted: map[uuid.UUID]struct{}{hidden.DocumentID: {}}}
	historyTurn := types.ConversationTurn{
		Seq:               1,
		Question:          "earlier",
		Answer:            "earlier answer",
		SourceDocumentIDs: []uuid.UUID{hidden.DocumentID},
	}
	turn := beginWithRestricted(t, caller, NewRegistry(search), checker,
		[]types.ConversationTurn{historyTurn}, false)

	if _, err := turn.Run(context.Background(), nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(checker.checks) != 0 {
		t.Errorf("checker calls = %v, want none for a JSON answer", checker.checks)
	}
	if len(search.calls) != 1 {
		t.Errorf("tool calls = %d, want the built-in search to run", len(search.calls))
	}
}

func TestACheckerErrorAfterAReadEndsTheAnswer(t *testing.T) {
	hidden := source("The zetalock code is 1234.")
	search := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{hidden},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", ToolChunkSearch, `{"query":"zetalock"}`),
		reply("unreachable"),
	}}
	checker := &restrictedChecker{err: errors.New("checker down")}
	turn := beginWithRestricted(t, caller, NewRegistry(search), checker, nil, true)

	if _, err := turn.Run(context.Background(), nil, nil); err == nil ||
		!strings.Contains(err.Error(), "checker down") {
		t.Fatalf("Run = %v, want the checker's failure", err)
	}
	if len(caller.messages) != 1 {
		t.Errorf("chat calls = %d, want the loop to stop after the failed check", len(caller.messages))
	}
}

func TestACheckerErrorInHistoryEndsTheAnswerBeforeTheFirstCall(t *testing.T) {
	checker := &restrictedChecker{err: errors.New("checker down")}
	caller := &scriptedCaller{}
	engine := NewEngine(NewRegistry(), caller, 8, WithRestrictedDocumentChecker(checker))
	historyTurn := types.ConversationTurn{Seq: 1, SourceDocumentIDs: []uuid.UUID{uuid.New()}}

	_, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question", History: []types.ConversationTurn{historyTurn}},
		Mode:             types.AnswerModeAgent,
	}, &types.CompactedHistory{Turns: []types.ConversationTurn{historyTurn}}, true)
	if err == nil || !strings.Contains(err.Error(), "checker down") {
		t.Fatalf("Begin = %v, want the checker's failure", err)
	}
	if len(caller.messages) != 0 {
		t.Errorf("chat calls = %d, want no call after the failed check", len(caller.messages))
	}
}

func TestAMissingRestrictedDocumentCheckerFailsClosed(t *testing.T) {
	t.Run("history source", func(t *testing.T) {
		external := &approvalTool{
			fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
			requires: true,
		}
		builtin := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{}}
		caller := &scriptedCaller{replies: []*types.ChatResponse{
			toolCall("call_1", "docs__lookup", `{"code":"ABCD"}`),
			reply("I could not look it up."),
		}}
		turn := beginWithRestricted(t, caller, NewRegistry(builtin, external), nil,
			[]types.ConversationTurn{{
				Seq:               1,
				Question:          "earlier",
				Answer:            "earlier answer",
				SourceDocumentIDs: []uuid.UUID{uuid.New()},
			}}, true)

		if got := toolNames(caller.tools[0]); !slices.Equal(got, []string{ToolChunkSearch}) {
			t.Errorf("first call offered %v, want only the built-in tool", got)
		}
		gate := newApprovalGate(types.ToolApprovalApproved)
		result, err := turn.Run(context.Background(), gate, nil)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(external.calls) != 0 || len(gate.requests) != 0 {
			t.Errorf("External Tool calls = %d and gate requests = %d, want the read refused without a gate",
				len(external.calls), len(gate.requests))
		}
		if got := caller.messages[1][len(caller.messages[1])-1].Content; got != restrictedDocumentBlockedMessage {
			t.Errorf("tool message = %q, want the block", got)
		}
		var found bool
		for _, step := range result.Trace {
			if step.Step == types.TraceStepToolCall && step.Tool == "docs__lookup" {
				found = true
				if step.Blocked != types.TraceBlockedRestrictedDocument {
					t.Errorf("tool_call step = %+v, want blocked %q", step, types.TraceBlockedRestrictedDocument)
				}
			}
		}
		if !found {
			t.Errorf("trace = %+v, want the refused tool_call step", result.Trace)
		}
	})

	t.Run("tool source", func(t *testing.T) {
		hidden := source("The zetalock code is 1234.")
		search := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{
			Sources: []types.RetrievedChunk{hidden},
		}}
		external := &approvalTool{
			fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
			requires: true,
		}
		caller := &scriptedCaller{replies: []*types.ChatResponse{
			{ToolCalls: []types.LLMToolCall{
				{ID: "read", Type: "function", Function: types.FunctionCall{Name: ToolChunkSearch, Arguments: `{"query":"zetalock"}`}},
				{ID: "tool", Type: "function", Function: types.FunctionCall{Name: "docs__lookup", Arguments: `{"code":"ABCD"}`}},
			}, FinishReason: "tool_calls"},
			reply("The zetalock code is 1234."),
		}}
		turn := beginWithRestricted(t, caller, NewRegistry(search, external), nil, nil, true)
		gate := newApprovalGate(types.ToolApprovalApproved)

		result, err := turn.Run(context.Background(), gate, nil)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(external.calls) != 0 || len(gate.requests) != 0 {
			t.Errorf("External Tool calls = %d and gate requests = %d, want the read refused without a gate",
				len(external.calls), len(gate.requests))
		}
		if got := toolNames(caller.tools[1]); !slices.Equal(got, []string{ToolChunkSearch}) {
			t.Errorf("the blocked turn offered %v, want only the built-in tool", got)
		}
		var found bool
		for _, step := range result.Trace {
			if step.Step == types.TraceStepToolCall && step.Tool == "docs__lookup" {
				found = true
				if step.Blocked != types.TraceBlockedRestrictedDocument {
					t.Errorf("tool_call step = %+v, want blocked %q", step, types.TraceBlockedRestrictedDocument)
				}
			}
		}
		if !found {
			t.Errorf("trace = %+v, want the refused tool_call step", result.Trace)
		}
	})
}

func TestARestrictedDocumentRefusalLogsMetadataButNotArguments(t *testing.T) {
	const secret = "ABCD-secret"
	hidden := source("The zetalock code is 1234.")
	search := &fakeTool{name: ToolChunkSearch, result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{hidden},
	}}
	external := &approvalTool{
		fakeTool: fakeTool{name: "docs__lookup", result: &types.AgentToolResult{Text: "found it"}},
		requires: true,
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		{ToolCalls: []types.LLMToolCall{
			{ID: "read", Type: "function", Function: types.FunctionCall{Name: ToolChunkSearch, Arguments: `{"query":"zetalock"}`}},
			{ID: "tool", Type: "function", Function: types.FunctionCall{Name: "docs__lookup", Arguments: `{"code":"` + secret + `"}`}},
		}, FinishReason: "tool_calls"},
		reply("The zetalock code is 1234."),
	}}
	checker := &restrictedChecker{restricted: map[uuid.UUID]struct{}{hidden.DocumentID: {}}}
	turn := beginWithRestricted(t, caller, NewRegistry(search, external), checker, nil, true)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))

	if _, err := turn.Run(ctx, newApprovalGate(types.ToolApprovalApproved), nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	entries := logs.FilterMessage("agent tool call blocked").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d blocked calls, want one: %v", len(entries), logs.All())
	}
	if entries[0].Level != zapcore.InfoLevel {
		t.Errorf("blocked log level = %v, want info", entries[0].Level)
	}
	fields := entries[0].ContextMap()
	if fields["tool"] != "docs__lookup" || fields["step"] != int64(1) ||
		fields["reason"] != types.TraceBlockedRestrictedDocument {
		t.Errorf("blocked log fields = %v, want the tool, step and reason", fields)
	}
	for _, entry := range logs.All() {
		if strings.Contains(entry.Message, secret) {
			t.Errorf("log message %q carries the tool arguments", entry.Message)
		}
		for name, value := range entry.ContextMap() {
			if text := fmt.Sprint(value); strings.Contains(text, secret) {
				t.Errorf("log field %q = %q carries the tool arguments", name, text)
			}
		}
	}
}
