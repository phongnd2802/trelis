package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// historyCitationMarker matches the citation form the prompts produce — one
// to three digits, optionally repeated back to back, such as [2] or [1][3] —
// with the spaces before it, so removing it leaves no double space. A longer
// bracketed number such as [2024] is text, not a citation.
var historyCitationMarker = regexp.MustCompile(` *\[\d{1,3}\](?:\[\d{1,3}\])*`)

// maxStepsFinishReason is the finish reason of an Agent Answer whose step
// limit forced the final, tool-free chat call.
const maxStepsFinishReason = "max_steps"

// The failures a Tool Approval leaves the model with, after which the loop
// continues without calling the External Tool. An answer with no gate never
// asked anyone, so it says the tool is unavailable rather than rejected.
const (
	toolApprovalRejectedMessage    = "the asking Principal rejected this External Tool call"
	toolApprovalExpiredMessage     = "the approval request expired"
	toolApprovalUnavailableMessage = "this External Tool is not available in this answer"
)

// Engine runs the ReAct loop of an Agent Answer over one tool registry.
type Engine struct {
	registry *Registry
	chat     interfaces.ToolCaller
	// maxSteps is how many chat calls may offer tools before one forced call
	// with none asks for an answer from what was found.
	maxSteps int
}

// NewEngine returns the Agent Answer engine. maxSteps below 1 takes
// types.AgentMaxStepsDefault; the config validation keeps production above 0.
func NewEngine(registry *Registry, chat interfaces.ToolCaller, maxSteps int) *Engine {
	if maxSteps < 1 {
		maxSteps = types.AgentMaxStepsDefault
	}
	return &Engine{registry: registry, chat: chat, maxSteps: maxSteps}
}

// Begin starts an Agent Answer and makes its first chat call with the
// registry's tools offered, so a provider rejection there is returned before
// any Answer Event exists. offerApprovalRequired says whether that call offers
// the tools that need a Tool Approval: a streamed answer does, a JSON answer
// does not. history, when non-nil, is the Conversation's prepared history: its
// kept turns become earlier user and assistant messages, its summary is
// appended to the system message, and its compaction step and usage lead the
// answer's trace and usage.
func (e *Engine) Begin(ctx context.Context, req *types.AnswerRequest,
	history *types.CompactedHistory, offerApprovalRequired bool,
) (interfaces.AgentTurn, error) {
	if req == nil {
		return nil, errors.New("agent answer: no request")
	}
	if e.chat == nil {
		return nil, errors.New("agent answer: no chat model")
	}
	t := &turn{
		engine:                e,
		req:                   req,
		offerApprovalRequired: offerApprovalRequired,
		markers:               make(map[uuid.UUID]int),
		messages: []types.ChatMessage{
			{Role: types.ChatRoleSystem, Content: agentSystemPrompt},
		},
	}
	if history != nil {
		t.addHistory(history)
	}
	t.messages = append(t.messages, types.ChatMessage{Role: types.ChatRoleUser, Content: req.Query})
	if err := t.call(ctx, true); err != nil {
		return nil, err
	}
	return t, nil
}

// addHistory puts the prepared Conversation History into the chat messages:
// the summary after the system prompt, then each kept turn as its question and
// answer, oldest first. The compaction step and its usage come first in the
// answer's trace and usage, because the call ran before the first chat step.
func (t *turn) addHistory(history *types.CompactedHistory) {
	if history.Summary != "" {
		t.messages[0].Content += "\n\nSummary of the earlier conversation: " + history.Summary
	}
	for _, earlier := range history.Turns {
		t.messages = append(t.messages,
			types.ChatMessage{Role: types.ChatRoleUser, Content: earlier.Question},
			types.ChatMessage{Role: types.ChatRoleAssistant, Content: historyAnswer(earlier)},
		)
	}
	if history.Compacted() {
		t.trace = append(t.trace, history.Step)
		if history.Step.Usage != nil {
			t.usage = t.usage.Add(*history.Step.Usage)
		}
	}
}

// historyAnswer is how one Conversation History answer reaches the chat role:
// its citation markers removed, because they numbered sources of that earlier
// turn, and the answer cut to the length the history budget counted.
func historyAnswer(turn types.ConversationTurn) string {
	return historyCitationMarker.ReplaceAllString(turn.PromptAnswer(), "")
}

