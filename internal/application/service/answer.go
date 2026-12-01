package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/phongnd2802/trelis/internal/application/repository"
	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// noSourcesAnswer is the answer, in English, when retrieval found no Chunk the
// caller can read. No chat call is made for it, so the sentence is fixed
// rather than generated.
const noSourcesAnswer = "I could not find anything you can read that answers this question."

// noSourcesAnswerVietnamese is noSourcesAnswer for a Vietnamese question, the
// language the prompt answers in and the Demo Corpus speaks.
const noSourcesAnswerVietnamese = "Tôi không tìm thấy thông tin nào bạn được phép đọc để trả lời câu hỏi này."

// noSourcesReply returns the fixed answer for a question retrieval found
// nothing for, in the question's language: Vietnamese when the query uses
// letters specific to Vietnamese, English otherwise.
func noSourcesReply(query string) string {
	if hasVietnameseLetters(query) {
		return noSourcesAnswerVietnamese
	}
	return noSourcesAnswer
}

// hasVietnameseLetters reports whether s contains a letter specific to
// Vietnamese: đ, ă, â, ê, ô, ơ, ư or a vowel carrying a tone mark. A query
// typed without diacritics such as "thue tncn" has none, so it is treated as
// English.
func hasVietnameseLetters(s string) bool {
	for _, r := range s {
		switch r {
		case 'đ', 'Đ', 'ă', 'Ă', 'ơ', 'Ơ', 'ư', 'Ư':
			return true
		}
		// â, ê and ô are in the tone-marked ranges below as well.
		if unicode.Is(unicode.Latin, r) &&
			((r >= '\u00C0' && r <= '\u00C3') ||
				(r >= '\u00C8' && r <= '\u00CA') ||
				(r >= '\u00CC' && r <= '\u00CD') ||
				(r >= '\u00D2' && r <= '\u00D5') ||
				(r >= '\u00D9' && r <= '\u00DA') ||
				r == '\u00DD' ||
				(r >= '\u00E0' && r <= '\u00E3') ||
				(r >= '\u00E8' && r <= '\u00EA') ||
				(r >= '\u00EC' && r <= '\u00ED') ||
				(r >= '\u00F2' && r <= '\u00F5') ||
				(r >= '\u00F9' && r <= '\u00FA') ||
				r == '\u00FD' ||
				(r >= '\u1EA0' && r <= '\u1EF9')) {
			return true
		}
	}
	return false
}

// answerService produces a Pipeline Answer or an Agent Answer for a question.
type answerService struct {
	retrieval interfaces.RetrievalService
	// generator is nil when models.chat is not configured, which makes an
	// answer service unavailable rather than a fixed sentence pretending a
	// model answered.
	generator interfaces.Generator
	// agent is the Agent Answer loop; nil when models.chat is not configured,
	// so mode agent answers service unavailable like a pipeline answer does.
	agent interfaces.AgentEngine
	// approvals builds the Tool Approval gate of a streamed Agent Answer; nil
	// refuses every External Tool call that needs one.
	approvals interfaces.ToolApprovalGateFactory
	// compactor prepares the Conversation History an Agent Answer carries,
	// splitting the turns kept verbatim from the older ones and compacting
	// them into one summary when they exceed the history budget.
	compactor interfaces.HistoryCompactor
	// conversations loads the Conversation History a follow-up carries and
	// records each turn of a conversation the answer belongs to.
	conversations interfaces.ConversationRepository
	// documents resolves what the caller can read now, so a withheld turn is
	// left out of the history (ADR-0004).
	documents interfaces.DocumentRepository
	// streams buffers the events of answers being generated or retained for
	// resume (ADR-0010).
	streams *answerStreamHub
	// historyMaxTurns is how many recent turns of a Conversation a follow-up
	// loads before withheld ones are dropped.
	historyMaxTurns int
	// generationTimeout bounds one streamed answer's generation.
	generationTimeout time.Duration
	// generations tracks the streamed answers still draining, so Close can
	// wait for them at shutdown.
	generations sync.WaitGroup
}

// AnswerServiceOption configures an answer service.
type AnswerServiceOption func(*answerService)

// WithHistoryMaxTurns sets how many recent turns of a Conversation a
// follow-up loads.
func WithHistoryMaxTurns(turns int) AnswerServiceOption {
	return func(s *answerService) { s.historyMaxTurns = turns }
}

// WithAgentEngine wires the Agent Answer loop. Without it, mode agent answers
// service unavailable.
func WithAgentEngine(engine interfaces.AgentEngine) AnswerServiceOption {
	return func(s *answerService) { s.agent = engine }
}

