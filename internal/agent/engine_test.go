package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// scriptedCaller answers one scripted chat reply per call and records what it
// was sent, so the engine tests never need a model client.
type scriptedCaller struct {
	replies  []*types.ChatResponse
	errs     []error
	messages [][]types.ChatMessage
	tools    [][]types.ToolDefinition
}

func (c *scriptedCaller) GenerateWithTools(_ context.Context, messages []types.ChatMessage,
	tools []types.ToolDefinition,
) (*types.ChatResponse, error) {
	c.messages = append(c.messages, slices.Clone(messages))
	c.tools = append(c.tools, slices.Clone(tools))
	if len(c.errs) > 0 {
		err := c.errs[0]
		c.errs = c.errs[1:]
		if err != nil {
			return nil, err
		}
	}
	if len(c.replies) == 0 {
		return nil, errors.New("scriptedCaller: no reply left")
	}
	reply := c.replies[0]
	c.replies = c.replies[1:]
	return reply, nil
}

func (c *scriptedCaller) GetModelName() string { return "test-chat" }

// fakeTool is a tool with a fixed result or error, recording each call.
type fakeTool struct {
	name   string
	result *types.AgentToolResult
	err    error
	calls  []types.AgentToolCall
}

func (t *fakeTool) Name() string                { return t.name }
func (t *fakeTool) Description() string         { return "fake " + t.name }
func (t *fakeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }

func (t *fakeTool) Call(_ context.Context, call types.AgentToolCall) (*types.AgentToolResult, error) {
	t.calls = append(t.calls, call)
	return t.result, t.err
}

// toolCall is one scripted tool call reply.
func toolCall(id, name, arguments string) *types.ChatResponse {
	return &types.ChatResponse{
		ToolCalls: []types.LLMToolCall{{
			ID: id, Type: "function",
			Function: types.FunctionCall{Name: name, Arguments: arguments},
		}},
		FinishReason: "tool_calls",
	}
}

// reply is one scripted final answer.
func reply(content string) *types.ChatResponse {
	return &types.ChatResponse{Content: content, FinishReason: "stop"}
}

// source is one RetrievedChunk of a fake tool result, numbered by the loop.
func source(content string) types.RetrievedChunk {
	return types.RetrievedChunk{
		ChunkID:    uuid.New(),
		DocumentID: uuid.New(),
		Seq:        0,
		Content:    content,
	}
}

// begin starts a streamed agent answer over the scripted caller and returns
// its run.
func begin(t *testing.T, caller *scriptedCaller, registry *Registry, maxSteps int) interfaces.AgentTurn {
	t.Helper()
	return beginWithHistory(t, caller, registry, maxSteps, nil)
}

// beginJSON starts the Agent Answer of a JSON request, which offers no tool
// that needs a Tool Approval.
func beginJSON(t *testing.T, caller *scriptedCaller, registry *Registry, maxSteps int) interfaces.AgentTurn {
	t.Helper()
	return beginWithOffer(t, caller, registry, maxSteps, nil, false)
}

// beginWithHistory starts a streamed agent answer carrying history, when
// non-nil.
func beginWithHistory(t *testing.T, caller *scriptedCaller, registry *Registry, maxSteps int,
	history *types.CompactedHistory,
) interfaces.AgentTurn {
	t.Helper()
	return beginWithOffer(t, caller, registry, maxSteps, history, true)
}

// beginWithOffer starts an agent answer, offering approval-required tools when
// offerApprovalRequired is set.
func beginWithOffer(t *testing.T, caller *scriptedCaller, registry *Registry, maxSteps int,
	history *types.CompactedHistory, offerApprovalRequired bool,
) interfaces.AgentTurn {
	t.Helper()
	engine := NewEngine(registry, caller, maxSteps)
	turn, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "Thuế TNCN là gì?"},
		Mode:             types.AnswerModeAgent,
	}, history, offerApprovalRequired)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return turn
}