// turn is one Agent Answer in progress: the chat messages so far, the last
// reply, the sources numbered by first appearance, and the trace and usage.
type turn struct {
	engine *Engine
	req    *types.AnswerRequest
	// offerApprovalRequired is fixed by Begin: a JSON answer never offers a
	// tool that needs a Tool Approval, and its later calls must match.
	offerApprovalRequired bool

	messages []types.ChatMessage
	// step is how many chat calls that offered tools have completed.
	step     int
	response *types.ChatResponse

	sources []types.RetrievedChunk
	markers map[uuid.UUID]int

	trace []types.TraceStep
	usage types.TokenUsage
}

// Run executes every remaining step, reporting each tool call, its Tool
// Approval when one is needed, and its result through observe, and returns the
// answer once the model replies without a tool call or the step limit forces a
// tool-free call. gate may be nil only when no offered tool needs an approval;
// a call that does is refused without running.
func (t *turn) Run(ctx context.Context, gate interfaces.ToolApprovalGate,
	observe func(types.AgentEvent),
) (*types.AgentResult, error) {
	for {
		if t.response == nil {
			return nil, errors.New("agent answer: no chat reply to continue from")
		}
		if len(t.response.ToolCalls) == 0 {
			return t.finalResult(t.response.Content, t.response.FinishReason)
		}
		// The model's tool-call turn goes back into the history, then one
		// tool message per call, so the next chat call sees what each found.
		t.messages = append(t.messages, types.ChatMessage{
			Role:      types.ChatRoleAssistant,
			Content:   t.response.Content,
			ToolCalls: slices.Clone(t.response.ToolCalls),
		})
		for _, call := range t.response.ToolCalls {
			if err := t.runTool(ctx, call, gate, observe); err != nil {
				return nil, err
			}
		}
		if t.step >= t.engine.maxSteps {
			t.messages = append(t.messages, types.ChatMessage{
				Role:    types.ChatRoleUser,
				Content: maxStepsAnswerInstruction,
			})
			if err := t.call(ctx, false); err != nil {
				return nil, err
			}
			// The forced call may still ask for tools; they are ignored, and
			// only its content is the answer.
			return t.finalResult(t.response.Content, maxStepsFinishReason)
		}
		if err := t.call(ctx, true); err != nil {
			return nil, err
		}
	}
}

// call makes one chat call, offering the registry's tools when offerTools is
// set, and appends its agent_step trace entry and usage.
func (t *turn) call(ctx context.Context, offerTools bool) error {
	var tools []types.ToolDefinition
	if offerTools {
		tools = t.engine.registry.Definitions(t.offerApprovalRequired)
	}
	start := time.Now()
	reply, err := t.engine.chat.GenerateWithTools(ctx, t.messages, tools)
	if err != nil {
		return fmt.Errorf("agent chat call: %w", err)
	}
	if reply == nil {
		return errors.New("agent chat call: the chat model returned no reply")
	}
	t.trace = append(t.trace, types.TraceStep{
		Step:       types.TraceStepAgentStep,
		DurationMS: time.Since(start).Milliseconds(),
		Model:      t.engine.chat.GetModelName(),
	})
	if offerTools {
		t.step++
	}
	t.response = reply
	t.usage = t.usage.Add(reply.Usage)
	return nil
}