// WithToolApprovals wires Tool Approval for streamed Agent Answers. Without
// it, a streamed answer refuses every External Tool call that needs an
// approval rather than running it unapproved.
func WithToolApprovals(approvals interfaces.ToolApprovalGateFactory) AnswerServiceOption {
	return func(s *answerService) { s.approvals = approvals }
}

// WithHistoryCompactor wires the Conversation History compaction an Agent
// Answer uses. The retrieval service implements it with the same budget and
// chat call its query_rewrite stage uses.
func WithHistoryCompactor(compactor interfaces.HistoryCompactor) AnswerServiceOption {
	return func(s *answerService) { s.compactor = compactor }
}

// NewAnswerService returns the answer use case for both modes. generator may
// be nil when no chat model is configured; a pipeline answer then fails with a
// service-unavailable error before any retrieval, and without an agent engine
// mode agent fails the same way. conversations and documents may be nil only
// when no request carries a conversation_id, and an agent request with
// history needs WithHistoryCompactor. opts set how many turns of a
// Conversation a follow-up loads and wire the agent loop and its history
// compaction.
func NewAnswerService(retrieval interfaces.RetrievalService, generator interfaces.Generator,
	conversations interfaces.ConversationRepository, documents interfaces.DocumentRepository,
	opts ...AnswerServiceOption,
) interfaces.AnswerService {
	s := &answerService{
		retrieval:         retrieval,
		generator:         generator,
		conversations:     conversations,
		documents:         documents,
		streams:           newAnswerStreamHub(answerStreamRetention, answerStreamMaxEvents),
		historyMaxTurns:   types.ConversationHistoryMaxTurnsDefault,
		generationTimeout: types.AnswerGenerationTimeout,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// begin runs the steps both answer modes share before anything else:
// identify the caller and validate the request. Its errors are the ones the
// JSON answer returns unchanged, so the streamed path fails before any event
// for the same reasons.
func (s *answerService) begin(ctx context.Context, req *types.AnswerRequest) (types.Principal, error) {
	principal, err := caller(ctx)
	if err != nil {
		return types.Principal{}, err
	}
	if err := req.Validate(); err != nil {
		return types.Principal{}, apperrors.NewValidationError(err.Error())
	}
	return principal, nil
}

// prepare runs the steps a Pipeline Answer shares before generation: the
// pre-retrieval checks and then retrieval. A conversation_id the caller does
// not own is the same not-found error as an unknown one, returned before any
// retrieval or model call.
func (s *answerService) prepare(ctx context.Context, req *types.AnswerRequest) (
	types.Principal, *types.RetrievalResult, error,
) {
	principal, err := s.preparePipeline(ctx, req)
	if err != nil {
		return types.Principal{}, nil, err
	}
	retrieved, err := s.retrieval.Retrieve(ctx, &req.RetrievalRequest)
	if err != nil {
		return types.Principal{}, nil, err
	}
	return principal, retrieved, nil
}

// preparePipeline runs the Pipeline Answer steps that make no search: the
// request checks and a configured chat role. The streamed answer runs the same
// checks before opening its SSE response, and then the retrieval config's own
// role checks.
func (s *answerService) preparePipeline(ctx context.Context, req *types.AnswerRequest) (
	types.Principal, error,
) {
	principal, err := s.prepareRequest(ctx, req)
	if err != nil {
		return types.Principal{}, err
	}
	if s.generator == nil {
		return types.Principal{}, apperrors.NewServiceUnavailableError(
			"pipeline answers need models.chat to be configured")
	}
	return principal, nil
}

// prepareRequest runs the checks every answer makes before any model call:
// the caller, validation, and, when the request names a Conversation, its
// ownership and the history turns whose source Documents are readable.
func (s *answerService) prepareRequest(ctx context.Context, req *types.AnswerRequest) (
	types.Principal, error,
) {
	principal, err := s.begin(ctx, req)
	if err != nil {
		return types.Principal{}, err
	}
	// Ownership comes before either chat-role check, so a foreign
	// Conversation is the same 404 whether or not models.chat is configured.
	if req.ConversationID != nil {
		if err := s.loadHistory(ctx, principal.ID, req); err != nil {
			return types.Principal{}, err
		}
	}
	return principal, nil
}

// prepareAgent runs the steps an Agent Answer shares before its first chat
// call: the checks that make no model call and then the Conversation History
// compaction. Agent mode retrieves nothing up front; the chunk_search tool
// does that when the model asks for it.
func (s *answerService) prepareAgent(ctx context.Context, req *types.AnswerRequest) (
	types.Principal, *types.CompactedHistory, error,
) {
	principal, err := s.prepareAgentBeforeModel(ctx, req)
	if err != nil {
		return types.Principal{}, nil, err
	}
	if len(req.History) == 0 {
		return principal, nil, nil
	}
	history, err := s.compactor.CompactHistory(ctx, req.History)
	if err != nil {
		return types.Principal{}, nil, err
	}
	return principal, history, nil
}

// prepareAgentBeforeModel runs the Agent Answer checks that make no model
// call: the request checks, the agent loop, which is wired only when
// models.chat is configured, and the compactor a non-empty history needs. A
// streamed answer runs these before opening its SSE response and leaves the
// compaction to the stream.
func (s *answerService) prepareAgentBeforeModel(ctx context.Context, req *types.AnswerRequest) (
	types.Principal, error,
) {
	principal, err := s.prepareRequest(ctx, req)
	if err != nil {
		return types.Principal{}, err
	}
	if s.agent == nil {
		return types.Principal{}, apperrors.NewServiceUnavailableError(
			"agent answers need models.chat to be configured")
	}
	// Compaction has no safe fallback: without it the first chat call would
	// carry more history than the configured budget allows.
	if s.compactor == nil && len(req.History) > 0 {
		return types.Principal{}, errors.New(
			"agent answers with Conversation History need WithHistoryCompactor to be configured")
	}
	return principal, nil
}

// loadHistory checks that principalID owns req's Conversation and fills
// req.History with its recent turns whose source Documents are all readable
// now, oldest first. The last historyMaxTurns are loaded first and withheld
// turns are then dropped, so a follow-up may carry fewer when an earlier
// answer is no longer readable. An unknown or foreign Conversation is the one
// not-found error the routes answer, so its existence never leaks.
func (s *answerService) loadHistory(ctx context.Context, principalID uuid.UUID, req *types.AnswerRequest) error {
	if _, err := s.conversations.GetConversation(ctx, principalID, *req.ConversationID); err != nil {
		if errors.Is(err, repository.ErrConversationNotFound) {
			return errConversationNotFound()
		}
		return err
	}
	turns, err := s.conversations.ListRecentConversationTurns(ctx, *req.ConversationID, s.historyMaxTurns)
	if err != nil {
		return err
	}
	readable, err := readableDocumentSet(ctx, s.documents, principalID)
	if err != nil {
		return err
	}
	withholdUnreadableTurns(turns, readable)
	req.History = make([]types.ConversationTurn, 0, len(turns))
	for _, turn := range turns {
		if turn.Withheld {
			continue
		}
		req.History = append(req.History, turn)
	}
	return nil
}

// recordTurn appends req's question and the cleaned answer to its
// Conversation, with rewrittenQuery when a query rewrite ran and
// sourceDocumentIDs, the distinct Documents the turn depends on. A request
// without a conversation_id records nothing. The insert matches only the
// Conversation's owner; any failure is the caller's 500, since ownership was
// already checked before retrieval or the first agent call.
func (s *answerService) recordTurn(ctx context.Context, principalID uuid.UUID, req *types.AnswerRequest,
	sourceDocumentIDs []uuid.UUID, rewrittenQuery *string, answer string,
) error {
	if req.ConversationID == nil {
		return nil
	}
	turn := &types.ConversationTurn{
		ConversationID:    *req.ConversationID,
		Question:          req.Query,
		SourceDocumentIDs: sourceDocumentIDs,
		Answer:            answer,
	}
	if rewrittenQuery != nil {
		rewritten := *rewrittenQuery
		turn.RewrittenQuery = &rewritten
	}
	if _, err := s.conversations.InsertConversationTurn(ctx, principalID, turn); err != nil {
		return fmt.Errorf("record turn of conversation %s: %w", *req.ConversationID, err)
	}
	return nil
}

// recordPipelineTurn records a Pipeline Answer's turn, deriving its source
// Documents and rewritten query from what retrieval returned.
func (s *answerService) recordPipelineTurn(ctx context.Context, principalID uuid.UUID,
	req *types.AnswerRequest, retrieved *types.RetrievalResult, answer string,
) error {
	return s.recordTurn(ctx, principalID, req,
		turnSourceDocumentIDs(retrieved, req.History), retrieved.RewrittenQuery, answer)
}

// sourceDocumentIDs returns the distinct Document IDs of every retrieved
// result, in first-appearance order. It covers every result, not only the
// cited ones, because the answer was generated from them all.
func sourceDocumentIDs(results []types.RetrievedChunk) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(results))
	seen := make(map[uuid.UUID]struct{}, len(results))
	for _, result := range results {
		if _, ok := seen[result.DocumentID]; ok {
			continue
		}
		seen[result.DocumentID] = struct{}{}
		ids = append(ids, result.DocumentID)
	}
	return ids
}