func TestAgentAnswersATwoStepQuestion(t *testing.T) {
	first, second := source("Điều 1. Thuế TNCN."), source("Điều 2. Giảm trừ.")
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{first},
		Usage:   types.TokenUsage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5},
	}}
	read := &fakeTool{name: "document_read", result: &types.AgentToolResult{
		Text:    "Điều 2",
		Sources: []types.RetrievedChunk{second, first},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"thuế TNCN"}`),
		toolCall("call_2", "document_read", `{"document_id":"`+second.DocumentID.String()+`"}`),
		reply("Thuế TNCN là thuế thu nhập cá nhân [1]. Mức giảm trừ là mười một triệu [2]."),
	}}
	turn := begin(t, caller, NewRegistry(search, read), 8)

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), nil, func(event types.AgentEvent) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(caller.messages) != 3 {
		t.Fatalf("chat calls = %d, want the two tool steps and the answer", len(caller.messages))
	}
	// The first call carries the system prompt, the question and the tools.
	if got := caller.messages[0]; len(got) != 2 || got[0].Role != types.ChatRoleSystem ||
		got[1].Role != types.ChatRoleUser || !strings.Contains(got[1].Content, "Thuế TNCN là gì?") {
		t.Errorf("first call messages = %+v, want the system prompt and the question", got)
	}
	if got := toolNames(caller.tools[0]); !slices.Equal(got, []string{"chunk_search", "document_read"}) {
		t.Errorf("first call tools = %v, want both registry tools", got)
	}
	// The second call carries the assistant's tool call and its numbered
	// result, so the model can name the source it found.
	if got := caller.messages[1]; len(got) != 4 ||
		got[2].Role != types.ChatRoleAssistant || len(got[2].ToolCalls) != 1 ||
		got[2].ToolCalls[0].ID != "call_1" ||
		got[3].Role != types.ChatRoleTool || got[3].ToolCallID != "call_1" ||
		!strings.Contains(got[3].Content, "[1]") || !strings.Contains(got[3].Content, first.Content) {
		t.Errorf("second call messages = %+v, want the tool call and its numbered result", got)
	}
	// A Chunk returned again keeps its number, and the new one gets the next.
	if got := caller.messages[2][len(caller.messages[2])-1]; got.Role != types.ChatRoleTool ||
		!strings.Contains(got.Content, "[1]") || !strings.Contains(got.Content, "[2]") {
		t.Errorf("third call's last message = %+v, want both markers", got)
	}
	if len(search.calls) != 1 || len(read.calls) != 1 {
		t.Errorf("tool calls = %d search and %d read, want one each", len(search.calls), len(read.calls))
	}
	if got := search.calls[0].Arguments; string(got) != `{"query":"thuế TNCN"}` {
		t.Errorf("chunk_search arguments = %s, want the model's JSON", got)
	}

	if result.Answer != "Thuế TNCN là thuế thu nhập cá nhân [1]. Mức giảm trừ là mười một triệu [2]." {
		t.Errorf("answer = %q", result.Answer)
	}
	if result.FinishReason != "stop" {
		t.Errorf("finish_reason = %q, want the model's own", result.FinishReason)
	}
	if len(result.Sources) != 2 || result.Sources[0].ChunkID != first.ChunkID || result.Sources[1].ChunkID != second.ChunkID {
		t.Errorf("sources = %+v, want the two Chunks in first-appearance order", result.Sources)
	}
	if want := (types.TokenUsage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}); result.Usage != want {
		t.Errorf("usage = %+v, want the tool retrieval's %+v", result.Usage, want)
	}

	if len(events) != 4 {
		t.Fatalf("events = %d, want a call and a result per tool call: %+v", len(events), events)
	}
	start := events[0].Data.(types.AnswerToolCallEvent)
	if events[0].Type != types.AnswerEventToolCall || start.Step != 1 || start.CallID != "call_1" ||
		start.Tool != "chunk_search" || string(start.Arguments) != `{"query":"thuế TNCN"}` {
		t.Errorf("event 0 = %+v %+v, want chunk_search's call", events[0].Type, start)
	}
	firstResult := events[1].Data.(types.AnswerToolResultEvent)
	if events[1].Type != types.AnswerEventToolResult || firstResult.CallID != "call_1" ||
		len(firstResult.Sources) != 1 || firstResult.Sources[0].Marker != 1 ||
		firstResult.Sources[0].ChunkID != first.ChunkID || firstResult.Error != "" {
		t.Errorf("event 1 = %+v %+v, want source 1 of chunk_search", events[1].Type, firstResult)
	}
	secondCall := events[2].Data.(types.AnswerToolCallEvent)
	if secondCall.Step != 2 || secondCall.Tool != "document_read" {
		t.Errorf("event 2 = %+v, want document_read on step 2", secondCall)
	}
	secondResult := events[3].Data.(types.AnswerToolResultEvent)
	if secondResult.CallID != "call_2" || len(secondResult.Sources) != 2 ||
		secondResult.Sources[0].Marker != 2 || secondResult.Sources[1].Marker != 1 {
		t.Errorf("event 3 = %+v, want markers 2 then 1", secondResult)
	}

	// The trace interleaves each chat call with the tool calls it asked for.
	var steps []string
	for _, step := range result.Trace {
		steps = append(steps, step.Step)
		if step.Step == types.TraceStepAgentStep && (step.Model != "test-chat" || step.DurationMS < 0) {
			t.Errorf("agent_step = %+v, want the chat model and a duration", step)
		}
		if step.Step == types.TraceStepToolCall && step.Tool == "" {
			t.Errorf("tool_call step = %+v, want the tool name", step)
		}
	}
	want := []string{"agent_step", "tool_call", "agent_step", "tool_call", "agent_step"}
	if !slices.Equal(steps, want) {
		t.Errorf("trace steps = %v, want %v", steps, want)
	}
}

func TestAgentCarriesThePreparedConversationHistory(t *testing.T) {
	compactionUsage := types.TokenUsage{PromptTokens: 7, CompletionTokens: 3, TotalTokens: 10}
	replyUsage := types.TokenUsage{PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7}
	longAnswer := strings.Repeat("a", types.ConversationAnswerMaxRunes+50) + " [2]"
	compactedTurns := 1
	history := &types.CompactedHistory{
		Turns: []types.ConversationTurn{
			{Seq: 1, Question: "What is TNCN?", Answer: "A personal income tax [1]."},
			{Seq: 2, Question: "And 2024?", Answer: longAnswer},
		},
		Summary: "Earlier talk about tax.",
		Step: types.TraceStep{
			Step:           types.TraceStepCompactHistory,
			Model:          "test-chat",
			Summary:        "Earlier talk about tax.",
			CompactedTurns: &compactedTurns,
			Usage:          &compactionUsage,
		},
	}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		{Content: "Answer [1].", FinishReason: "stop", Usage: replyUsage},
	}}
	turn := beginWithHistory(t, caller, NewRegistry(), 8, history)

	result, err := turn.Run(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	messages := caller.messages[0]
	if len(messages) != 6 {
		t.Fatalf("first call messages = %+v, want the system message, two history pairs and the question", messages)
	}
	system, _ := prompts.MustRender(promptAgent, map[string]any{
		"summary": "",
		"query":   "Thuế TNCN là gì?",
	})
	if got := messages[0]; got.Role != types.ChatRoleSystem ||
		!strings.HasPrefix(got.Content, system) ||
		!strings.Contains(got.Content, "\n\nSummary of the earlier conversation: Earlier talk about tax.") {
		t.Errorf("system message = %q, want the prompt with the summary appended", got.Content)
	}
	if got := messages[1]; got.Role != types.ChatRoleUser || got.Content != "What is TNCN?" {
		t.Errorf("history question 1 = %+v, want the first question", got)
	}
	if got := messages[2]; got.Role != types.ChatRoleAssistant || got.Content != "A personal income tax." {
		t.Errorf("history answer 1 = %+v, want the marker stripped", got)
	}
	if got := messages[3]; got.Role != types.ChatRoleUser || got.Content != "And 2024?" {
		t.Errorf("history question 2 = %+v, want the second question", got)
	}
	if got := messages[4]; got.Role != types.ChatRoleAssistant ||
		strings.Contains(got.Content, "[2]") ||
		len([]rune(got.Content)) != types.ConversationAnswerMaxRunes+1 ||
		!strings.HasSuffix(got.Content, "…") {
		t.Errorf("history answer 2 = %d runes, want it cut to %d with an ellipsis and no marker",
			len([]rune(got.Content)), types.ConversationAnswerMaxRunes)
	}
	if got := messages[5]; got.Role != types.ChatRoleUser || got.Content != "Thuế TNCN là gì?" {
		t.Errorf("last message = %+v, want the current question", got)
	}

	if len(result.Trace) != 2 || result.Trace[0].Step != types.TraceStepCompactHistory ||
		result.Trace[0].Technique != "" ||
		result.Trace[0].Usage == nil || *result.Trace[0].Usage != compactionUsage ||
		result.Trace[1].Step != types.TraceStepAgentStep {
		t.Errorf("trace = %+v, want the techniqueless compaction step with its usage before the agent step",
			result.Trace)
	}
	if want := compactionUsage.Add(replyUsage); result.Usage != want {
		t.Errorf("usage = %+v, want the compaction and first chat call summed to %+v", result.Usage, want)
	}
}

func TestAgentHistoryStripsOnlyTheCitationFormThePromptsProduce(t *testing.T) {
	history := &types.CompactedHistory{Turns: []types.ConversationTurn{{
		Seq: 1, Question: "Which year?",
		Answer: "Keep [2024] and [1, 3]; drop [1] and [2][3].",
	}}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{{Content: "Answer.", FinishReason: "stop"}}}
	turn := beginWithHistory(t, caller, NewRegistry(), 8, history)

	if _, err := turn.Run(context.Background(), nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	messages := caller.messages[0]
	if len(messages) != 4 {
		t.Fatalf("first call messages = %+v, want the system, history pair and question", messages)
	}
	const want = "Keep [2024] and [1, 3]; drop and."
	if got := messages[2].Content; got != want {
		t.Errorf("history answer = %q, want %q", got, want)
	}
}

func TestAgentPassesAnExternalToolResultOnWithoutSources(t *testing.T) {
	const wrapped = "<untrusted_external_tool_result server=\"fetch\" tool=\"fetch\">\n" +
		"The page says hello.\n</untrusted_external_tool_result>"
	external := &fakeTool{name: "fetch__fetch", result: &types.AgentToolResult{Text: wrapped}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "fetch__fetch", `{"url":"https://example.com"}`),
		reply("The page says hello."),
	}}
	turn := begin(t, caller, NewRegistry(external), 8)

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), nil, func(event types.AgentEvent) { events = append(events, event) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(caller.messages) != 2 {
		t.Fatalf("chat calls = %d, want the tool step and the answer", len(caller.messages))
	}
	toolMessage := caller.messages[1][len(caller.messages[1])-1]
	if toolMessage.Role != types.ChatRoleTool || toolMessage.ToolCallID != "call_1" ||
		toolMessage.Content != wrapped {
		t.Errorf("tool message = %+v, want the wrapped text intact", toolMessage)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want the call and its result", len(events))
	}
	if got := events[1].Data.(types.AnswerToolResultEvent); len(got.Sources) != 0 || got.Error != "" {
		t.Errorf("tool_result = %+v, want no sources and no error", got)
	}
	if len(result.Sources) != 0 {
		t.Errorf("sources = %+v, want none from an External Tool", result.Sources)
	}
}

func TestAgentRunsEveryToolCallOfOneStepInOrder(t *testing.T) {
	one, two := source("one"), source("two")
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{one},
	}}
	second := &fakeTool{name: "document_read", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{two},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		{ToolCalls: []types.LLMToolCall{
			{ID: "a", Type: "function", Function: types.FunctionCall{Name: "chunk_search", Arguments: `{"query":"one"}`}},
			{ID: "b", Type: "function", Function: types.FunctionCall{Name: "document_read", Arguments: `{"document_id":"x"}`}},
		}, FinishReason: "tool_calls"},
		reply("done [1][2]"),
	}}
	turn := begin(t, caller, NewRegistry(search, second), 8)

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), nil, func(event types.AgentEvent) { events = append(events, event) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(events) != 4 {
		t.Fatalf("events = %d, want two calls and two results", len(events))
	}
	for i, want := range []struct {
		callID string
		marker int
	}{{"a", 1}, {"b", 2}} {
		call := events[2*i].Data.(types.AnswerToolCallEvent)
		res := events[2*i+1].Data.(types.AnswerToolResultEvent)
		if call.Step != 1 || call.CallID != want.callID {
			t.Errorf("event %d = %+v, want call %s on step 1", 2*i, call, want.callID)
		}
		if res.Step != 1 || res.CallID != want.callID || len(res.Sources) != 1 ||
			res.Sources[0].Marker != want.marker {
			t.Errorf("event %d = %+v, want source %d of call %s", 2*i+1, res, want.marker, want.callID)
		}
	}
	// The assistant message carries both calls and one tool message answers
	// each, in order.
	got := caller.messages[1]
	if len(got) != 5 || len(got[2].ToolCalls) != 2 ||
		got[3].ToolCallID != "a" || got[4].ToolCallID != "b" {
		t.Errorf("second call messages = %+v, want both tool results in order", got)
	}
	if len(result.Sources) != 2 || result.Sources[0].ChunkID != one.ChunkID || result.Sources[1].ChunkID != two.ChunkID {
		t.Errorf("sources = %+v, want both in call order", result.Sources)
	}
}

func TestAgentReturnsToolFailuresToTheModelAndContinues(t *testing.T) {
	search := &fakeTool{name: "chunk_search", err: &types.AgentToolError{Message: "query must not be blank"}}
	rejecting := &fakeTool{name: "rejecting", err: apperrors.NewValidationError("limit must be between 1 and 20")}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		{ToolCalls: []types.LLMToolCall{
			{ID: "unknown", Type: "function", Function: types.FunctionCall{Name: "nope", Arguments: `{}`}},
			{ID: "bad", Type: "function", Function: types.FunctionCall{Name: "chunk_search", Arguments: `{}`}},
			{ID: "rejected", Type: "function", Function: types.FunctionCall{Name: "rejecting", Arguments: `{}`}},
		}, FinishReason: "tool_calls"},
		reply("I could not search [1]."),
	}}
	turn := begin(t, caller, NewRegistry(search, rejecting), 8)

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), nil, func(event types.AgentEvent) { events = append(events, event) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(events) != 6 {
		t.Fatalf("events = %d, want three calls and three results", len(events))
	}
	for i, want := range []string{"nope", "chunk_search", "rejecting"} {
		res := events[2*i+1].Data.(types.AnswerToolResultEvent)
		if res.Tool != want || res.Error == "" || len(res.Sources) != 0 {
			t.Errorf("result %d = %+v, want an error for %s", i, res, want)
		}
	}
	for i, tool := range search.calls {
		_ = i
		if string(tool.Arguments) != `{}` {
			t.Errorf("tool call arguments = %s", tool.Arguments)
		}
	}
	if len(caller.messages) != 2 {
		t.Fatalf("chat calls = %d, want the tool step and the answer", len(caller.messages))
	}
	toolMessages := caller.messages[1][3:]
	if len(toolMessages) != 3 {
		t.Fatalf("tool messages = %+v, want one per call", toolMessages)
	}
	for i, msg := range toolMessages {
		if msg.Role != types.ChatRoleTool || msg.Content == "" {
			t.Errorf("tool message %d = %+v, want the failure text", i, msg)
		}
	}
	if result.Answer != "I could not search [1]." {
		t.Errorf("answer = %q, want the model's final reply", result.Answer)
	}
}

func TestAgentShowsTheModelAnExternalToolErrorButSendsAFixedEventError(t *testing.T) {
	const (
		modelText = "<untrusted_external_tool_result server=\"fetch\" tool=\"fetch\">\nblocked\n</untrusted_external_tool_result>"
		eventText = "external tool reported an error"
	)
	external := &fakeTool{name: "fetch__fetch", err: &types.AgentToolError{
		Message:   eventText,
		ModelText: modelText,
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "fetch__fetch", `{}`),
		reply("I could not fetch it."),
	}}
	turn := begin(t, caller, NewRegistry(external), 8)

	var events []types.AgentEvent
	result, err := turn.Run(context.Background(), nil, func(event types.AgentEvent) { events = append(events, event) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d, want the call and its result", len(events))
	}
	toolMessage := caller.messages[1][len(caller.messages[1])-1]
	if toolMessage.Role != types.ChatRoleTool || toolMessage.Content != modelText {
		t.Errorf("tool message = %+v, want the model text", toolMessage)
	}
	event := events[1].Data.(types.AnswerToolResultEvent)
	if event.Error != eventText || strings.Contains(event.Error, "blocked") {
		t.Errorf("tool_result error = %q, want the fixed event failure", event.Error)
	}
	if result.Answer != "I could not fetch it." {
		t.Errorf("answer = %q, want the model's final reply", result.Answer)
	}
}

func TestAgentForcesAFinalAnswerAtTheStepLimit(t *testing.T) {
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{source("found")},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"one"}`),
		toolCall("call_2", "chunk_search", `{"query":"two"}`),
		{
			Content: "Answered from what I found [1].",
			ToolCalls: []types.LLMToolCall{{
				ID: "ignored", Type: "function",
				Function: types.FunctionCall{Name: "chunk_search", Arguments: `{"query":"three"}`},
			}},
			FinishReason: "tool_calls",
		},
	}}
	turn := begin(t, caller, NewRegistry(search), 2)

	result, err := turn.Run(context.Background(), nil, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(caller.messages) != 3 {
		t.Fatalf("chat calls = %d, want exactly max_steps tool-offering calls and one forced call", len(caller.messages))
	}
	for i := 0; i < 2; i++ {
		if len(caller.tools[i]) == 0 {
			t.Errorf("call %d offered no tools, want the registry's tools", i)
		}
	}
	if len(caller.tools[2]) != 0 {
		t.Errorf("the forced call offered %d tools, want none", len(caller.tools[2]))
	}
	if result.FinishReason != "max_steps" {
		t.Errorf("finish_reason = %q, want max_steps", result.FinishReason)
	}
	if result.Answer != "Answered from what I found [1]." {
		t.Errorf("answer = %q, want the forced call's reply", result.Answer)
	}
	if len(search.calls) != 2 {
		t.Errorf("tool calls = %d, want the forced call's tool calls ignored", len(search.calls))
	}
}

