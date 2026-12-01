package tracing

import (
	"context"
	"encoding/json"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/prompts"
)

// Attribute keys a model-call span carries. The gen_ai.* names are the
// OpenTelemetry GenAI conventions; the langfuse.* ones are what Langfuse reads
// to render a call as a generation with its usage and cost.
const (
	attrGenAIOperationName = "gen_ai.operation.name"
	attrGenAIRequestModel  = "gen_ai.request.model"
	attrGenAIResponseModel = "gen_ai.response.model"
	attrGenAIUsageInput    = "gen_ai.usage.input_tokens"
	attrGenAIUsageOutput   = "gen_ai.usage.output_tokens"
	attrGenAIUsageCost     = "gen_ai.usage.cost"
	attrModelRole          = "trelis.model.role"
	attrModelProtocol      = "trelis.model.protocol"
	attrModelAttempts      = "trelis.model.attempts"
	attrPromptName         = "trelis.prompt.name"
	attrPromptVersion      = "trelis.prompt.version"
	attrHTTPStatusCode     = "http.response.status_code"
	attrObservationType    = "langfuse.observation.type"
	attrObservationUsage   = "langfuse.observation.usage_details"
	attrObservationCost    = "langfuse.observation.cost_details"
)

// promptKey carries the prompt a chat call renders, so StartModelCall can
// stamp its span.
type promptKey struct{}

// prompt is the Prompt Version pair a model-call span records.
type prompt struct {
	name    string
	version string
}

// WithPrompt returns a context that marks the chat call it is passed to as
// one rendered from the named prompt, carrying that prompt's Prompt Version.
// The caller wraps only the context of that one chat call: a model call that
// is not a prompt — an embedding, a rerank or an ingest extraction — carries
// no prompt attributes. An empty name leaves ctx unchanged.
func WithPrompt(ctx context.Context, name string) context.Context {
	if name == "" {
		return ctx
	}
	return context.WithValue(ctx, promptKey{}, prompt{name: name, version: prompts.Version(name)})
}

// Observation types Langfuse renders an observation as. A call that is a
// conversation turn is a generation; an embeddings request has no prompt or
// completion and is an embedding; a rerank request only reorders what the
// caller sent and is a plain span.
const (
	ObservationGeneration = "generation"
	ObservationEmbedding  = "embedding"
	ObservationSpan       = "span"
)

// ModelCall is what one logical model call puts on its span before it runs:
// the role, the model, the wire protocol and how Langfuse should render it.
// It never carries the messages, inputs, query or documents the call sends.
type ModelCall struct {
	Role        string
	Model       string
	Protocol    string
	Operation   string
	Observation string
	Price       config.Price
}

// Usage is the token accounting a provider reported for one call. HasInput
// and HasOutput say whether the provider sent each counter; a model that
// reports neither gets no usage attributes at all.
type Usage struct {
	InputTokens  int
	OutputTokens int
	HasInput     bool
	HasOutput    bool
}

// ModelSpan is the span around one model call. It ends exactly once, after
// the call returned or the stream finished; a caller that abandons a stream
// must end it with the cancellation cause.
type ModelSpan struct {
	span  trace.Span
	price config.Price
}

// StartModelCall starts the span for one model call. The span is a child of
// whatever is in ctx (the request, activity, answer or retrieval step), and
// the returned context carries it so an instrumented HTTP request would be
// its child.
func StartModelCall(ctx context.Context, call ModelCall) (context.Context, *ModelSpan) {
	attributes := []attribute.KeyValue{
		attribute.String(attrModelRole, call.Role),
		attribute.String(attrGenAIRequestModel, call.Model),
		attribute.String(attrModelProtocol, call.Protocol),
		attribute.String(attrGenAIOperationName, call.Operation),
		attribute.String(attrObservationType, call.Observation),
	}
	if p, ok := ctx.Value(promptKey{}).(prompt); ok {
		attributes = append(attributes,
			attribute.String(attrPromptName, p.name),
			attribute.String(attrPromptVersion, p.version),
		)
	}
	ctx, span := Tracer().Start(ctx, call.Role+" "+call.Model, trace.WithAttributes(attributes...))
	return ctx, &ModelSpan{span: span, price: call.Price}
}

// Retry records one retry as an event carrying only its attempt number. The
// span carries no request body, so there is nothing else to record.
func (s *ModelSpan) Retry(attempt int) {
	if !s.span.IsRecording() {
		return
	}
	s.span.AddEvent("retry", trace.WithAttributes(attribute.Int("attempt", attempt)))
}

// End finishes the span with the call's usage, attempt count and outcome.
// httpStatus is the provider status on a failure and 0 otherwise. A failure
// gets a fixed status description chosen by Cause, never the error's text.
func (s *ModelSpan) End(usage Usage, attempts, httpStatus int, err error) {
	s.end(usage, "", attempts, httpStatus, Cause(err))
}

