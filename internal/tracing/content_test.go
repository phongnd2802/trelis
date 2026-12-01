package tracing

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/tracing/spantest"
)

func TestAValueThatCannotBeMarshalledWritesNoAttributeAndLogsAFixedCause(t *testing.T) {
	restore := ConfigureContent(true, defaultMaxContentBytes)
	t.Cleanup(restore)
	core, logs := observer.New(zapcore.WarnLevel)
	previous := zap.L()
	zap.ReplaceGlobals(zap.New(core))
	t.Cleanup(func() { zap.ReplaceGlobals(previous) })
	recorder := spantest.Capture(t)

	_, span := Start(context.Background(), "generation")
	Input(span, math.NaN())
	End(span, nil)

	if value, ok := spantest.Attribute(recorder.Ended()[0], "langfuse.observation.input"); ok {
		t.Errorf("an unmarshalable value wrote observation input = %q", value.AsString())
	}
	entries := logs.FilterMessage("trace content not recorded").All()
	if len(entries) != 1 {
		t.Fatalf("logger saw %d content warnings, want one: %v", len(entries), logs.All())
	}
	entry := entries[0]
	if entry.Level != zapcore.WarnLevel {
		t.Errorf("level = %v, want WARN", entry.Level)
	}
	fields := entry.ContextMap()
	if len(fields) != 2 || fields["cause"] != "marshal_error" ||
		fields["attribute"] != "langfuse.observation.input" {
		t.Errorf("fields = %v, want cause and attribute only", fields)
	}
	if line := fmt.Sprint(entry); strings.Contains(line, "NaN") || strings.Contains(line, "unsupported value") {
		t.Errorf("the warning carries the error or the value: %s", line)
	}
}

