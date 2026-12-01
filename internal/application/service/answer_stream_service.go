package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"

	apperrors "github.com/phongnd2802/trelis/internal/errors"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/shutdown"
	"github.com/phongnd2802/trelis/internal/tracing"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

const (
	// answerStreamErrorMessage is the one client-facing message for a failed
	// streamed answer. The cause goes to the log, never into the event.
	answerStreamErrorMessage = "The answer could not be completed. Please try again."
)

// errAnswerStreamEnded marks a generation whose stream ended before it could
// deliver its terminal event. It is the span's fixed failure cause; it never
// reaches the client, which gets answerStreamErrorMessage.
var errAnswerStreamEnded = errors.New("answer stream ended before the answer finished")

// StartAnswerStream validates req, and in the default pipeline mode checks the
// Conversation and that every model role the request names is configured,
// before creating the answer's hub entry. Retrieval itself then runs inside
// the stream, so the SSE response opens at once and every step can report
// progress; a failure there, a provider rejection included, ends the stream
// with the terminal error event. With mode agent the history compaction and
// the first chat call run inside the stream too. The turn is drained in the
// background and the answer ID whose events AnswerEvents streams is returned.
//
// Generation does not inherit the request's cancellation: a client that drops
// after the first token must not stop it, or a resume would find a truncated
// answer. It keeps the request's values, including the router's shutdown
// notice, so the process shutdown still cancels it, and it is bounded by
// types.AnswerGenerationTimeout.
func (s *answerService) StartAnswerStream(ctx context.Context, req *types.AnswerRequest) (uuid.UUID, error) {
	if req.Mode == types.AnswerModeAgent {
		return s.startAgentStream(ctx, req)
	}
	principal, err := s.prepareStream(ctx, req)
	if err != nil {
		return uuid.Nil, err
	}
	// The request span is still open here; a streamed answer's own span ends
	// after it, so the trace list gets the question from this observation.
	tracing.RequestInput(tracing.RequestSpan(ctx), req.Query)

	id := s.streams.start(principal.ID)
	genCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.generationTimeout)
	// A child of the request span, not a link: the generation outlives the
	// request, and OpenTelemetry allows a child to end after its parent has
	// ended; Langfuse then renders the detached generation inside its request.
	genCtx, span := startAnswerSpan(genCtx, types.AnswerModePipeline, req.ConversationID)
	tracing.AnswerInput(span, req.Query)
	stopWatching := watchShutdown(genCtx, cancel)
	genCtx = types.WithProgress(genCtx, s.progressObserver(id))
	s.generations.Add(1)
	go func() {
		defer s.generations.Done()
		defer cancel()
		defer stopWatching()
		var spanErr error
		defer func() { tracing.End(span, spanErr) }()
		spanErr = s.generatePipeline(genCtx, id, principal.ID, req)
	}()
	return id, nil
}

// prepareStream runs the checks a streamed Pipeline Answer still answers as
// JSON before its SSE response: the caller, validation, the Conversation's
// ownership and history, a configured chat role, and the retrieval config's
// own role checks. Every model call and the search itself then run inside the
// stream.
func (s *answerService) prepareStream(ctx context.Context, req *types.AnswerRequest) (types.Principal, error) {
	principal, err := s.preparePipeline(ctx, req)
	if err != nil {
		return types.Principal{}, err
	}
	if err := s.retrieval.CheckConfig(&req.RetrievalRequest); err != nil {
		return types.Principal{}, err
	}
	return principal, nil
}