// EndCause is End for a failure whose error value is not available, such as a
// chat stream that closed with an error chunk. cause is a fixed description;
// an empty cause marks a successful call.
func (s *ModelSpan) EndCause(usage Usage, attempts, httpStatus int, cause string) {
	s.end(usage, "", attempts, httpStatus, cause)
}

// end finishes the span. A non-empty responseModel is the model the provider
// reported answering; it is omitted when the provider named none.
func (s *ModelSpan) end(usage Usage, responseModel string, attempts, httpStatus int, cause string) {
	if s.span.IsRecording() {
		attributes := make([]attribute.KeyValue, 0, 9)
		if attempts > 0 {
			attributes = append(attributes, attribute.Int(attrModelAttempts, attempts))
		}
		if httpStatus != 0 {
			attributes = append(attributes, attribute.Int(attrHTTPStatusCode, httpStatus))
		}
		if responseModel != "" {
			attributes = append(attributes, attribute.String(attrGenAIResponseModel, responseModel))
		}
		attributes = append(attributes, usageAttributes(usage)...)
		if s.price.Configured() && (usage.HasInput || usage.HasOutput) {
			attributes = append(attributes, costAttributes(s.price, usage)...)
		}
		s.span.SetAttributes(attributes...)
		if cause != "" {
			s.span.SetStatus(codes.Error, cause)
		}
	}
	s.span.End()
}

// Finish ends the span and writes the one model-call log line together,
// deriving the span's usage and response model from the log record so the two
// cannot drift.
func (s *ModelSpan) Finish(ctx context.Context, call logger.ModelCall, err error) {
	s.end(usageFromModelCall(call), call.ResponseModel, call.Attempts, call.HTTPStatus, Cause(err))
	logger.LogModelCall(ctx, call)
}

// FinishCause is Finish for a failure whose error value is not available,
// such as a chat stream that closed with an error chunk.
func (s *ModelSpan) FinishCause(ctx context.Context, call logger.ModelCall, cause string) {
	s.end(usageFromModelCall(call), call.ResponseModel, call.Attempts, call.HTTPStatus, cause)
	logger.LogModelCall(ctx, call)
}

// usageFromModelCall is the one mapping from the log record's usage fields to
// the span's. HasUsage gates both sides, and only a chat call sets
// HasOutputTokens, so an embeddings call reports input alone.
func usageFromModelCall(call logger.ModelCall) Usage {
	if !call.HasUsage {
		return Usage{}
	}
	return Usage{
		InputTokens:  call.InputTokens,
		OutputTokens: call.OutputTokens,
		HasInput:     true,
		HasOutput:    call.HasOutputTokens,
	}
}

// Cause reduces an error to a fixed span status description. The error's own
// text is never used: a provider body can echo the request, which may hold a
// Document, prompt or query.
func Cause(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case api.HTTPStatusCode(err) != 0:
		return "provider_error"
	default:
		return "error"
	}
}

// usageAttributes is the token usage both OpenTelemetry and Langfuse read.
// The counter set by the caller decides which sides are present; the JSON
// detail omits a side the provider did not report.
func usageAttributes(usage Usage) []attribute.KeyValue {
	if !usage.HasInput && !usage.HasOutput {
		return nil
	}
	attributes := make([]attribute.KeyValue, 0, 3)
	input := usage.InputTokens
	output := usage.OutputTokens
	details := usageDetails{Total: input + output}
	if usage.HasInput {
		attributes = append(attributes, attribute.Int(attrGenAIUsageInput, input))
		details.Input = &input
	}
	if usage.HasOutput {
		attributes = append(attributes, attribute.Int(attrGenAIUsageOutput, output))
		details.Output = &output
	}
	if detail, err := json.Marshal(details); err == nil {
		attributes = append(attributes, attribute.String(attrObservationUsage, string(detail)))
	}
	return attributes
}

// costAttributes is the USD cost from the role's price table, both as the
// OpenTelemetry total and as the input/output breakdown Langfuse renders.
func costAttributes(price config.Price, usage Usage) []attribute.KeyValue {
	input, output, total := price.Cost(usage.InputTokens, usage.OutputTokens)
	detail, err := json.Marshal(costDetails{Input: input, Output: output, Total: total})
	if err != nil {
		return nil
	}
	return []attribute.KeyValue{
		attribute.String(attrObservationCost, string(detail)),
		attribute.Float64(attrGenAIUsageCost, total),
	}
}

type usageDetails struct {
	Input  *int `json:"input,omitempty"`
	Output *int `json:"output,omitempty"`
	Total  int  `json:"total"`
}

type costDetails struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
	Total  float64 `json:"total"`
}
