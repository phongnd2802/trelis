package tracing

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Start opens one named span for a Trelis step, such as an answer, an agent
// tool call or a reconciler start. attrs must be metadata only; content is
// set separately and only when tracing.capture_content is on (ADR-0017).
func Start(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return Tracer().Start(ctx, name, trace.WithAttributes(attrs...))
}

// Session sets Langfuse's session ID so every trace of one Conversation is
// grouped together. conversationID is empty when the answer has none.
func Session(span trace.Span, conversationID string) {
	if conversationID == "" || !span.IsRecording() {
		return
	}
	span.SetAttributes(attribute.String("langfuse.session.id", conversationID))
}

// End finishes a span, marking it failed with a fixed cause when err is not
// nil. It never records err itself: error text can carry content.
func End(span trace.Span, err error) {
	if err != nil && span.IsRecording() {
		span.SetStatus(codes.Error, Cause(err))
	}
	span.End()
}
