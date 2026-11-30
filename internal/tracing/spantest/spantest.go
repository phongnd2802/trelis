// Package spantest installs an in-memory tracer provider for tests and
// inspects the spans it recorded. It is test scaffolding shared by the model,
// router, agent and service packages so every span assertion walks attributes
// the same way.
package spantest

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Capture replaces the global tracer provider with an in-memory one for the
// test's duration and returns its recorder.
func Capture(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	previous := otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() {
		_ = provider.Shutdown(context.Background())
		otel.SetTracerProvider(previous)
	})
	return recorder
}

// Find returns the first ended span with name.
func Find(spans []sdktrace.ReadOnlySpan, name string) (sdktrace.ReadOnlySpan, bool) {
	for _, span := range spans {
		if span.Name() == name {
			return span, true
		}
	}
	return nil, false
}

// Attribute returns the attribute with key, and whether it was set.
func Attribute(span sdktrace.ReadOnlySpan, key string) (attribute.Value, bool) {
	for _, attr := range span.Attributes() {
		if string(attr.Key) == key {
			return attr.Value, true
		}
	}
	return attribute.Value{}, false
}

// FindByAttribute returns the first span named name whose string attribute key
// equals value.
func FindByAttribute(spans []sdktrace.ReadOnlySpan, name, key, value string) (sdktrace.ReadOnlySpan, bool) {
	for _, span := range spans {
		if span.Name() != name {
			continue
		}
		attr, ok := Attribute(span, key)
		if ok && attr.AsString() == value {
			return span, true
		}
	}
	return nil, false
}

// AssertNoContent fails when any marker appears in a span's name, attributes,
// events or status description. Markers stand in for prompts, inputs,
// Document text or a vendor's error body.
func AssertNoContent(t *testing.T, spans []sdktrace.ReadOnlySpan, markers ...string) {
	t.Helper()
	for _, span := range spans {
		values := []string{span.Name()}
		for _, attr := range span.Attributes() {
			values = append(values, string(attr.Key), fmt.Sprint(attr.Value.AsInterface()))
		}
		for _, event := range span.Events() {
			values = append(values, event.Name)
			for _, attr := range event.Attributes {
				values = append(values, string(attr.Key), fmt.Sprint(attr.Value.AsInterface()))
			}
		}
		values = append(values, span.Status().Description)
		for _, value := range values {
			for _, marker := range markers {
				if marker != "" && strings.Contains(value, marker) {
					t.Errorf("span %q carries content marker %q in %q", span.Name(), marker, value)
				}
			}
		}
	}
}