func TestAnAgentAnswerReportsThinkAroundEveryChatCall(t *testing.T) {
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{source("found")},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"alpha"}`),
		reply("Alpha [1]."),
	}}
	var events []string
	ctx := types.WithProgress(context.Background(), func(event types.AnswerProgressEvent) {
		step := ""
		if event.Detail != nil {
			step = fmt.Sprint(event.Detail.Step)
		}
		events = append(events, fmt.Sprintf("think:%s:%s", event.Status, step))
	})
	engine := NewEngine(NewRegistry(search), caller, 8)
	turn, err := engine.Begin(ctx, &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question"},
		Mode:             types.AnswerModeAgent,
	}, nil, true)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := turn.Run(ctx, nil, func(event types.AgentEvent) {
		events = append(events, "tool:"+string(event.Type))
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}

	want := []string{
		"think:started:1", "think:finished:1",
		"tool:tool_call", "tool:tool_result",
		"think:started:2", "think:finished:2",
	}
	if !slices.Equal(events, want) {
		t.Errorf("events = %v, want %v", events, want)
	}
}

func TestTheForcedAgentCallAfterMaxStepsReportsItsOwnThinkStep(t *testing.T) {
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{source("found")},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"alpha"}`),
		reply("Answered [1]."),
	}}
	var events []string
	ctx := types.WithProgress(context.Background(), func(event types.AnswerProgressEvent) {
		step := ""
		if event.Detail != nil {
			step = fmt.Sprint(event.Detail.Step)
		}
		events = append(events, fmt.Sprintf("think:%s:%s", event.Status, step))
	})
	engine := NewEngine(NewRegistry(search), caller, 1)
	turn, err := engine.Begin(ctx, &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question"},
		Mode:             types.AnswerModeAgent,
	}, nil, true)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := turn.Run(ctx, nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}

	// The forced tool-free call is the second chat call, so it reports step 2
	// even though only one tool-offering step ran.
	want := []string{
		"think:started:1", "think:finished:1",
		"think:started:2", "think:finished:2",
	}
	if !slices.Equal(events, want) {
		t.Errorf("events = %v, want %v", events, want)
	}
}

