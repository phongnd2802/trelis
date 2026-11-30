package service

import (
	"context"
	"errors"
	"testing"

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
		wantCode   codes.Code
		wantStatus string
		marker     string
	}{
		{
			name:     "done",
			chunks:   []types.StreamResponse{answerToken("Answer."), answerClose(nil, "stop")},
			wantCode: codes.Unset,
		},
		{
			name:       "error event",
			chunks:     []types.StreamResponse{answerToken("partial"), answerErrorChunk("provider-content-marker")},
			wantCode:   codes.Error,
			wantStatus: "error",
			marker:     "provider-content-marker",
		},
		{
			name:       "abandoned stream",
			chunks:     []types.StreamResponse{answerToken("partial")},
			wantCode:   codes.Error,
			wantStatus: "error",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := spantest.Capture(t)
			gen := &fakeGenerator{chunks: tc.chunks}
			svc := NewAnswerService(
				&stubAnswerRetrieval{result: &types.RetrievalResult{Results: answerResults()}},
				gen, nil, &fakeReadableDocuments{})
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
	}{
		{
			name: "done",
			engine: &scriptedAgentEngine{result: &types.AgentResult{
				Answer: "Answer.", FinishReason: "stop",
			}},
			wantCode: codes.Unset,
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
			spantest.AssertNoContent(t, recorder.Ended(), "run-content-marker")
		})
	}
}
