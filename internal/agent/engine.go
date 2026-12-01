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
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"

	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// The embedded prompts an Agent Answer renders.
const (
	promptAgent         = "agent"
	promptAgentMaxSteps = "agent_max_steps"
)

// renderPrompt renders one embedded prompt. A test replaces it to force a
// render error; the embedded set is validated at startup.
var renderPrompt = prompts.Render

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
	// restrictedDocumentBlockedMessage is what the model reads when it calls
	// an External Tool after the answer has read a Restricted Document. The
	// same text is the tool_result event's error.
	restrictedDocumentBlockedMessage = "External Tools are blocked for the rest of this answer because it read a Restricted Document"
)

// Engine runs the ReAct loop of an Agent Answer over the built-in tools and
// the External Tools the answer snapshots when it begins.
type Engine struct {
	// builtins are the tools every answer offers, such as chunk_search and
	// document_read.
	builtins *Registry
	// external supplies the External Tools connected when an answer begins.
	// A nil source offers only the built-in tools.
	external interfaces.ExternalToolSource
	chat     interfaces.ToolCaller
	// maxSteps is how many chat calls may offer tools before one forced call
	// with none asks for an answer from what was found.
	maxSteps int
	// restricted reports whether any of the Documents a turn read must count as
	// Restricted, so the turn cannot call an External Tool for the rest of the
	// answer. A nil checker fails closed: a turn that offers approval-required
	// tools blocks on any read, because the engine cannot prove the content is
	// open to everyone.
	restricted interfaces.RestrictedDocumentChecker
}

// EngineOption configures an Engine.
type EngineOption func(*Engine)

// WithExternalTools wires the source of the External Tools an Agent Answer
// may call. Without it an answer offers only the built-in tools.
func WithExternalTools(source interfaces.ExternalToolSource) EngineOption {
	return func(e *Engine) { e.external = source }
}

// WithRestrictedDocumentChecker wires the check that blocks External Tools
// after an Agent Answer reads a Restricted Document (ADR-0004). Without it a
// turn that offers approval-required tools fails closed and blocks on any
// read.
func WithRestrictedDocumentChecker(checker interfaces.RestrictedDocumentChecker) EngineOption {
	return func(e *Engine) { e.restricted = checker }
}

// NewEngine returns the Agent Answer engine. maxSteps below 1 takes
// types.AgentMaxStepsDefault; the config validation keeps production above 0.
// opts wire the checks the loop makes, such as the Restricted Document check.
func NewEngine(registry *Registry, chat interfaces.ToolCaller, maxSteps int,
	opts ...EngineOption,
) *Engine {
	if maxSteps < 1 {
		maxSteps = types.AgentMaxStepsDefault
	}
	e := &Engine{builtins: registry, chat: chat, maxSteps: maxSteps}
	for _, opt := range opts {
		opt(e)
	}
	return e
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
	summary := ""
	if history != nil {
		summary = history.Summary
	}
	system, user, err := renderPrompt(promptAgent, map[string]any{
		"summary": summary,
		"query":   req.Query,
	})
	if err != nil {
		return nil, fmt.Errorf("agent answer: %w", err)
	}
	registry, release := e.toolRegistry()
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(attribute.String("trelis.toolset.version",
			toolsetVersion(registry.Definitions(offerApprovalRequired))))
	}
	t := &turn{
		engine:                e,
		req:                   req,
		registry:              registry,
		release:               release,
		offerApprovalRequired: offerApprovalRequired,
		markers:               make(map[uuid.UUID]int),
		messages: []types.ChatMessage{
			{Role: types.ChatRoleSystem, Content: system},
		},
	}
	if history != nil {
		t.addHistory(history)
	}
	t.messages = append(t.messages, types.ChatMessage{Role: types.ChatRoleUser, Content: user})
	if err := t.blockOnRestrictedDocuments(ctx, historySourceDocumentIDs(t.req.History)); err != nil {
		t.releaseTools()
		return nil, err
	}
	if err := t.call(ctx, true, promptAgent); err != nil {
		t.releaseTools()
		return nil, err
	}
	return t, nil
}

// toolRegistry builds the registry one answer uses: the built-in tools plus
// the External Tools its snapshot took. The release function is nil when
// there is no External Tool source, or it frees the snapshot once the turn is
// done.
func (e *Engine) toolRegistry() (*Registry, func()) {
	if e.external == nil {
		return e.builtins, nil
	}
	tools, release := e.external.Snapshot()
	all := make([]interfaces.AgentTool, 0, len(e.builtins.tools)+len(tools))
	all = append(all, e.builtins.tools...)
	all = append(all, tools...)
	return NewRegistry(all...), release
}

