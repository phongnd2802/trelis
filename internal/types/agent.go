package types

import "encoding/json"

// AgentMaxStepsDefault is how many chat calls may offer tools when a request
// leaves agent.max_steps at its default.
const AgentMaxStepsDefault = 8

// AgentToolCall is one tool call an Agent Answer makes: the JSON arguments
// the model produced and the answer request's retrieval settings, which a
// search tool runs with.
type AgentToolCall struct {
	// Arguments is the JSON object the model passed to the tool.
	Arguments json.RawMessage
	// TopK and RetrievalConfig are the answer request's, so chunk_search
	// searches with exactly what the request asked for.
	TopK            *int
	RetrievalConfig *RetrievalConfig
}

// AgentToolResult is what one tool call found: the text the model reads
// besides the numbered sources, the Chunks the call surfaced, and the token
// usage of any model call the tool made.
type AgentToolResult struct {
	// Text is the tool's own result text, without source numbering; the loop
	// appends every Source with its marker.
	Text string
	// Sources are the Chunks the tool surfaced, in the order to number them.
	// They never contain a Chunk the caller cannot read.
	Sources []RetrievedChunk
	// Usage is the token accounting of a model call the tool made, e.g. a
	// retrieval query rewrite.
	Usage TokenUsage
}

// AgentToolError is a tool failure the model is told about, after which the
// loop continues: bad arguments, an unknown tool, a Document that is not
// readable and a retrieval validation error are all this kind of failure.
type AgentToolError struct {
	// Message is the failure the client sees in the tool_result event.
	Message string
	// ModelText, when set, is what the model reads in the tool message
	// instead of Message. An External Tool sets it to its wrapped result so
	// the model still sees the server's error while the event stays short.
	ModelText string
}

// Error implements error.
func (e *AgentToolError) Error() string { return e.Message }

// AgentEvent is one step event an agent turn emits before its answer: a
// tool_call or tool_result event with the payload the stream stores.
type AgentEvent struct {
	Type AnswerEventType
	Data any
}

// AgentResult is what one Agent Answer produced: the model's final text
// before citation cleaning, every source a tool surfaced in marker order, the
// chat model's finish reason, and the trace and usage of the whole turn.
type AgentResult struct {
	Answer       string
	Sources      []RetrievedChunk
	FinishReason string
	Trace        []TraceStep
	Usage        TokenUsage
}