func TestAFailedChatCallReportsThinkFailedWithItsStep(t *testing.T) {
	caller := &scriptedCaller{errs: []error{errors.New("provider down")}}
	var events []types.AnswerProgressEvent
	ctx := types.WithProgress(context.Background(), func(event types.AnswerProgressEvent) {
		events = append(events, event)
	})
	engine := NewEngine(NewRegistry(), caller, 8)

	if _, err := engine.Begin(ctx, &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question"},
		Mode:             types.AnswerModeAgent,
	}, nil, true); err == nil {
		t.Fatal("Begin = nil, want the chat failure")
	}

	if len(events) != 2 {
		t.Fatalf("progress = %+v, want think started then failed", events)
	}
	if events[0].Status != types.AnswerProgressStatusStarted ||
		events[0].Detail == nil || events[0].Detail.Step != 1 {
		t.Errorf("started = %+v, want think started for step 1", events[0])
	}
	if failed := events[1]; failed.Step != types.AnswerProgressStepThink ||
		failed.Status != types.AnswerProgressStatusFailed ||
		failed.Detail == nil || failed.Detail.Step != 1 {
		t.Errorf("failed = %+v, want think failed keeping step 1", failed)
	}
}

func TestABlankFinalAnswerFailsTheRun(t *testing.T) {
	caller := &scriptedCaller{replies: []*types.ChatResponse{{
		Content: "   ", FinishReason: "stop",
	}}}
	turn := begin(t, caller, NewRegistry(), 8)

	_, err := turn.Run(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "blank") {
		t.Fatalf("Run = %v, want a blank-answer failure", err)
	}
}

