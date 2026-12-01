package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/phongnd2802/trelis/internal/tracing/spantest"
	"github.com/phongnd2802/trelis/internal/types"
)

func onlySpanNamed(t *testing.T, spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	span, ok := spantest.Find(spans, name)
	if !ok {
		t.Fatalf("no span named %s among %d spans", name, len(spans))
	}
	count := 0
	for _, candidate := range spans {
		if candidate.Name() == name {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%d spans named %s, want exactly one", count, name)
	}
	return span
}

func TestStreamedPipelineAnswerSpanEndsOnce(t *testing.T) {
	cases := []struct {
		name       string
		chunks     []types.StreamResponse
		maxEvents  int
		wantCode   codes.Code
		wantStatus string
		wantOutput string
		marker     string
	}{
		{
			name:       "done",
			chunks:     []types.StreamResponse{answerToken("Answer."), answerClose(nil, "stop")},
			wantCode:   codes.Unset,
			wantOutput: "Answer.",
		},
		{
			name:       "error event",
			chunks:     []types.StreamResponse{answerToken("partial"), answerErrorChunk("provider-content-marker")},
			wantCode:   codes.Error,
			wantStatus: "error",
			wantOutput: "partial",
			marker:     "provider-content-marker",
		},
		{
			name:       "abandoned stream",
			chunks:     []types.StreamResponse{answerToken("partial")},
			wantCode:   codes.Error,
			wantStatus: "error",
			wantOutput: "partial",
		},
		{
			// The progress event and one token fit; the second token hits the
			// cap, which is how a stopped client leaves the append failing.
			name:       "client stopped mid-answer",
			chunks:     []types.StreamResponse{answerToken("Answer."), answerToken(" more")},
			maxEvents:  4,
			wantCode:   codes.Error,
			wantStatus: "error",
			wantOutput: "Answer. more",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := spantest.Capture(t)
			gen := &fakeGenerator{chunks: tc.chunks}
			svc := NewAnswerService(
				&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}},
				gen, nil, &fakeReadableDocuments{})
			if tc.maxEvents > 0 {
				answerSvc, ok := svc.(*answerService)
				if !ok {
					t.Fatalf("NewAnswerService returned %T, want *answerService", svc)
				}
				answerSvc.streams = newAnswerStreamHub(time.Minute, tc.maxEvents)
			}
			ctx := callerContext(uuid.New())

			answerID, err := svc.StartAnswerStream(ctx, answerRequest("question", false))
			if err != nil {
				t.Fatalf("StartAnswerStream: %v", err)
			}
			collectAnswerEvents(t, ctx, svc, answerID)
			if err := svc.Close(context.Background()); err != nil {
				t.Fatalf("Close: %v", err)
			}

			span := onlySpanNamed(t, recorder.Ended(), "answer")
			if got := span.Status().Code; got != tc.wantCode {
				t.Errorf("span status = %v, want %v", got, tc.wantCode)
			}
			if got := span.Status().Description; got != tc.wantStatus {
				t.Errorf("status description = %q, want %q", got, tc.wantStatus)
			}
			for key, want := range map[string]string{
				"langfuse.observation.input":  "question",
				"langfuse.trace.input":        "question",
				"langfuse.observation.output": tc.wantOutput,
				"langfuse.trace.output":       tc.wantOutput,
			} {
				value, ok := spantest.Attribute(span, key)
				if !ok || value.AsString() != want {
					t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
				}
			}
			if tc.marker != "" {
				spantest.AssertNoContent(t, recorder.Ended(), tc.marker)
			}
		})
	}
}

func TestStreamedAgentAnswerSpanEndsOnce(t *testing.T) {
	cases := []struct {
		name       string
		engine     *scriptedAgentEngine
		wantCode   codes.Code
		wantStatus string
		wantOutput string
	}{
		{
			name: "done",
			engine: &scriptedAgentEngine{result: &types.AgentResult{
				Answer: "Answer.", FinishReason: "stop",
			}},
			wantCode:   codes.Unset,
			wantOutput: "Answer.",
		},
		{
			name:       "error event",
			engine:     &scriptedAgentEngine{runErr: errors.New("run-content-marker")},
			wantCode:   codes.Error,
			wantStatus: "error",
		},
		{
			name:       "abandoned stream",
			engine:     &scriptedAgentEngine{runErr: context.Canceled},
			wantCode:   codes.Error,
			wantStatus: "canceled",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := spantest.Capture(t)
			svc := NewAnswerService(&forbiddenAnswerRetrieval{t}, nil, nil, nil,
				WithAgentEngine(tc.engine))
			ctx := callerContext(uuid.New())

			answerID, err := svc.StartAnswerStream(ctx, agentAnswerRequest("question", false))
			if err != nil {
				t.Fatalf("StartAnswerStream: %v", err)
			}
			collectAnswerEvents(t, ctx, svc, answerID)
			if err := svc.Close(context.Background()); err != nil {
				t.Fatalf("Close: %v", err)
			}

			span := onlySpanNamed(t, recorder.Ended(), "agent answer")
			if got := span.Status().Code; got != tc.wantCode {
				t.Errorf("span status = %v, want %v", got, tc.wantCode)
			}
			if got := span.Status().Description; got != tc.wantStatus {
				t.Errorf("status description = %q, want %q", got, tc.wantStatus)
			}
			for key, want := range map[string]string{
				"langfuse.observation.input": "question",
				"langfuse.trace.input":       "question",
			} {
				value, ok := spantest.Attribute(span, key)
				if !ok || value.AsString() != want {
					t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, want)
				}
			}
			for _, key := range []string{"langfuse.observation.output", "langfuse.trace.output"} {
				value, ok := spantest.Attribute(span, key)
				if tc.wantOutput == "" {
					if ok {
						t.Errorf("a failed agent answer carries %s = %q", key, value.AsString())
					}
					continue
				}
				if !ok || value.AsString() != tc.wantOutput {
					t.Errorf("%s = %q (present %v), want %q", key, value.AsString(), ok, tc.wantOutput)
				}
			}
			spantest.AssertNoContent(t, recorder.Ended(), "run-content-marker")
		})
	}
}