// turnSourceDocumentIDs returns the distinct Documents a Pipeline Answer's
// recorded turn depends on. It starts with this turn's retrieved Documents.
// When a rewrite ran, the rewritten query was built from the history answers,
// so their source Documents are inherited too; without a rewrite the history
// never reached the turn. Withheld history turns are already absent from
// history and contribute nothing. Compacted turns stay in req.History —
// compaction is computed per request inside retrieval and never rewrites it —
// so the summary's sources are inherited as well.
func turnSourceDocumentIDs(retrieved *types.RetrievalResult, history []types.ConversationTurn) []uuid.UUID {
	ids := sourceDocumentIDs(retrieved.Results)
	if retrieved.RewrittenQuery == nil {
		return ids
	}
	return appendHistorySourceDocumentIDs(ids, history)
}

// agentTurnSourceDocumentIDs returns the distinct Documents an Agent Answer's
// recorded turn depends on: every source a tool surfaced, then the source
// Documents of every history turn the agent saw. Compacted turns stay in
// req.History, so the summary's sources are inherited as well.
func agentTurnSourceDocumentIDs(sources []types.RetrievedChunk,
	history []types.ConversationTurn,
) []uuid.UUID {
	return appendHistorySourceDocumentIDs(sourceDocumentIDs(sources), history)
}