// generatePipeline drains one streamed Pipeline Answer: it retrieves, answers
// the fixed no-source sentence when nothing was found, or opens the chat
// stream and drains it. Every failure here ends the stream with the terminal
// error event, a provider rejection included, carrying the same message the
// JSON answer's 502 has. Failure is logged once where it becomes the error
// event; content never reaches the log.
func (s *answerService) generatePipeline(ctx context.Context, id, principalID uuid.UUID,
	req *types.AnswerRequest,
) error {
	defer s.streams.finish(id)
	retrieved, err := s.retrieval.Retrieve(ctx, &req.RetrievalRequest)
	if err != nil {
		cause := fmt.Errorf("retrieve for streamed pipeline answer: %w", err)
		s.failOrStop(ctx, id, cause)
		return cause
	}
	if len(retrieved.Results) == 0 {
		return s.finishNoSources(ctx, id, principalID, req, retrieved)
	}

	start := time.Now()
	progress := types.StartProgress(ctx, types.AnswerProgressStepGenerate, nil)
	turns, err := answerTurns(retrieved.Query, retrieved.Results)
	if err != nil {
		progress.Fail()
		cause := fmt.Errorf("build streamed pipeline answer prompt: %w", err)
		s.failOrStop(ctx, id, cause)
		return cause
	}
	stream, err := s.generator.GenerateStream(tracing.WithPrompt(ctx, promptAnswer), turns)
	if err != nil {
		progress.Fail()
		cause := fmt.Errorf("open streamed pipeline answer: %w", err)
		s.failOrStop(ctx, id, cause)
		return cause
	}
	return s.generate(ctx, id, principalID, retrieved, stream, start, progress, req)
}

// progressObserver appends each Answer Event of type progress to answerID's
// stream, so a client sees what the answer is doing before its first token. An
// append after the stream ended or reached its event cap is ignored, as for
// every other event.
func (s *answerService) progressObserver(id uuid.UUID) types.AnswerProgressObserver {
	return func(event types.AnswerProgressEvent) {
		s.streams.append(id, types.AnswerEventProgress, event)
	}
}

// startAgentStream validates req and checks the Conversation and the agent
// wiring before creating the answer's hub entry. The history compaction and
// the Agent Answer's first chat call then run inside the stream, so the SSE
// response opens at once and those failures, a provider rejection included,
// end it with the terminal error event. It drains the rest of the loop in the
// background.
func (s *answerService) startAgentStream(ctx context.Context, req *types.AnswerRequest) (uuid.UUID, error) {
	principal, err := s.prepareAgentBeforeModel(ctx, req)
	if err != nil {
		return uuid.Nil, err
	}
	tracing.RequestInput(tracing.RequestSpan(ctx), req.Query)

	id := s.streams.start(principal.ID)
	genCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.generationTimeout)
	// A child of the request span, as in StartAnswerStream: the agent loop
	// outlives the request, and the trace keeps the detached generation under
	// the request that started it.
	genCtx, span := startAnswerSpan(genCtx, types.AnswerModeAgent, req.ConversationID)
	tracing.AnswerInput(span, req.Query)
	stopWatching := watchShutdown(genCtx, cancel)
	genCtx = types.WithProgress(genCtx, s.progressObserver(id))
	var gate interfaces.ToolApprovalGate
	if s.approvals != nil {
		gate = s.approvals.Gate(principal.ID, id, req.ConversationID)
	}
	s.generations.Add(1)
	go func() {
		defer s.generations.Done()
		defer cancel()
		defer stopWatching()
		var spanErr error
		defer func() { tracing.End(span, spanErr) }()
		spanErr = s.generateAgentStream(genCtx, id, principal.ID, req, gate)
	}()
	return id, nil
}

// generateAgentStream runs the Agent Answer steps that moved inside the
// stream: the Conversation History compaction leading the turn, the first chat
// call, and then the rest of the loop. A failure here ends the stream with the
// terminal error event.
func (s *answerService) generateAgentStream(ctx context.Context, id, principalID uuid.UUID,
	req *types.AnswerRequest, gate interfaces.ToolApprovalGate,
) error {
	var history *types.CompactedHistory
	if len(req.History) > 0 {
		var err error
		history, err = s.compactor.CompactHistory(ctx, req.History)
		if err != nil {
			cause := fmt.Errorf("prepare streamed agent answer: %w", err)
			s.failOrStop(ctx, id, cause)
			return cause
		}
	}
	turn, err := s.agent.Begin(ctx, req, history, true)
	if err != nil {
		cause := fmt.Errorf("start streamed agent answer: %w", err)
		s.failOrStop(ctx, id, cause)
		return cause
	}
	return s.generateAgent(ctx, id, principalID, turn, gate, req)
}