func TestABlankForcedAnswerFailsTheRun(t *testing.T) {
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{source("found")},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"one"}`),
		{
			Content: "",
			ToolCalls: []types.LLMToolCall{{
				ID: "ignored", Type: "function",
				Function: types.FunctionCall{Name: "chunk_search", Arguments: `{"query":"two"}`},
			}},
			FinishReason: "tool_calls",
		},
	}}
	turn := begin(t, caller, NewRegistry(search), 1)

	_, err := turn.Run(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "blank") {
		t.Fatalf("Run = %v, want a blank-answer failure", err)
	}
	if len(search.calls) != 1 {
		t.Errorf("tool calls = %d, want the forced call's tool calls ignored", len(search.calls))
	}
}

func TestAgentFailsOnANonClientToolError(t *testing.T) {
	search := &fakeTool{name: "chunk_search", err: errors.New("database down")}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"one"}`),
		reply("unreachable"),
	}}
	turn := begin(t, caller, NewRegistry(search), 8)

	_, err := turn.Run(context.Background(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "database down") {
		t.Fatalf("Run = %v, want the tool's failure", err)
	}
	if len(caller.messages) != 1 {
		t.Errorf("chat calls = %d, want the loop to stop after the failed tool", len(caller.messages))
	}
}

func TestBeginFailsWhenTheFirstChatCallFails(t *testing.T) {
	caller := &scriptedCaller{errs: []error{errors.New("provider down")}}
	engine := NewEngine(NewRegistry(), caller, 8)

	if _, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question"},
	}, nil, true); err == nil {
		t.Fatal("Begin = nil, want the first chat call's failure")
	}
}

