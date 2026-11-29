package types

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// AnswerGenerationTimeout bounds one streamed answer's generation, so a
// provider that never finishes cannot keep the goroutine for the process's
// lifetime after its client has gone. It is also the upper bound of
// mcp.approval_timeout: an approval cannot outlive the answer waiting for it.
const AnswerGenerationTimeout = 5 * time.Minute

// AnswerRequest is the body of POST /answer: the fields of a
// RetrievalRequest, so it accepts exactly what POST /retrieve accepts and
// validates and fills defaults through its promoted Validate, plus the debug
// flag that asks for the retrieved Chunks, the trace and the token usage.
type AnswerRequest struct {
	RetrievalRequest
	// Mode selects the Pipeline Answer (the default when omitted) or the
	// Agent Answer.
	Mode AnswerMode `json:"mode,omitempty"`
	// ConversationID asks the answer to carry the Conversation's last turns
	// into retrieval (pipeline) or the agent's chat messages (agent) and to
	// record this question and answer as its next turn; nil answers without
	// history and records nothing. The Conversation must belong to the caller,
	// and an unknown or foreign one is a 404 before any retrieval or model
	// call.
	ConversationID *uuid.UUID `json:"conversation_id,omitempty"`
	// Debug asks the answer to carry the retrieved Chunks, the trace and the
	// token usage of every chat call; false leaves the debug object out entirely.
	Debug bool `json:"debug"`
}

// AnswerMode selects how POST /answer produces its answer.
type AnswerMode string

const (
	// AnswerModePipeline is the fixed retrieve-then-generate Pipeline Answer.
	AnswerModePipeline AnswerMode = "pipeline"
	// AnswerModeAgent is the ReAct Agent Answer where the chat role decides,
	// step by step, which tools to call.
	AnswerModeAgent AnswerMode = "agent"
)

// Validate checks the answer request's mode and then the retrieval fields it
// embeds. An omitted mode becomes pipeline; an unknown mode is rejected.
func (r *AnswerRequest) Validate() error {
	if err := r.validateMode(); err != nil {
		return err
	}
	return r.RetrievalRequest.Validate()
}

// validateMode checks the request's mode and fills an omitted one with
// AnswerModePipeline. The message is fit for the client.
func (r *AnswerRequest) validateMode() error {
	if r.Mode == "" {
		r.Mode = AnswerModePipeline
	}
	switch r.Mode {
	case AnswerModePipeline, AnswerModeAgent:
		return nil
	default:
		return fmt.Errorf("mode must be %q or %q, got %q", AnswerModePipeline, AnswerModeAgent, r.Mode)
	}
}

// TraceStepGenerate is the answer's step that called the chat role, timed
// like the retrieval steps so a caller can see where the latency went.
const TraceStepGenerate = "generate"

// Citation is one source an answer cites: the marker in the answer text and
// the Chunk and Document it opens.
type Citation struct {
	// Marker is the source number the answer text cites, e.g. 2 for [2].
	Marker int `json:"marker"`
	// ChunkID is the retrieved Chunk the marker stands for.
	ChunkID uuid.UUID `json:"chunk_id"`
	// DocumentID is the Document that Chunk belongs to.
	DocumentID uuid.UUID `json:"document_id"`
}

// AnswerDebug is what a POST /answer with debug: true adds to the answer: the
// Chunks the answer used (retrieved for a Pipeline Answer, the tool sources
// for an Agent Answer), the trace of its steps, and what its chat calls cost.
type AnswerDebug struct {
	Results []RetrievedChunk `json:"results"`
	Trace   []TraceStep      `json:"trace"`
	// Usage is the token accounting of every chat call the answer made,
	// a Conversation History compaction, query rewrite, decomposition or
	// hypothetical answer included; zeros when none was made.
	Usage TokenUsage `json:"usage"`
}

// AnswerResult is the payload of a successful POST /answer: the answer text
// with its valid source markers kept, the cited sources in order of first
// appearance, the chat model's finish reason, and the debug object when the
// request asked for it.
type AnswerResult struct {
	Answer string `json:"answer"`
	// Citations is never null: an answer with no source cites nothing.
	Citations    []Citation `json:"citations"`
	FinishReason string     `json:"finish_reason"`
	// Debug is present only when the request set debug; nil leaves the key
	// out.
	Debug *AnswerDebug `json:"debug,omitempty"`
}

// AnswerEventType names one kind of Answer Event.
type AnswerEventType string

