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

	_, span := Start(context.Background(), "generation")
	TraceInput(span, content)
	TraceOutput(span, content)
	End(span, nil)

	ended := recorder.Ended()[0]
	for _, key := range []string{"langfuse.trace.input", "langfuse.trace.output"} {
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
	_, span := Start(context.Background(), "generation")
	TraceOutput(span, "abcdefghé")
	End(span, nil)

	value, ok := spantest.Attribute(recorder.Ended()[0], "langfuse.trace.output")
	if !ok || value.AsString() != "abcdefghé" {
		t.Errorf("trace output = %q (present %v), want the whole value", value.AsString(), ok)
	}
}

func TestContentAttributesAreJSONAndFollowTheCaptureFlag(t *testing.T) {
	restore := ConfigureContent(true, defaultMaxContentBytes)
	t.Cleanup(restore)

	t.Run("capture on", func(t *testing.T) {
		recorder := spantest.Capture(t)
		_, span := Start(context.Background(), "generation")
		Input(span, map[string]string{"query": "q"})
		Output(span, "completion")
		TraceInput(span, "question")
		TraceOutput(span, "answer")
		End(span, nil)

		for key, want := range map[string]string{
			"langfuse.observation.input":  `{"query":"q"}`,
			"langfuse.observation.output": `"completion"`,
			"langfuse.trace.input":        "question",
			"langfuse.trace.output":       "answer",
		} {
			value, ok := spantest.Attribute(recorder.Ended()[0], key)
			if !ok || value.AsString() != want {
				t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
			}
		}
	})

	t.Run("capture off", func(t *testing.T) {
		restore := ConfigureContent(false, defaultMaxContentBytes)
		t.Cleanup(restore)
		recorder := spantest.Capture(t)
		_, span := Start(context.Background(), "generation")
		Input(span, "prompt-content-marker")
		Output(span, "completion-content-marker")
		TraceInput(span, "question-content-marker")
		TraceOutput(span, "answer-content-marker")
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
			"question-content-marker", "answer-content-marker")
	})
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