func TestContentIsTruncatedAtAUTF8Boundary(t *testing.T) {
	restore := ConfigureContent(true, 11)
	t.Cleanup(restore)
	recorder := spantest.Capture(t)

	// 17 bytes: 10 ASCII, then a two-byte é. Byte 11 is the é's second byte,
	// so a byte-wise cut would split the rune; the whole rune is dropped.
	const content = "abcdefghijé-tail"
	const want = "abcdefghij…[truncated 7 bytes]"

	_, span := Start(context.Background(), "answer")
	AnswerInput(span, content)
	AnswerOutput(span, content)
	End(span, nil)

	ended := recorder.Ended()[0]
	for _, key := range []string{
		"langfuse.observation.input",
		"langfuse.observation.output",
		"langfuse.trace.input",
		"langfuse.trace.output",
	} {
		value, ok := spantest.Attribute(ended, key)
		if !ok {
			t.Fatalf("span has no %s", key)
		}
		if got := value.AsString(); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestContentAtOrBelowTheLimitIsKeptWhole(t *testing.T) {
	restore := ConfigureContent(true, 10)
	t.Cleanup(restore)
	recorder := spantest.Capture(t)

	// Exactly ten bytes, ending on a rune boundary: nothing to cut.
	_, span := Start(context.Background(), "answer")
	AnswerOutput(span, "abcdefghé")
	End(span, nil)

	ended := recorder.Ended()[0]
	for _, key := range []string{"langfuse.observation.output", "langfuse.trace.output"} {
		value, ok := spantest.Attribute(ended, key)
		if !ok || value.AsString() != "abcdefghé" {
			t.Errorf("%s = %q (present %v), want the whole value", key, value.AsString(), ok)
		}
	}
}

func TestObservationContentIsJSON(t *testing.T) {
	restore := ConfigureContent(true, defaultMaxContentBytes)
	t.Cleanup(restore)
	recorder := spantest.Capture(t)

	_, span := Start(context.Background(), "generation")
	Input(span, map[string]string{"query": "q"})
	Output(span, "completion")
	End(span, nil)

	for key, want := range map[string]string{
		"langfuse.observation.input":  `{"query":"q"}`,
		"langfuse.observation.output": `"completion"`,
	} {
		value, ok := spantest.Attribute(recorder.Ended()[0], key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
}

func TestAnswerAndRequestContentIsPlainText(t *testing.T) {
	restore := ConfigureContent(true, defaultMaxContentBytes)
	t.Cleanup(restore)
	recorder := spantest.Capture(t)

	_, answerSpan := Start(context.Background(), "answer")
	AnswerInput(answerSpan, "question")
	AnswerOutput(answerSpan, "answer")
	End(answerSpan, nil)
	_, requestSpan := Start(context.Background(), "request")
	RequestInput(requestSpan, "question")
	RequestOutput(requestSpan, "answer")
	End(requestSpan, nil)

	answer, ok := spantest.Find(recorder.Ended(), "answer")
	if !ok {
		t.Fatal("no span named answer")
	}
	for key, want := range map[string]string{
		"langfuse.observation.input":  "question",
		"langfuse.observation.output": "answer",
		"langfuse.trace.input":        "question",
		"langfuse.trace.output":       "answer",
	} {
		value, ok := spantest.Attribute(answer, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want the plain %q", key, value.AsString(), ok, want)
		}
	}

	request, ok := spantest.Find(recorder.Ended(), "request")
	if !ok {
		t.Fatal("no span named request")
	}
	for key, want := range map[string]string{
		"langfuse.observation.input":  "question",
		"langfuse.observation.output": "answer",
	} {
		value, ok := spantest.Attribute(request, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want the plain %q", key, value.AsString(), ok, want)
		}
	}
	for _, key := range []string{"langfuse.trace.input", "langfuse.trace.output"} {
		if value, ok := spantest.Attribute(request, key); ok {
			t.Errorf("the request span carries %s = %q, want no legacy trace key", key, value.AsString())
		}
	}
}

func TestContentHelpersWriteNothingWhenCaptureIsOff(t *testing.T) {
	restore := ConfigureContent(false, defaultMaxContentBytes)
	t.Cleanup(restore)
	recorder := spantest.Capture(t)

	_, span := Start(context.Background(), "answer")
	Input(span, "prompt-content-marker")
	Output(span, "completion-content-marker")
	AnswerInput(span, "question-content-marker")
	AnswerOutput(span, "answer-content-marker")
	RequestInput(span, "request-question-content-marker")
	RequestOutput(span, "request-answer-content-marker")
	End(span, nil)

	spans := recorder.Ended()
	for _, key := range []string{
		"langfuse.observation.input",
		"langfuse.observation.output",
		"langfuse.trace.input",
		"langfuse.trace.output",
	} {
		if value, ok := spantest.Attribute(spans[0], key); ok {
			t.Errorf("capture off still wrote %s = %q", key, value.AsString())
		}
	}
	spantest.AssertNoContent(t, spans,
		"prompt-content-marker", "completion-content-marker",
		"question-content-marker", "answer-content-marker",
		"request-question-content-marker", "request-answer-content-marker")
}

func TestRequestSpanNeverFallsBackToTheActiveSpan(t *testing.T) {
	spantest.Capture(t)
	ctx, span := Start(context.Background(), "answer")
	defer End(span, nil)

	if RequestSpan(ctx).IsRecording() {
		t.Error("RequestSpan returned the active answer span; want a non-recording span without the middleware")
	}
}

func TestAModelSpanRecordsContentThroughItsMethods(t *testing.T) {
	recorder := spantest.Capture(t)
	_, span := StartModelCall(context.Background(), ModelCall{
		Role: "chat", Model: "m", Protocol: "openai-completions",
		Operation: "chat", Observation: ObservationGeneration,
	})
	span.Input("prompt-content-marker")
	span.Output("completion-content-marker")
	span.End(Usage{}, 1, 0, nil)

	ended := recorder.Ended()[0]
	for key, want := range map[string]string{
		"langfuse.observation.input":  `"prompt-content-marker"`,
		"langfuse.observation.output": `"completion-content-marker"`,
	} {
		value, ok := spantest.Attribute(ended, key)
		if !ok || value.AsString() != want {
			t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
		}
	}
}

func TestSetupAppliesTheContentSettings(t *testing.T) {
	restore := ConfigureContent(true, defaultMaxContentBytes)
	t.Cleanup(restore)

	shutdown, err := Setup(context.Background(), config.Tracing{
		CaptureContent:  false,
		MaxContentBytes: 4096,
	}, "test")
	if err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if captureContent.Load() {
		t.Error("Setup left content capture on, want the configured off")
	}
	if got := maxContentBytes.Load(); got != 4096 {
		t.Errorf("max content bytes = %d, want the configured 4096", got)
	}
}