// generateAgent drains one agent turn into the hub: tool_call, tool_approval,
// tool_approval_resolved and tool_result events as the tools run, then the
// final answer as one token event, one citation event per cited source, and
// the terminal done (or error) event. When the request belongs to a
// Conversation the turn is recorded before the answer events, so a failed
// record ends the stream with the generic error and no done, as the pipeline
// stream does. Failure is logged here, once, where it becomes the error event;
// content never reaches the log. When an append finds the stream already
// ended, the turn's context is cancelled so no more chat or tool calls run.
func (s *answerService) generateAgent(ctx context.Context, id, principalID uuid.UUID,
	turn interfaces.AgentTurn, gate interfaces.ToolApprovalGate, req *types.AnswerRequest,
) error {
	defer s.streams.finish(id)

	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	var stopped atomic.Bool
	result, err := turn.Run(runCtx, gate, func(event types.AgentEvent) {
		if s.streams.append(id, event.Type, event.Data) {
			return
		}
		stopped.Store(true)
		stopRun()
	})
	if stopped.Load() {
		return errAnswerStreamEnded
	}
	if err != nil {
		cause := fmt.Errorf("run streamed agent answer: %w", err)
		s.failOrStop(ctx, id, cause)
		return cause
	}
	answer, markers := parseCitations(result.Answer, len(result.Sources))
	traceAnswer(ctx, answer)
	if err := s.recordTurn(ctx, principalID, req,
		agentTurnSourceDocumentIDs(result.Sources, req.History), nil, answer); err != nil {
		s.failRecordTurn(ctx, id, req, err)
		return err
	}
	if !s.streams.append(id, types.AnswerEventToken, types.AnswerTokenEvent{Text: result.Answer}) {
		return errAnswerStreamEnded
	}
	for _, citation := range citationList(markers, result.Sources) {
		if !s.streams.append(id, types.AnswerEventCitation, types.AnswerCitationEvent(citation)) {
			return errAnswerStreamEnded
		}
	}
	if !s.streams.append(id, types.AnswerEventDone, types.AnswerDoneEvent{
		Answer:       answer,
		FinishReason: result.FinishReason,
		Debug:        agentAnswerDebug(result, req.Debug),
	}) {
		return errAnswerStreamEnded
	}
	return nil
}

// finishNoSources emits the fixed no-source answer without calling the chat
// role: one token and done, after the retrieval progress that found nothing.
// It records the turn before done, and ends with the error event instead when
// the record fails.
func (s *answerService) finishNoSources(ctx context.Context, id, owner uuid.UUID, req *types.AnswerRequest,
	retrieved *types.RetrievalResult,
) error {
	answer := noSourcesReply(req.Query)
	traceAnswer(ctx, answer)
	if !s.streams.append(id, types.AnswerEventToken, types.AnswerTokenEvent{Text: answer}) {
		return errAnswerStreamEnded
	}
	if err := s.recordPipelineTurn(ctx, owner, req, retrieved, answer); err != nil {
		s.failRecordTurn(ctx, id, req, err)
		return err
	}
	if !s.streams.append(id, types.AnswerEventDone, types.AnswerDoneEvent{
		Answer: answer,
		Debug:  answerDebug(retrieved, types.TraceStep{}, types.TokenUsage{}, req.Debug),
	}) {
		return errAnswerStreamEnded
	}
	return nil
}

// AnswerEvents returns the Answer Events of answerID after afterSeq. Only the
// Principal who started the answer may read them; any other caller gets the
// same not-found error as for an unknown or expired ID.
func (s *answerService) AnswerEvents(ctx context.Context, answerID uuid.UUID, afterSeq int64) (types.AnswerSubscription, error) {
	principal, err := caller(ctx)
	if err != nil {
		return types.AnswerSubscription{}, err
	}
	return s.streams.subscribe(answerID, principal.ID, afterSeq)
}

