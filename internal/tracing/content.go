package tracing

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"

	"github.com/phongnd2802/trelis/internal/logger"
)

// defaultMaxContentBytes is the most bytes one content attribute keeps before
// it is cut. Setup replaces it from tracing.max_content_bytes.
const defaultMaxContentBytes = 262144

// The attribute keys every content value is written under. Langfuse reads the
// observation pair on a generation and the trace pair on the trace itself;
// they live here so replacing Langfuse only means renaming these keys.
const (
	attrObservationInput  = "langfuse.observation.input"
	attrObservationOutput = "langfuse.observation.output"
	attrTraceInput        = "langfuse.trace.input"
	attrTraceOutput       = "langfuse.trace.output"
)

var (
	captureContent  atomic.Bool
	maxContentBytes atomic.Int64
)

func init() {
	captureContent.Store(true)
	maxContentBytes.Store(defaultMaxContentBytes)
}

// ConfigureContent sets whether spans carry content and the most bytes kept
// of one attribute, and returns a function restoring the previous settings.
// Setup calls it from config.Tracing with the validated value, and tests use
// it to turn capture off and restore it afterwards. The package default, in
// place before Setup runs, is capture on with defaultMaxContentBytes.
func ConfigureContent(capture bool, maxBytes int) (restore func()) {
	previousCapture := captureContent.Swap(capture)
	previousMax := maxContentBytes.Swap(int64(maxBytes))
	return func() {
		captureContent.Store(previousCapture)
		maxContentBytes.Store(previousMax)
	}
}

// Input records the input of the observation span: the messages and tools a
// chat call sent, the arguments of a tool call, or the query of a retrieval
// step. value is marshalled to JSON, so a string becomes a JSON string. It is
// a no-op when content capture is off or the span is not recording.
func Input(span trace.Span, value any) { setObservation(span, attrObservationInput, value) }

// Output records the output of the observation span: a completion and its
// tool calls, or the message a tool returned to the model. value is
// marshalled to JSON. It is a no-op when content capture is off or the span
// is not recording.
func Output(span trace.Span, value any) { setObservation(span, attrObservationOutput, value) }

// AnswerInput records the question an answer span answers. It writes the
// observation input a Langfuse v4 trace list reads and the legacy trace input,
// both as the plain question text rather than a JSON string.
func AnswerInput(span trace.Span, question string) {
	setContent(span, attrObservationInput, question)
	setContent(span, attrTraceInput, question)
}

// AnswerOutput records the final or partial answer text on an answer span. It
// writes the observation output and the legacy trace output, both as plain
// text. An empty answer writes nothing, so a failed generation that assembled
// no text carries no output.
func AnswerOutput(span trace.Span, answer string) {
	setContent(span, attrObservationOutput, answer)
	setContent(span, attrTraceOutput, answer)
}

// RequestInput records the question on the request's root observation, which
// is the input a Langfuse v4 trace list shows for the trace.
func RequestInput(span trace.Span, question string) { setContent(span, attrObservationInput, question) }

// RequestOutput records the final answer on the request's root observation.
// A streamed answer's request ends before its answer, so it has no output
// there; the answer span carries it.
func RequestOutput(span trace.Span, answer string) { setContent(span, attrObservationOutput, answer) }

// Input records the generation's input on the model-call span.
func (s *ModelSpan) Input(value any) { Input(s.span, value) }

// Output records the generation's output on the model-call span.
func (s *ModelSpan) Output(value any) { Output(s.span, value) }

// setObservation writes one JSON observation attribute. A value that cannot
// be marshalled (a NaN score, say) costs this one attribute but not the call
// it describes: the failure is logged with a fixed cause and the key, never
// the error text or the value.
func setObservation(span trace.Span, key string, value any) {
	if !contentEnabled(span) {
		return
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		logger.Ctx(context.Background()).Warn("trace content not recorded",
			zap.String("cause", "marshal_error"), zap.String("attribute", key))
		return
	}
	span.SetAttributes(attribute.String(key, truncateContent(string(encoded))))
}

// setContent writes one plain-string trace attribute.
func setContent(span trace.Span, key, content string) {
	if content == "" || !contentEnabled(span) {
		return
	}
	span.SetAttributes(attribute.String(key, truncateContent(content)))
}

// contentEnabled reports whether a span may carry content: the flag is on and
// the span records. A no-op span never sees an attribute.
func contentEnabled(span trace.Span) bool {
	return captureContent.Load() && span.IsRecording()
}

// truncateContent cuts s to maxContentBytes at a UTF-8 rune boundary and
// appends how many bytes were cut. The limit bounds the content kept; the
// suffix is not counted against it, so a reader always learns why the value
// ended. It never splits a multibyte rune.
func truncateContent(s string) string {
	limit := int(maxContentBytes.Load())
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("…[truncated %d bytes]", len(s)-cut)
}