func TestAnAgentToolCallLogsMetadataButNoContent(t *testing.T) {
	const (
		secret = "Thuế TNCN bí mật 1234"
		query  = "thuế TNCN"
	)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	search := &fakeTool{name: "chunk_search", result: &types.AgentToolResult{
		Sources: []types.RetrievedChunk{source(secret)},
	}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "chunk_search", `{"query":"`+query+`"}`),
		reply("found [1]"),
	}}
	turn := begin(t, caller, NewRegistry(search), 8)

	if _, err := turn.Run(ctx, nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	entries := logs.FilterMessage("agent tool call finished").All()
	if len(entries) != 1 {
		t.Fatalf("logged %d tool calls, want one: %v", len(entries), logs.All())
	}
	fields := entries[0].ContextMap()
	if fields["tool"] != "chunk_search" || fields["step"] != int64(1) ||
		fields["sources"] != int64(1) || fields["failed"] != false || fields["duration"] == nil {
		t.Errorf("tool call fields = %v, want tool, step, duration, source count and no failure", fields)
	}
	for _, entry := range logs.All() {
		if strings.Contains(entry.Message, secret) || strings.Contains(entry.Message, query) {
			t.Errorf("log message %q carries content", entry.Message)
		}
		for name, value := range entry.ContextMap() {
			if text := fmt.Sprint(value); strings.Contains(text, secret) || strings.Contains(text, query) {
				t.Errorf("log field %q = %q carries content", name, text)
			}
		}
	}
}