// Close waits until the answer generation goroutines finish or ctx ends, so a
// shutting-down process does not return while they still run.
func (s *answerService) Close(ctx context.Context) error {
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		s.generations.Wait()
	}()
	select {
	case <-finished:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// answerReply is what one drained chat stream produced, for finishAnswer.
type answerReply struct {
	text          string
	finishReason  string
	usage         types.TokenUsage
	responseModel string
	duration      time.Duration
}

// traceAnswer records text as the answer trace's output. Every streamed path
// runs with the answer span active in ctx, so the helper reads that span; a
// context without one makes it a no-op.
func traceAnswer(ctx context.Context, text string) {
	tracing.AnswerOutput(trace.SpanFromContext(ctx), text)
}

// generate drains one open chat stream into the hub. It reports generate as
// started before the call and finished once the stream drains, emits token
// events as the chat role produces text, one citation event per cited source
// after the text, and one terminal done or error event. A failed generate
// reports its status and ends the stream with the error event. Failure is
// logged here, once, where it becomes the error event; content never reaches
// the log.
func (s *answerService) generate(ctx context.Context, id uuid.UUID, principalID uuid.UUID,
	retrieved *types.RetrievalResult, stream <-chan types.StreamResponse, start time.Time,
	progress *types.Progress, req *types.AnswerRequest,
) error {
	fail := func(cause error) error {
		progress.Fail()
		s.failOrStop(ctx, id, cause)
		return cause
	}

	var (
		text          strings.Builder
		finishReason  string
		responseModel string
		usage         types.TokenUsage
		finished      bool
	)
	// A stream that did not finish normally still produced the text read
	// before it ended, so the answer's trace keeps that partial answer on
	// every path that leaves this loop early.
	defer func() {
		if finished {
			return
		}
		if partial := text.String(); partial != "" {
			traceAnswer(ctx, partial)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return fail(fmt.Errorf("generate streamed pipeline answer: %w", ctx.Err()))
		case chunk, ok := <-stream:
			if !ok {
				return fail(errors.New("generate streamed pipeline answer: the chat model closed the stream without a closing chunk"))
			}
			switch chunk.ResponseType {
			case types.ResponseTypeThinking, types.ResponseTypeToolCall:
				// Thinking chunks are not answer text, and the answer prompt
				// offers no tools, so neither becomes a token event.
			case types.ResponseTypeError:
				return fail(errors.New("generate streamed pipeline answer: the chat stream ended with an error"))
			case types.ResponseTypeAnswer:
				if chunk.Content != "" {
					text.WriteString(chunk.Content)
					if !s.streams.append(id, types.AnswerEventToken, types.AnswerTokenEvent{Text: chunk.Content}) {
						progress.Fail()
						return errAnswerStreamEnded
					}
				}
				if !chunk.Done {
					continue
				}
				if chunk.Usage != nil {
					usage = *chunk.Usage
				}
				finishReason = chunk.FinishReason
				responseModel = chunk.ResponseModel
				finished = true
				progress.Finish(nil)
				return s.finishAnswer(ctx, id, principalID, retrieved, answerReply{
					text:          text.String(),
					finishReason:  finishReason,
					usage:         usage,
					responseModel: responseModel,
					duration:      time.Since(start),
				}, req)
			}
		}
	}
}

// finishAnswer parses the full reply, records the Conversation turn, emits one
// citation event per cited source and the terminal done event. The turn is
// recorded before done; a failed record is logged here, where it becomes the
// error event, and no done follows.
func (s *answerService) finishAnswer(ctx context.Context, id, principalID uuid.UUID,
	retrieved *types.RetrievalResult, reply answerReply, req *types.AnswerRequest,
) error {
	answer, markers := parseCitations(reply.text, len(retrieved.Results))
	traceAnswer(ctx, answer)
	if err := s.recordPipelineTurn(ctx, principalID, req, retrieved, answer); err != nil {
		s.failRecordTurn(ctx, id, req, err)
		return err
	}
	for _, citation := range citationList(markers, retrieved.Results) {
		if !s.streams.append(id, types.AnswerEventCitation, types.AnswerCitationEvent(citation)) {
			return errAnswerStreamEnded
		}
	}
	if !s.streams.append(id, types.AnswerEventDone, types.AnswerDoneEvent{
		Answer:       answer,
		FinishReason: reply.finishReason,
		Debug: answerDebug(retrieved, types.TraceStep{
			Step:          types.TraceStepGenerate,
			DurationMS:    reply.duration.Milliseconds(),
			Model:         s.generator.GetModelName(),
			ResponseModel: reply.responseModel,
		}, reply.usage, req.Debug),
	}) {
		return errAnswerStreamEnded
	}
	return nil
}

// failRecordTurn logs a failed Conversation turn record and ends the stream
// with the generic error event instead of done. The cause goes to the log,
// never into the event.
func (s *answerService) failRecordTurn(ctx context.Context, id uuid.UUID, req *types.AnswerRequest, cause error) {
	logger.Ctx(ctx).Error("record conversation turn failed",
		zap.Stringer("answer", id), zap.Stringer("conversation", *req.ConversationID), zap.Error(cause))
	s.streams.append(id, types.AnswerEventError, types.AnswerErrorEvent{Message: answerStreamErrorMessage})
}

// failOrStop logs and ends a failed generation, at info when the server is
// shutting down instead of at error.
func (s *answerService) failOrStop(ctx context.Context, id uuid.UUID, cause error) {
	if shutdownStarted(ctx) {
		s.stopAtShutdown(ctx, id)
		return
	}
	s.fail(ctx, id, cause)
}

// fail logs cause once and ends the stream with the message the client sees.
// A provider rejection is a degraded but handled case, so it is logged at WARN;
// every other failure is logged at ERROR. A provider rejection keeps the same
// role-naming message the JSON answer's 502 has, and everything else gets the
// generic one. The cause is a fixed summary, never a model response body.
func (s *answerService) fail(ctx context.Context, id uuid.UUID, cause error) {
	fields := []zap.Field{zap.Stringer("answer", id), zap.Error(cause)}
	if _, rejected := modelProviderRejection(cause); rejected {
		logger.Ctx(ctx).Warn("answer stream generation failed", fields...)
	} else {
		logger.Ctx(ctx).Error("answer stream generation failed", fields...)
	}
	s.streams.append(id, types.AnswerEventError, types.AnswerErrorEvent{
		Message: answerStreamFailureMessage(cause),
	})
}

// modelProviderRejection returns cause as a model provider's AppError when the
// provider refused the call, and false for every other error.
func modelProviderRejection(cause error) (*apperrors.AppError, bool) {
	appErr, ok := apperrors.IsAppError(cause)
	if !ok || appErr.Code != apperrors.ErrModelProvider {
		return nil, false
	}
	return appErr, true
}

// answerStreamFailureMessage is what a failed streamed answer tells the
// client: the role-naming message of a provider rejection, or the generic
// message for anything else.
func answerStreamFailureMessage(cause error) string {
	if appErr, rejected := modelProviderRejection(cause); rejected {
		return appErr.Message
	}
	return answerStreamErrorMessage
}

// stopAtShutdown ends the stream when the server is going away. That is not a
// generation failure, so it is logged at info.
func (s *answerService) stopAtShutdown(ctx context.Context, id uuid.UUID) {
	logger.Ctx(ctx).Info("answer stream generation stopped at shutdown", zap.Stringer("answer", id))
	s.streams.append(id, types.AnswerEventError, types.AnswerErrorEvent{Message: answerStreamErrorMessage})
}

// answerDebug is the debug object of a done event, mirroring AnswerDebug: the
// retrieved Chunks, the retrieval trace plus generate when the chat role ran,
// and the usage of every model call the answer made. It is nil when the
// request did not ask for debug.
func answerDebug(retrieved *types.RetrievalResult, generate types.TraceStep,
	usage types.TokenUsage, debug bool,
) *types.AnswerDebug {
	if !debug {
		return nil
	}
	trace := retrieved.Trace
	if generate.Step != "" {
		trace = append(trace[:len(trace):len(trace)], generate)
	}
	return &types.AnswerDebug{Results: retrieved.Results, Trace: trace, Usage: usage.Add(retrieved.ChatUsage)}
}

// watchShutdown cancels a generation when the server begins shutting down,
// even while it is blocked in GenerateStream waiting for the model's headers.
// The returned function stops watching.
func watchShutdown(ctx context.Context, cancel context.CancelFunc) (stop func()) {
	signal := shutdown.Signal(ctx)
	if signal == nil {
		return func() {}
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-signal:
			cancel()
		case <-stopped:
		}
	}()
	return func() { close(stopped) }
}

// shutdownStarted reports whether ctx's server has begun shutting down.
func shutdownStarted(ctx context.Context) bool {
	signal := shutdown.Signal(ctx)
	if signal == nil {
		return false
	}
	select {
	case <-signal:
		return true
	default:
		return false
	}
}