// runTool runs one tool call, reporting when it starts and ends, and appends
// the text the model reads as the tool message. A tool that needs a Tool
// Approval first waits for its gate; a rejected or expired approval becomes a
// failure the model sees. A failure the model should see becomes the tool
// message; any other error ends the answer.
func (t *turn) runTool(ctx context.Context, call types.LLMToolCall,
	gate interfaces.ToolApprovalGate, observe func(types.AgentEvent),
) error {
	arguments := argumentsJSON(call.Function.Arguments)
	notify(observe, types.AgentEvent{Type: types.AnswerEventToolCall, Data: types.AnswerToolCallEvent{
		Step: t.step, CallID: call.ID, Tool: call.Function.Name, Arguments: arguments,
	}})

	start := time.Now()
	tool, ok := t.engine.registry.Lookup(call.Function.Name)
	var (
		result  *types.AgentToolResult
		callErr error
	)
	switch {
	case !ok:
		callErr = &types.AgentToolError{Message: fmt.Sprintf("tool %q is not available", call.Function.Name)}
	case requiresApproval(tool):
		result, callErr = t.approvedToolCall(ctx, tool, call, arguments, gate, observe)
	default:
		result, callErr = t.callTool(ctx, tool, arguments)
	}
	duration := time.Since(start)
	t.trace = append(t.trace, types.TraceStep{
		Step:       types.TraceStepToolCall,
		Tool:       call.Function.Name,
		DurationMS: duration.Milliseconds(),
	})

	message, sources, failure, err := t.toolOutcome(result, callErr)
	if err != nil {
		return err
	}
	logger.Ctx(ctx).Debug("agent tool call finished",
		zap.String("tool", call.Function.Name),
		zap.Int("step", t.step),
		zap.Duration("duration", duration),
		zap.Int("sources", len(sources)),
		zap.Bool("failed", failure != ""),
	)
	notify(observe, types.AgentEvent{Type: types.AnswerEventToolResult, Data: types.AnswerToolResultEvent{
		Step: t.step, CallID: call.ID, Tool: call.Function.Name, Sources: sources, Error: failure,
	}})
	t.messages = append(t.messages, types.ChatMessage{
		Role:       types.ChatRoleTool,
		ToolCallID: call.ID,
		Content:    message,
	})
	return nil
}

// approvedToolCall waits for the Tool Approval that lets one External Tool
// call run and reports the request and its resolution through observe. A nil
// gate refuses the call without running it. A rejection or an expiry becomes
// the *types.AgentToolError the model reads; a failure to request or wait for
// the approval is returned and ends the answer.
func (t *turn) approvedToolCall(ctx context.Context, tool interfaces.AgentTool,
	call types.LLMToolCall, arguments json.RawMessage, gate interfaces.ToolApprovalGate,
	observe func(types.AgentEvent),
) (*types.AgentToolResult, error) {
	if gate == nil {
		return nil, &types.AgentToolError{Message: toolApprovalUnavailableMessage}
	}
	approval, err := gate.Request(ctx, types.ToolApprovalRequest{
		CallID:    call.ID,
		Tool:      tool.Name(),
		Arguments: arguments,
	})
	if err != nil {
		return nil, fmt.Errorf("request tool approval: %w", err)
	}
	if approval == nil {
		// The Conversation already allows this tool; the call runs at once
		// and sends no approval events.
		return t.callTool(ctx, tool, arguments)
	}
	notify(observe, types.AgentEvent{Type: types.AnswerEventToolApproval, Data: types.AnswerToolApprovalEvent{
		ApprovalID: approval.ID,
		Step:       t.step,
		CallID:     call.ID,
		Tool:       tool.Name(),
		Arguments:  arguments,
		ExpiresAt:  approval.ExpiresAt,
	}})
	status, err := gate.Wait(ctx, approval.ID)
	if err != nil {
		return nil, fmt.Errorf("wait for tool approval: %w", err)
	}
	notify(observe, types.AgentEvent{
		Type: types.AnswerEventToolApprovalResolved,
		Data: types.AnswerToolApprovalResolvedEvent{
			ApprovalID: approval.ID,
			CallID:     call.ID,
			Status:     status,
		},
	})
	switch status {
	case types.ToolApprovalApproved:
		return t.callTool(ctx, tool, arguments)
	case types.ToolApprovalRejected:
		return nil, &types.AgentToolError{Message: toolApprovalRejectedMessage}
	default:
		return nil, &types.AgentToolError{Message: toolApprovalExpiredMessage}
	}
}

// callTool runs one Agent Tool call with the request's retrieval settings.
func (t *turn) callTool(ctx context.Context, tool interfaces.AgentTool,
	arguments json.RawMessage,
) (*types.AgentToolResult, error) {
	return tool.Call(ctx, types.AgentToolCall{
		Arguments:       arguments,
		TopK:            t.req.TopK,
		RetrievalConfig: t.req.RetrievalConfig,
	})
}