// addHistory puts the prepared Conversation History into the chat messages:
// each kept turn as its question and answer, oldest first. The summary is
// already part of the rendered system message. The compaction step and its
// usage come first in the answer's trace and usage, because the call ran
// before the first chat step.
func (t *turn) addHistory(history *types.CompactedHistory) {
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

// blockOnRestrictedDocuments blocks the rest of the answer when any of the
// distinct documentIDs must count as Restricted: the content may already be in
// the chat messages, so no External Tool may run. Only a turn that offers
// approval-required tools checks, because a JSON answer never offers one and
// makes no extra query; once blocked no later read checks again. A nil checker
// fails closed, because the engine cannot prove the read is open to everyone.
func (t *turn) blockOnRestrictedDocuments(ctx context.Context, documentIDs []uuid.UUID) error {
	if !t.offerApprovalRequired || t.blocked || len(documentIDs) == 0 {
		return nil
	}
	if t.engine.restricted == nil {
		t.blocked = true
		return nil
	}
	restricted, err := t.engine.restricted.AnyRestricted(ctx, documentIDs)
	if err != nil {
		return fmt.Errorf("check restricted documents: %w", err)
	}
	t.blocked = restricted
	return nil
}

// historySourceDocumentIDs returns the distinct Documents the history turns
// depend on, in first-appearance order.
func historySourceDocumentIDs(history []types.ConversationTurn) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(history))
	for _, turn := range history {
		ids = append(ids, turn.SourceDocumentIDs...)
	}
	return distinctIDs(ids)
}

// sourceDocumentIDs returns the distinct Documents a tool call surfaced, in
// first-appearance order.
func sourceDocumentIDs(sources []types.Citation) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(sources))
	for _, source := range sources {
		ids = append(ids, source.DocumentID)
	}
	return distinctIDs(ids)
}

// distinctIDs returns ids without duplicates, in first-appearance order.
func distinctIDs(ids []uuid.UUID) []uuid.UUID {
	distinct := make([]uuid.UUID, 0, len(ids))
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		distinct = append(distinct, id)
	}
	return distinct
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
	// registry is this turn's own tools: the built-ins plus the External Tools
	// its Begin snapshot took. A later save or delete applies to the next
	// answer, not this one.
	registry *Registry
	// release frees the External Tool snapshot; nil when there is no source.
	// Run calls it once, and Begin calls it on any error before Run starts.
	release func()
	// offerApprovalRequired is fixed by Begin: a JSON answer never offers a
	// tool that needs a Tool Approval, and its later calls must match.
	offerApprovalRequired bool
	// blocked is set once the turn has read a Restricted Document, from its
	// history before the first call or from a tool result later. It stops
	// later chat calls offering approval-required tools and refuses one the
	// model asks for anyway.
	blocked bool

	messages []types.ChatMessage
	// step is how many chat calls that offered tools have completed.
	step int
	// chatCalls counts every chat call, the forced tool-free one after
	// agent.max_steps included, so the think step of its progress Answer Event
	// names the call it belongs to.
	chatCalls int
	response  *types.ChatResponse

	sources []types.RetrievedChunk
	markers map[uuid.UUID]int

	trace []types.TraceStep
	usage types.TokenUsage
}

// Run executes every remaining step, reporting each tool call, its Tool
// Approval when one is needed, and its result through observe, and returns the
// answer once the model replies without a tool call or the step limit forces a
// tool-free call. It must be called exactly once, because it releases the
// External Tool snapshot Begin took. gate may be nil only when no offered tool
// needs an approval; a call that does is refused without running.
func (t *turn) Run(ctx context.Context, gate interfaces.ToolApprovalGate,
	observe func(types.AgentEvent),
) (*types.AgentResult, error) {
	defer t.releaseTools()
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
			_, instruction, err := renderPrompt(promptAgentMaxSteps, nil)
			if err != nil {
				return nil, fmt.Errorf("agent answer: %w", err)
			}
			t.messages = append(t.messages, types.ChatMessage{
				Role:    types.ChatRoleUser,
				Content: instruction,
			})
			if err := t.call(ctx, false, promptAgentMaxSteps); err != nil {
				return nil, err
			}
			// The forced call may still ask for tools; they are ignored, and
			// only its content is the answer.
			return t.finalResult(t.response.Content, maxStepsFinishReason)
		}
		if err := t.call(ctx, true, promptAgent); err != nil {
			return nil, err
		}
	}
}

// releaseTools frees the External Tool snapshot, when the turn took one. The
// snapshot's release is idempotent, so Begin's error path and Run cannot
// double-free a session.
func (t *turn) releaseTools() {
	if t.release != nil {
		t.release()
	}
}

