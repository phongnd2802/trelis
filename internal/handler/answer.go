package handler

import (
	"net/http"
	"time"

	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// AnswerHandler processes HTTP requests that answer a question from the
// Documents the caller can read.
type AnswerHandler struct {
	service interfaces.AnswerService
	// streamKeepalive is how long an idle answer stream waits before writing
	// a comment frame. Zero uses defaultAnswerStreamKeepalive; tests set it
	// through WithAnswerStreamKeepalive.
	streamKeepalive time.Duration
}

// AnswerHandlerOption configures an AnswerHandler.
type AnswerHandlerOption func(*AnswerHandler)

// NewAnswerHandler creates a new Pipeline Answer handler. opts set the answer
// stream timings.
func NewAnswerHandler(service interfaces.AnswerService, opts ...AnswerHandlerOption) *AnswerHandler {
	h := &AnswerHandler{service: service}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// Answer answers POST /answer with a Pipeline Answer or an Agent Answer. In
// the default pipeline mode it retrieves the Documents the caller can read
// and asks models.chat for one answer that cites the retrieved Chunks. In
// agent mode the chat role decides, step by step, which tools to call
// (chunk_search and document_read) before it answers; no retrieval runs up
// front, and every Chunk a tool surfaces becomes a numbered source. debug
// also returns the Chunks the answer used, the trace and the token usage. A
// caller who can read nothing gets the fixed no-source answer in pipeline
// mode, never a 404, so the answer reveals nothing about what exists. When
// Accept names text/event-stream the answer is a Server-Sent Events stream
// instead of the JSON envelope: started, an Answer Event of type progress as
// each retrieval and generation step starts, finishes or fails, pipeline
// tokens or agent tool_call and tool_result events, one citation event per
// cited source, then a terminal done (or error) event. An agent chat call is
// the think step of a progress Answer Event, not an event type of its own.
// Retrieval, compaction and the chat calls run inside the stream, so a
// provider rejection there is the error event; only the checks before it
// answer JSON.
//
//	@Summary		Answer a question from readable Documents
//	@Description	Retrieves or, with mode agent, lets the chat role call tools, then answers with citations. mode is "pipeline" (default) or "agent"; any other value is 400. Pipeline mode retrieves the Documents the caller can read, then asks models.chat for one answer that cites the retrieved Chunks. Sources are numbered [1]..[n] in retrieval order; each claim is cited with its source numbers in square brackets, the answer text keeps the valid markers, and citations lists each cited source once in order of first appearance. A marker outside 1..n is removed from the text and never cited; a marker inside Markdown code or a Markdown link is left untouched and never cited. When retrieval finds nothing the pipeline answer is a fixed sentence in the question's language and no chat call is made. Agent mode runs a ReAct loop: each step is one non-streaming chat call with the chunk_search and document_read tools offered; a call without tool calls is the final answer. Every distinct Chunk a tool returns becomes the next source number in first-appearance order, and a Chunk returned again keeps its number; the final answer is cleaned against those sources exactly as a pipeline answer is. agent.max_steps (default 8, 1..20) bounds the tool-offering steps; when every one of them asked for tools, one more call with no tools offered asks for an answer from what was found, and finish_reason is "max_steps". Tools run as the caller, so they never return a Chunk they cannot read; document_read answers "document not found" for an unknown Document and one the caller cannot read. After a streamed agent answer reads a Restricted Document, one whose Access List does not include everyone, either from a tool's sources or from the Conversation History it carries, External Tools are blocked for the rest of that answer: later chat calls do not offer them, a call the model still makes is refused before any Tool Approval, its tool_result error says so, and its tool_call trace step carries "blocked":"restricted_document"; Documents open to everyone never block a call. debug adds the Chunks the answer used (exactly as POST /retrieve answers them for pipeline mode, the tool sources for agent mode), the trace (pipeline: retrieval steps and a final generate step; agent: a leading compact_history step when history was compacted, an agent_step per chat call and a tool_call step per tool call) and the token usage of every model call, including a history compaction, query rewrite, decomposition, hypothetical answer or agent tool retrieval. With conversation_id, the Conversation's last conversation.history_max_turns turns (default 50) are carried into retrieval for a pipeline answer or into the agent's chat messages for an agent answer, and this question and the cleaned answer are recorded as its next turn; naming query_rewrite rewrites a follow-up into one standalone query before any technique searches, and when the turns kept verbatim would exceed conversation.history_budget runes (the latest is always kept), it first compacts the older turns into one summary, recorded as a compact_history step before rewrite_query; an agent answer compacts the same history before its first chat call, and its compaction is the first trace step; the raw question is still what the no-source answer and the recorded turn keep. Naming query_decomposition splits the question into sub-questions before any technique searches, with or without a conversation_id. Naming hyde writes a hypothetical answer for dense retrieval to embed instead of the question, with or without a conversation_id. The Conversation must belong to the caller: an unknown or foreign id is 404 before any retrieval or model call. Without conversation_id the answer has no history and records nothing. With Accept: text/event-stream the answer streams Answer Events as Server-Sent Events instead: id is the per-answer seq and event is started {"answer_id"}, then an Answer Event of type progress {"step","status","detail"?} as each step starts (status "started"), finishes ("finished") or fails ("failed"): compact_history; rewrite_query, whose finished detail is {"query"}; decompose_query, whose finished detail is {"sub_questions"}; hyde; search for each technique run, with detail {"technique"} on every status and {"sources"} on finished, the number of matches that technique returned; rerank, whose finished detail is {"sources"}, the number of Chunks kept after the cut to top_k, which is what the answer uses; and generate; an agent chat call is not an event type of its own, but the think step of a progress Answer Event, with detail {"step"} (the 1-based chat call) on started, finished and failed, and its chunk_search tool reports the search it runs the same way. A failed step keeps only the field that identifies it, the technique on search and the step on think. Then in pipeline mode token {"text"} per model delta or in agent mode tool_call {"step","call_id","tool","arguments"}, tool_approval {"approval_id","step","call_id","tool","arguments","expires_at"} and tool_approval_resolved {"approval_id","call_id","status"} when an External Tool call needs a Tool Approval, and tool_result {"step","call_id","tool","sources","error"?} per call, then one token event carrying the agent's final answer and citation {"marker","chunk_id","document_id"} per cited source, then done {"answer","finish_reason","debug"?}; an error {"message"} replaces done when a retrieval or generation step fails after the stream opened or the turn cannot be recorded, and both are terminal. Only a streamed agent answer offers External Tools, because a JSON answer has no channel to ask for an approval. Retrieval, the history compaction and the chat calls run inside the stream, so a model provider's rejection of any of them is the terminal error event, never a JSON 502. A dropped client resumes at GET /answers/{answer_id}/events with Last-Event-ID. Malformed JSON, unknown fields, invalid values and the retrieval rules are 400, and so is an unknown mode; a body over 64 KiB is 413; without models.chat the route answers 503 before any retrieval or chat call, and retrieval's own 503 (models.embedding for dense, models.rerank for rerank, models.chat for query rewrite, decomposition or hyde) is checked before the stream opens too. In a JSON answer a model provider's rejection of a retrieval or chat call is 502 and names the model role in its message, and any other model failure is a generic 500; in a streamed answer both arrive as the terminal error event, the provider rejection with its role-naming message and any other failure with the generic one. Every failure before the stream opens answers the JSON error before the SSE headers.
//	@Tags			answering
//	@Accept			json
//	@Produce		json
//	@Produce		text/event-stream
//	@Security		bearerAuth
//	@Param			request	body		types.AnswerRequest	true	"The query, whether to run the pipeline or the agent, how many Chunks to retrieve, which Retrieval Techniques to run, the Conversation to continue and whether to return the debug object"
//	@Success		200		{object}	handler.DataResponse{data=types.AnswerResult}	"The JSON answer when Accept does not ask for text/event-stream; otherwise Server-Sent Events: started, an Answer Event of type progress per step, pipeline token... or agent tool_call/tool_result..., then citation... and done or error. An agent chat call is the think step of a progress Answer Event, not an event type of its own"
//	@Failure		400		{object}	handler.ErrorResponse	"Body that is not one JSON object, an unknown field or wrong value type, a blank or too-long query, an out-of-range top_k, an invalid retrieval_config or an unknown mode"
//	@Failure		401		{object}	router.ErrorResponse	"Missing or invalid API key"
//	@Failure		404		{object}	handler.ErrorResponse	"The conversation_id is unknown or belongs to another Principal; answered before any retrieval or model call"
//	@Failure		413		{object}	handler.ErrorResponse	"Request body larger than 64 KiB"
//	@Failure		500		{object}	handler.ErrorResponse	"Internal server error in a JSON answer, including a Conversation turn that could not be recorded or an agent tool failing for a reason that is not the caller's; a streamed answer reports such a failure as its terminal error event. A failed API key check answers the router's error body instead"
//	@Failure		502		{object}	handler.ErrorResponse	"A model provider rejected a JSON answer's retrieval or chat call because of its credentials, credit, permission or rate limit (an embedding, rerank or chat status 401, 402, 403 or 429); the message names the model role, never the provider's body. A streamed answer carries that role-naming message in its terminal error event instead"
//	@Failure		503		{object}	handler.ErrorResponse	"models.chat is not configured, or retrieval is unavailable (models.embedding for dense, models.rerank for rerank, models.chat for query rewrite, decomposition or hyde); answered before the stream opens"
//	@Router			/answer [post]
func (h *AnswerHandler) Answer(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, jsonBodyLimit)
	req, appErr := decodeJSONRequest[types.AnswerRequest](r)
	if appErr != nil {
		writeError(w, r, appErr)
		return
	}
	if wantsEventStream(r) {
		answerID, err := h.service.StartAnswerStream(r.Context(), req)
		if err != nil {
			writeError(w, r, err)
			return
		}
		h.streamAnswerEvents(w, r, answerID, 0)
		return
	}
	result, err := h.service.Answer(r.Context(), req)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeData(r.Context(), w, http.StatusOK, result)
}