// toolOutcome turns a tool call's result or failure into the tool message,
// the sources for its event and the failure text. A *types.AgentToolError and
// any *errors.AppError with a 4xx code go back to the model; a tool error's
// ModelText, when set, is the message the model reads and its Message is the
// client-facing failure. Any other error is returned and ends the answer.
func (t *turn) toolOutcome(result *types.AgentToolResult, callErr error) (
	message string, sources []types.Citation, failure string, err error,
) {
	if callErr != nil {
		var toolErr *types.AgentToolError
		if errors.As(callErr, &toolErr) {
			message = toolErr.Message
			if toolErr.ModelText != "" {
				message = toolErr.ModelText
			}
			return message, []types.Citation{}, toolErr.Message, nil
		}
		var appErr *apperrors.AppError
		if errors.As(callErr, &appErr) && appErr.HTTPCode >= 400 && appErr.HTTPCode < 500 {
			return appErr.Message, []types.Citation{}, appErr.Message, nil
		}
		return "", nil, "", callErr
	}
	if result == nil {
		result = &types.AgentToolResult{}
	}
	t.usage = t.usage.Add(result.Usage)
	sources, numbered := t.numberSources(result)
	text := strings.TrimSpace(result.Text)
	if numbered == "" {
		return text, sources, "", nil
	}
	if text == "" {
		return numbered, sources, "", nil
	}
	return text + "\n\n" + numbered, sources, "", nil
}

// numberSources gives every Chunk the next free marker, keeps the marker of
// one returned again, and renders each with the text the model reads.
func (t *turn) numberSources(result *types.AgentToolResult) ([]types.Citation, string) {
	var b strings.Builder
	citations := make([]types.Citation, 0, len(result.Sources))
	seen := make(map[uuid.UUID]struct{}, len(result.Sources))
	for _, chunk := range result.Sources {
		if _, repeated := seen[chunk.ChunkID]; repeated {
			continue
		}
		seen[chunk.ChunkID] = struct{}{}
		marker, ok := t.markers[chunk.ChunkID]
		if !ok {
			t.sources = append(t.sources, chunk)
			marker = len(t.sources)
			t.markers[chunk.ChunkID] = marker
		}
		citations = append(citations, types.Citation{
			Marker: marker, ChunkID: chunk.ChunkID, DocumentID: chunk.DocumentID,
		})
		fmt.Fprintf(&b, "[%d] document_id=%s chunk_id=%s seq=%d\n%s\n\n",
			marker, chunk.DocumentID, chunk.ChunkID, chunk.Seq, sourceText(chunk))
	}
	return citations, strings.TrimRight(b.String(), "\n")
}

// finalResult is the finished answer, or an error when the model returned
// only whitespace: an empty answer is a failed answer, not a valid result.
func (t *turn) finalResult(content, finishReason string) (*types.AgentResult, error) {
	if strings.TrimSpace(content) == "" {
		return nil, errors.New("agent answer: the chat model returned a blank answer")
	}
	return t.result(content, finishReason), nil
}

// result is the finished Agent Answer.
func (t *turn) result(answer, finishReason string) *types.AgentResult {
	sources := slices.Clone(t.sources)
	if sources == nil {
		sources = []types.RetrievedChunk{}
	}
	return &types.AgentResult{
		Answer:       answer,
		Sources:      sources,
		FinishReason: finishReason,
		Trace:        slices.Clone(t.trace),
		Usage:        t.usage,
	}
}

// argumentsJSON returns the model's arguments as a JSON value the event and
// the tool can carry. Blank arguments are an empty object; text that is not
// valid JSON becomes a JSON string, so one broken call cannot break the
// stream's framing.
func argumentsJSON(raw string) json.RawMessage {
	trimmed := strings.TrimSpace(raw)
	switch {
	case trimmed == "":
		return json.RawMessage(`{}`)
	case json.Valid([]byte(trimmed)):
		return json.RawMessage(trimmed)
	default:
		quoted, err := json.Marshal(trimmed)
		if err != nil {
			return json.RawMessage(`""`)
		}
		return quoted
	}
}

// notify sends one event to the observer, when there is one.
func notify(observe func(types.AgentEvent), event types.AgentEvent) {
	if observe != nil {
		observe(event)
	}
}

// sourceText is the text a source is shown with: its context header above its
// content, as ingest embedded it.
func sourceText(chunk types.RetrievedChunk) string {
	if chunk.ContextHeader == "" {
		return chunk.Content
	}
	return chunk.ContextHeader + "\n\n" + chunk.Content
}
