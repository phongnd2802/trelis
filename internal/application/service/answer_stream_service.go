package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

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

// StartAnswerStream validates req and, for the default pipeline mode,
// retrieves exactly as Answer does and opens the chat stream before any event
// exists, so every failure that can happen before generation, a provider
// rejection included, is returned before the SSE headers. With mode agent it
// makes the first chat call instead. It then drains the turn in the
// background and returns the answer ID whose events AnswerEvents streams.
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
	principal, retrieved, err := s.prepare(ctx, req)
	if err != nil {
		return uuid.Nil, err
	}
	if len(retrieved.Results) == 0 {
		return s.startNoSourcesStream(ctx, principal.ID, req, retrieved), nil
	}

	genCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.generationTimeout)
	// A child of the request span, not a link: the generation outlives the
	// request, and OpenTelemetry allows a child to end after its parent has
	// ended; Langfuse then renders the detached generation inside its request.
	genCtx, span := startAnswerSpan(genCtx, types.AnswerModePipeline, req.ConversationID)
	stopWatching := watchShutdown(genCtx, cancel)
	start := time.Now()
	stream, err := s.generator.GenerateStream(genCtx, answerTurns(retrieved.Query, retrieved.Results))
	if err != nil {
		stopWatching()
		cancel()
		tracing.End(span, err)
		return uuid.Nil, err
	}

	id := s.streams.start(principal.ID)
	s.generations.Add(1)
	go func() {
		defer s.generations.Done()
		defer cancel()
		defer stopWatching()
		var spanErr error
		defer func() { tracing.End(span, spanErr) }()
		spanErr = s.generate(genCtx, id, principal.ID, retrieved, stream, start, req)
	}()
	return id, nil
}

// startAgentStream validates req, makes the Agent Answer's first chat call on
// the detached, timeout-bounded context, and only then creates the answer's
// hub entry. A provider rejection on that first call, or a history compaction
// before it, is therefore the same JSON error the non-streamed answer returns,
// with no SSE headers and no error event. It drains the rest of the loop in
// the background.
func (s *answerService) startAgentStream(ctx context.Context, req *types.AnswerRequest) (uuid.UUID, error) {
	principal, history, err := s.prepareAgent(ctx, req)
	if err != nil {
		return uuid.Nil, err
	}
	genCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.generationTimeout)
	// A child of the request span, as in StartAnswerStream: the agent loop
	// outlives the request, and the trace keeps the detached generation under
	// the request that started it.
	genCtx, span := startAnswerSpan(genCtx, types.AnswerModeAgent, req.ConversationID)
	stopWatching := watchShutdown(genCtx, cancel)
	turn, err := s.agent.Begin(genCtx, req, history, true)
	if err != nil {
		stopWatching()
		cancel()
		tracing.End(span, err)
		return uuid.Nil, err
	}

	id := s.streams.start(principal.ID)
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
		spanErr = s.generateAgent(genCtx, id, principal.ID, turn, gate, req)
	}()
	return id, nil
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

// startNoSourcesStream buffers the fixed no-source answer without calling the
// chat role, so the handler finds started, one token and done already there.
// It records the turn before done, and ends with the error event instead when
// the record fails.
func (s *answerService) startNoSourcesStream(ctx context.Context, owner uuid.UUID, req *types.AnswerRequest,
	retrieved *types.RetrievalResult,
) uuid.UUID {
	id := s.streams.start(owner)
	answer := noSourcesReply(req.Query)
	s.streams.append(id, types.AnswerEventToken, types.AnswerTokenEvent{Text: answer})
	if err := s.recordPipelineTurn(ctx, owner, req, retrieved, answer); err != nil {
		s.failRecordTurn(ctx, id, req, err)
		return id
	}
	s.streams.append(id, types.AnswerEventDone, types.AnswerDoneEvent{
		Answer: answer,
		Debug:  answerDebug(retrieved, types.TraceStep{}, types.TokenUsage{}, req.Debug),
	})
	return id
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
	text         string
	finishReason string
	usage        types.TokenUsage
	duration     time.Duration
}

// generate drains one open chat stream into the hub. It emits token events as
// the chat role produces text, one citation event per cited source after the
// text, and one terminal done or error event. Failure is logged here, once,
// where it becomes the error event; content never reaches the log.
func (s *answerService) generate(ctx context.Context, id uuid.UUID, principalID uuid.UUID,
	retrieved *types.RetrievalResult, stream <-chan types.StreamResponse, start time.Time,
	req *types.AnswerRequest,
) error {
	defer s.streams.finish(id)

	var (
		text         strings.Builder
		finishReason string
		usage        types.TokenUsage
	)
	for {
		select {
		case <-ctx.Done():
			s.failOrStop(ctx, id, fmt.Errorf("generate streamed pipeline answer: %w", ctx.Err()))
			return ctx.Err()
		case chunk, ok := <-stream:
			if !ok {
				cause := errors.New("generate streamed pipeline answer: the chat model closed the stream without a closing chunk")
				s.failOrStop(ctx, id, cause)
				return cause
			}
			switch chunk.ResponseType {
			case types.ResponseTypeThinking, types.ResponseTypeToolCall:
				// Thinking chunks are not answer text, and the answer prompt
				// offers no tools, so neither becomes a token event.
			case types.ResponseTypeError:
				cause := errors.New("generate streamed pipeline answer: the chat stream ended with an error")
				s.failOrStop(ctx, id, cause)
				return cause
			case types.ResponseTypeAnswer:
				if chunk.Content != "" {
					text.WriteString(chunk.Content)
					if !s.streams.append(id, types.AnswerEventToken, types.AnswerTokenEvent{Text: chunk.Content}) {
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
				return s.finishAnswer(ctx, id, principalID, retrieved, answerReply{
					text:         text.String(),
					finishReason: finishReason,
					usage:        usage,
					duration:     time.Since(start),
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
			Step:       types.TraceStepGenerate,
			DurationMS: reply.duration.Milliseconds(),
			Model:      s.generator.GetModelName(),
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

// fail logs cause once and ends the stream with the generic client message.
// The cause is a fixed summary, never a model response body.
func (s *answerService) fail(ctx context.Context, id uuid.UUID, cause error) {
	logger.Ctx(ctx).Error("answer stream generation failed",
		zap.String("role", "chat"), zap.Stringer("answer", id), zap.Error(cause))
	s.streams.append(id, types.AnswerEventError, types.AnswerErrorEvent{Message: answerStreamErrorMessage})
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