// toolNames lists the definitions' names, in order.
func toolNames(definitions []types.ToolDefinition) []string {
	names := make([]string, len(definitions))
	for i, definition := range definitions {
		names[i] = definition.Name
	}
	return names
}

// fakeToolSource is an ExternalToolSource over tools the test can swap, so a
// test can prove a turn keeps what its Begin snapshot took.
type fakeToolSource struct {
	tools     []interfaces.AgentTool
	snapshots int
	released  int
}

func (s *fakeToolSource) Snapshot() ([]interfaces.AgentTool, func()) {
	s.snapshots++
	return slices.Clone(s.tools), func() { s.released++ }
}

func TestATurnKeepsTheToolsItsBeginSnapshotted(t *testing.T) {
	external := &fakeTool{name: "web__fetch", result: &types.AgentToolResult{Text: "found"}}
	source := &fakeToolSource{tools: []interfaces.AgentTool{external}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		toolCall("call_1", "web__fetch", `{}`),
		reply("Answered from the External Tool."),
	}}
	engine := NewEngine(NewRegistry(), caller, 8, WithExternalTools(source))
	turn, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question"},
		Mode:             types.AnswerModeAgent,
	}, nil, true)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}

	// A save replaces the source's tools while the answer runs.
	source.tools = []interfaces.AgentTool{&fakeTool{name: "web__search"}}

	if _, err := turn.Run(context.Background(), nil, nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(external.calls) != 1 {
		t.Errorf("the snapshotted tool ran %d times, want once", len(external.calls))
	}
	for i, offered := range caller.tools {
		if !slices.Contains(toolNames(offered), "web__fetch") {
			t.Errorf("call %d offered %v, want the snapshotted web__fetch", i, toolNames(offered))
		}
		if slices.Contains(toolNames(offered), "web__search") {
			t.Errorf("call %d offered web__search, want the later save left out", i)
		}
	}
	if source.released != 1 {
		t.Errorf("snapshot releases = %d, want Run to release it once", source.released)
	}
}