// The Answer Event types of a streamed answer, in the order the service emits
// them. started comes first. For a Pipeline Answer, token events follow while
// the chat role streams. For an Agent Answer, one tool_call and one
// tool_result event per tool call precede the single token event; a call that
// needs a Tool Approval sends tool_approval after its tool_call and
// tool_approval_resolved before its tool_result. One citation event precedes
// done for every cited source, and done or error is terminal.
const (
	AnswerEventStarted              AnswerEventType = "started"
	AnswerEventToolCall             AnswerEventType = "tool_call"
	AnswerEventToolApproval         AnswerEventType = "tool_approval"
	AnswerEventToolApprovalResolved AnswerEventType = "tool_approval_resolved"
	AnswerEventToolResult           AnswerEventType = "tool_result"
	AnswerEventToken                AnswerEventType = "token"
	AnswerEventCitation             AnswerEventType = "citation"
	AnswerEventDone                 AnswerEventType = "done"
	AnswerEventError                AnswerEventType = "error"
)

// AnswerEvent is one Answer Event: one event of a streamed answer. Seq
// numbers the events of one answer from 1, so a client resumes with the seq
// of the last event it saw.
type AnswerEvent struct {
	Seq  int64
	Type AnswerEventType
	// Data is the event's JSON payload; the handler frames it as the data
	// line and never changes it.
	Data any
}

// AnswerSubscription is one read of an answer's buffered events: the Answer
// Events after the requested seq, a channel closed when more arrive or the
// stream ends, and whether it has ended.
type AnswerSubscription struct {
	Events []AnswerEvent
	Wait   <-chan struct{}
	Done   bool
}

// AnswerStartedEvent is the first event of a streamed answer: the answer ID a
// client uses to resume.
type AnswerStartedEvent struct {
	AnswerID uuid.UUID `json:"answer_id"`
}

// AnswerToolCallEvent is an Agent Answer's event when a tool call starts.
// Arguments is the JSON object the model passed, or the raw string when it
// was not valid JSON.
type AnswerToolCallEvent struct {
	// Step is the 1-based chat call the call came from.
	Step      int             `json:"step"`
	CallID    string          `json:"call_id"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

// AnswerToolApprovalEvent is an Agent Answer's event when an External Tool
// call is waiting for the Tool Approval that lets it run. It is sent after the
// pending approval is stored and before the turn waits, so a client that
// reconnects with Last-Event-ID replays it from the hub.
type AnswerToolApprovalEvent struct {
	ApprovalID uuid.UUID `json:"approval_id"`
	// Step is the 1-based chat call the call came from.
	Step      int             `json:"step"`
	CallID    string          `json:"call_id"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	ExpiresAt time.Time       `json:"expires_at"`
}

// AnswerToolApprovalResolvedEvent is an Agent Answer's event when a Tool
// Approval the turn waited for is settled. Status is approved, rejected or
// expired.
type AnswerToolApprovalResolvedEvent struct {
	ApprovalID uuid.UUID          `json:"approval_id"`
	CallID     string             `json:"call_id"`
	Status     ToolApprovalStatus `json:"status"`
}

// AnswerToolResultEvent is an Agent Answer's event when a tool call ends.
// Sources is never null; a call that failed has an Error and no source.
type AnswerToolResultEvent struct {
	// Step is the 1-based chat call the call came from.
	Step    int        `json:"step"`
	CallID  string     `json:"call_id"`
	Tool    string     `json:"tool"`
	Sources []Citation `json:"sources"`
	// Error is the short message the model was told, absent when the call
	// succeeded.
	Error string `json:"error,omitempty"`
}

// AnswerTokenEvent is one raw text delta from the chat role, or an Agent
// Answer's whole final text as one event. Concatenating the token events gives
// the model's full reply, before citation markers are cleaned.
type AnswerTokenEvent struct {
	Text string `json:"text"`
}

// AnswerCitationEvent is one source the answer cites: the marker in the text
// and the Chunk and Document it opens.
type AnswerCitationEvent struct {
	Marker     int       `json:"marker"`
	ChunkID    uuid.UUID `json:"chunk_id"`
	DocumentID uuid.UUID `json:"document_id"`
}

// AnswerDoneEvent is the terminal event of a successful streamed answer. The
// answer is the cleaned text, exactly as the JSON answer would return it.
type AnswerDoneEvent struct {
	Answer       string `json:"answer"`
	FinishReason string `json:"finish_reason"`
	// Debug is present only when the request set debug.
	Debug *AnswerDebug `json:"debug,omitempty"`
}

// AnswerErrorEvent is the terminal event of a failed streamed answer. Message
// is generic: the cause is logged, never sent to the client.
type AnswerErrorEvent struct {
	Message string `json:"message"`
}