// appendHistorySourceDocumentIDs appends every history turn's source
// Documents to ids that is not already there, in first-appearance order.
func appendHistorySourceDocumentIDs(ids []uuid.UUID, history []types.ConversationTurn) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		seen[id] = struct{}{}
	}
	for _, turn := range history {
		for _, id := range turn.SourceDocumentIDs {
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	return ids
}

// answerSpanName is the span name for one answer mode. A Pipeline Answer and
// an Agent Answer are different work, so they get different names.
func answerSpanName(mode types.AnswerMode) string {
	if mode == types.AnswerModeAgent {
		return "agent answer"
	}
	return "answer"
}

// startAnswerSpan opens the one span every answer path shares: the JSON
// Pipeline and Agent Answer and both streamed generations. The mode attribute
// says which work it is, and a Conversation becomes Langfuse's session.
func startAnswerSpan(ctx context.Context, mode types.AnswerMode,
	conversationID *uuid.UUID,
) (context.Context, trace.Span) {
	ctx, span := tracing.Start(ctx, answerSpanName(mode),
		attribute.String("trelis.answer.mode", string(mode)))
	if conversationID != nil {
		tracing.Session(span, conversationID.String())
	}
	return ctx, span
}

// Answer validates req and, for the default pipeline mode, retrieves through
// the retrieval service (whose errors pass through unchanged) and calls the
// chat role once with the numbered sources and the question. It keeps only
// the citation markers that name a retrieved source and answers each cited
// source once, in order of first appearance. With nothing retrieved it
// answers a fixed sentence in the question's language and makes no chat call.
// With mode agent it runs the Agent Answer loop instead, carrying the
// Conversation History into its chat messages. When req.Debug is set the
// result also carries the Chunks the answer used, the trace and the token
// usage of every model call the answer made, including a history compaction,
// query rewrite or decomposition. A request in a Conversation records this
// question and the cleaned answer as its next turn.
func (s *answerService) Answer(ctx context.Context, req *types.AnswerRequest) (result *types.AnswerResult, err error) {
	if req.Mode == types.AnswerModeAgent {
		return s.answerAgent(ctx, req)
	}
	requestSpan := tracing.RequestSpan(ctx)
	ctx, span := startAnswerSpan(ctx, types.AnswerModePipeline, req.ConversationID)
	defer func() { tracing.End(span, err) }()
	tracing.RequestInput(requestSpan, req.Query)
	tracing.AnswerInput(span, req.Query)
	principal, retrieved, err := s.prepare(ctx, req)
	if err != nil {
		return nil, err
	}

	var (
		answer       = noSourcesReply(req.Query)
		citations    = []types.Citation{}
		finishReason string
		usage        types.TokenUsage
		trace        = retrieved.Trace
	)
	if len(retrieved.Results) > 0 {
		turns, err := answerTurns(retrieved.Query, retrieved.Results)
		if err != nil {
			return nil, fmt.Errorf("build pipeline answer prompt: %w", err)
		}
		start := time.Now()
		reply, err := s.generator.Generate(tracing.WithPrompt(ctx, promptAnswer), turns)
		duration := time.Since(start)
		if err != nil {
			return nil, fmt.Errorf("generate pipeline answer: %w", err)
		}
		if reply == nil {
			return nil, errors.New("generate pipeline answer: the chat model returned no reply")
		}
		parsed, markers := parseCitations(reply.Content, len(retrieved.Results))
		answer = parsed
		citations = citationList(markers, retrieved.Results)
		finishReason = reply.FinishReason
		usage = reply.Usage
		trace = append(slices.Clone(trace), types.TraceStep{
			Step:          types.TraceStepGenerate,
			DurationMS:    duration.Milliseconds(),
			Model:         s.generator.GetModelName(),
			ResponseModel: reply.ResponseModel,
		})
	}
	if err := s.recordPipelineTurn(ctx, principal.ID, req, retrieved, answer); err != nil {
		return nil, err
	}
	tracing.RequestOutput(requestSpan, answer)
	tracing.AnswerOutput(span, answer)

	result = &types.AnswerResult{
		Answer:       answer,
		Citations:    citations,
		FinishReason: finishReason,
	}
	if req.Debug {
		result.Debug = &types.AnswerDebug{
			Results: retrieved.Results,
			Trace:   trace,
			Usage:   usage.Add(retrieved.ChatUsage),
		}
	}
	return result, nil
}

// answerAgent runs the Agent Answer loop: the chat role decides which tools
// to call, the loop numbers every Chunk they surface, and the final text is
// cleaned like a Pipeline Answer's against those sources. It makes no
// up-front retrieval, and a request in a Conversation records this question
// and answer as its next turn, with the Documents the tools and the history
// depend on.
func (s *answerService) answerAgent(ctx context.Context, req *types.AnswerRequest) (result *types.AnswerResult, err error) {
	requestSpan := tracing.RequestSpan(ctx)
	ctx, span := startAnswerSpan(ctx, types.AnswerModeAgent, req.ConversationID)
	defer func() { tracing.End(span, err) }()
	tracing.RequestInput(requestSpan, req.Query)
	tracing.AnswerInput(span, req.Query)
	principal, history, err := s.prepareAgent(ctx, req)
	if err != nil {
		return nil, err
	}
	// A JSON answer has no channel for an approval request, so it offers only
	// the tools that never need one.
	turn, err := s.agent.Begin(ctx, req, history, false)
	if err != nil {
		return nil, fmt.Errorf("start agent answer: %w", err)
	}
	agentResult, err := turn.Run(ctx, nil, nil)
	if err != nil {
		return nil, fmt.Errorf("run agent answer: %w", err)
	}
	result = agentAnswerResult(agentResult, req.Debug)
	if err := s.recordTurn(ctx, principal.ID, req,
		agentTurnSourceDocumentIDs(agentResult.Sources, req.History), nil, result.Answer); err != nil {
		return nil, err
	}
	tracing.RequestOutput(requestSpan, result.Answer)
	tracing.AnswerOutput(span, result.Answer)
	return result, nil
}

// agentAnswerResult cleans an Agent Answer's final text with its numbered
// sources, exactly as a Pipeline Answer is cleaned, and builds the JSON
// result. debug adds the source Chunks, the agent trace and the usage of
// every chat call the turn made.
func agentAnswerResult(result *types.AgentResult, debug bool) *types.AnswerResult {
	answer, markers := parseCitations(result.Answer, len(result.Sources))
	return &types.AnswerResult{
		Answer:       answer,
		Citations:    citationList(markers, result.Sources),
		FinishReason: result.FinishReason,
		Debug:        agentAnswerDebug(result, debug),
	}
}

// agentAnswerDebug is the debug object of an Agent Answer: the source Chunks
// the tools surfaced, the agent trace and the usage of every chat call,
// including a Conversation History compaction, the forced final call and the
// retrieval calls tools made. It is nil when the request did not ask for
// debug.
func agentAnswerDebug(result *types.AgentResult, debug bool) *types.AnswerDebug {
	if !debug {
		return nil
	}
	return &types.AnswerDebug{
		Results: result.Sources,
		Trace:   result.Trace,
		Usage:   result.Usage,
	}
}