func TestANewAnswerUsesTheSnapshotItsOwnBeginTook(t *testing.T) {
	first := &fakeTool{name: "web__fetch"}
	second := &fakeTool{name: "web__search"}
	source := &fakeToolSource{tools: []interfaces.AgentTool{first}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{
		reply("first"),
		reply("second"),
	}}
	engine := NewEngine(NewRegistry(), caller, 8, WithExternalTools(source))

	beginAndRun := func() {
		t.Helper()
		turn, err := engine.Begin(context.Background(), &types.AnswerRequest{
			RetrievalRequest: types.RetrievalRequest{Query: "question"},
			Mode:             types.AnswerModeAgent,
		}, nil, true)
		if err != nil {
			t.Fatalf("Begin: %v", err)
		}
		if _, err := turn.Run(context.Background(), nil, nil); err != nil {
			t.Fatalf("Run: %v", err)
		}
	}

	beginAndRun()
	source.tools = []interfaces.AgentTool{second}
	beginAndRun()

	if len(caller.tools) != 2 {
		t.Fatalf("chat calls = %d, want one per answer", len(caller.tools))
	}
	if got := toolNames(caller.tools[0]); !slices.Equal(got, []string{"web__fetch"}) {
		t.Errorf("first answer tools = %v, want web__fetch only", got)
	}
	if got := toolNames(caller.tools[1]); !slices.Equal(got, []string{"web__search"}) {
		t.Errorf("second answer tools = %v, want the swapped web__search only", got)
	}
	if source.snapshots != 2 || source.released != 2 {
		t.Errorf("snapshots = %d, releases = %d; want one of each per answer", source.snapshots, source.released)
	}
}

func TestBeginReleasesTheSnapshotWhenTheFirstCallFails(t *testing.T) {
	source := &fakeToolSource{tools: []interfaces.AgentTool{&fakeTool{name: "web__fetch"}}}
	caller := &scriptedCaller{errs: []error{errors.New("provider down")}}
	engine := NewEngine(NewRegistry(), caller, 8, WithExternalTools(source))

	if _, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question"},
	}, nil, true); err == nil {
		t.Fatal("Begin = nil, want the first chat call's failure")
	}
	if source.released != 1 {
		t.Errorf("snapshot releases = %d, want Begin's error path to release it", source.released)
	}
}

func TestRunReleasesTheSnapshotOnAFailedAnswer(t *testing.T) {
	source := &fakeToolSource{tools: []interfaces.AgentTool{&fakeTool{name: "web__fetch"}}}
	caller := &scriptedCaller{replies: []*types.ChatResponse{{Content: "  ", FinishReason: "stop"}}}
	engine := NewEngine(NewRegistry(), caller, 8, WithExternalTools(source))
	turn, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{Query: "question"},
	}, nil, true)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}

	if _, err := turn.Run(context.Background(), nil, nil); err == nil {
		t.Fatal("Run = nil, want the blank-answer failure")
	}
	if source.released != 1 {
		t.Errorf("snapshot releases = %d, want the failed Run to release it", source.released)
	}
}

// failingRestrictedChecker makes the pre-call Restricted Document check fail.
type failingRestrictedChecker struct{}

func (failingRestrictedChecker) AnyRestricted(context.Context, []uuid.UUID) (bool, error) {
	return false, errors.New("restricted lookup failed")
}

func TestBeginReleasesTheSnapshotWhenTheRestrictedCheckFails(t *testing.T) {
	source := &fakeToolSource{tools: []interfaces.AgentTool{&fakeTool{name: "web__fetch"}}}
	engine := NewEngine(NewRegistry(), &scriptedCaller{}, 8,
		WithExternalTools(source),
		WithRestrictedDocumentChecker(failingRestrictedChecker{}))

	_, err := engine.Begin(context.Background(), &types.AnswerRequest{
		RetrievalRequest: types.RetrievalRequest{
			Query: "question",
			History: []types.ConversationTurn{{
				SourceDocumentIDs: []uuid.UUID{uuid.New()},
			}},
		},
	}, nil, true)
	if err == nil {
		t.Fatal("Begin = nil, want the restricted check's failure")
	}
	if source.released != 1 {
		t.Errorf("snapshot releases = %d, want Begin's restricted-check error to release it", source.released)
	}
}