// call makes one chat call with the turn's tools offered when offerTools is
// set, stamps it with the prompt it sends, reports it as an Answer Event of
// type progress whose step is think, and appends its agent_step trace entry
// and usage. The think event's detail.step is the 1-based number of this chat
// call, the forced tool-free call after agent.max_steps included, and it stays
// on started, finished and failed.
func (t *turn) call(ctx context.Context, offerTools bool, prompt string) error {
	var tools []types.ToolDefinition
	if offerTools {
		// A blocked turn no longer offers a tool that needs a Tool Approval,
		// so the model is not invited to try one.
		tools = t.registry.Definitions(t.offerApprovalRequired && !t.blocked)
	}
	t.chatCalls++
	detail := &types.AnswerProgressDetail{Step: t.chatCalls}
	progress := types.StartProgress(ctx, types.AnswerProgressStepThink, detail)
	start := time.Now()
	reply, err := t.engine.chat.GenerateWithTools(
		tracing.WithPrompt(ctx, prompt), t.messages, tools)
	if err != nil {
		progress.Fail()
		return fmt.Errorf("agent chat call: %w", err)
	}
	if reply == nil {
		progress.Fail()
		return errors.New("agent chat call: the chat model returned no reply")
	}
	progress.Finish(detail)
	t.trace = append(t.trace, types.TraceStep{
		Step:          types.TraceStepAgentStep,
		DurationMS:    time.Since(start).Milliseconds(),
		Model:         t.engine.chat.GetModelName(),
		ResponseModel: reply.ResponseModel,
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
// failure the model sees. Once the turn has read a Restricted Document, such
// a call is refused before anyone is asked. A failure the model should see
// becomes the tool message; any other error ends the answer.
func (t *turn) runTool(ctx context.Context, call types.LLMToolCall,
	gate interfaces.ToolApprovalGate, observe func(types.AgentEvent),
) (runErr error) {
	arguments := argumentsJSON(call.Function.Arguments)
	notify(observe, types.AgentEvent{Type: types.AnswerEventToolCall, Data: types.AnswerToolCallEvent{
		Step: t.step, CallID: call.ID, Tool: call.Function.Name, Arguments: arguments,
	}})

	start := time.Now()
	tool, ok := t.registry.Lookup(call.Function.Name)
	// The span is named "tool", never the name the model emitted: an unknown
	// tool's name is arbitrary completion text. A registered tool's name and
	// the MCP server that offers it are config data, so they are attributes;
	// the arguments and the result are content, recorded only when content
	// capture is on (ADR-0017).
	attributes := make([]attribute.KeyValue, 0, 3)
	if ok {
		toolKind := "built-in"
		if requiresApproval(tool) {
			toolKind = "external"
		}
		attributes = append(attributes,
			attribute.String("trelis.tool.kind", toolKind),
			attribute.String("trelis.tool.name", call.Function.Name),
		)
		if toolKind == "external" {
			if server, _, found := strings.Cut(call.Function.Name, "__"); found {
				attributes = append(attributes, attribute.String("trelis.tool.mcp_server", server))
			}
		}
	}
	ctx, span := tracing.Start(ctx, "tool", attributes...)
	if ok {
		tracing.Input(span, arguments)
	} else {
		// An unknown tool's name is arbitrary model output, so it never becomes
		// an attribute; the input blob records it only when content capture is
		// on, the same place the arguments live.
		tracing.Input(span, unknownToolInput{Name: call.Function.Name, Arguments: arguments})
	}
	outcome := "ok"
	var (
		result        *types.AgentToolResult
		callErr       error
		blockedReason string
		message       string
	)
	defer func() {
		if message != "" {
			tracing.Output(span, message)
		}
		span.SetAttributes(attribute.String("trelis.tool.outcome", outcome))
		if blockedReason != "" {
			span.SetAttributes(attribute.String("trelis.tool.blocked_reason", blockedReason))
		}
		tracing.End(span, runErr)
	}()
	switch {
	case !ok:
		outcome = "unavailable"
		callErr = &types.AgentToolError{Message: fmt.Sprintf("tool %q is not available", call.Function.Name)}
	case requiresApproval(tool) && t.blocked:
		outcome = "blocked"
		blockedReason = types.TraceBlockedRestrictedDocument
		logger.Ctx(ctx).Info("agent tool call blocked",
			zap.String("tool", call.Function.Name),
			zap.Int("step", t.step),
			zap.String("reason", blockedReason))
		callErr = &types.AgentToolError{Message: restrictedDocumentBlockedMessage}
	case requiresApproval(tool):
		result, callErr = t.approvedToolCall(ctx, tool, call, arguments, gate, observe)
	default:
		result, callErr = t.callTool(ctx, tool, arguments)
	}
	if callErr != nil && outcome == "ok" {
		outcome = "error"
	}
	duration := time.Since(start)
	t.trace = append(t.trace, types.TraceStep{
		Step:       types.TraceStepToolCall,
		Tool:       call.Function.Name,
		Blocked:    blockedReason,
		DurationMS: duration.Milliseconds(),
	})

	message, sources, failure, err := t.toolOutcome(result, callErr)
	if err != nil {
		return err
	}
	if err := t.blockOnRestrictedDocuments(ctx, sourceDocumentIDs(sources)); err != nil {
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

// unknownToolInput is the input of a Tool span whose name the model invented:
// it records the name and arguments once, without making the name an
// attribute.
type unknownToolInput struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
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
