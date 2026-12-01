package types

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReportProgressCallsTheObserverTheContextCarries(t *testing.T) {
	var got []AnswerProgressEvent
	ctx := WithProgress(context.Background(), func(event AnswerProgressEvent) {
		got = append(got, event)
	})
	want := AnswerProgressEvent{
		Step:   AnswerProgressStepSearch,
		Status: AnswerProgressStatusStarted,
		Detail: &AnswerProgressDetail{Technique: string(RetrievalTechniqueBM25)},
	}

	ReportProgress(ctx, want)

	if !reflect.DeepEqual(got, []AnswerProgressEvent{want}) {
		t.Errorf("reported events = %+v, want %+v", got, []AnswerProgressEvent{want})
	}
}

func TestReportProgressWithoutAnObserverDoesNothing(t *testing.T) {
	// A no-op without an observer is what lets POST /retrieve and the JSON
	// answer share the reporting code without streaming anything.
	ReportProgress(context.Background(), AnswerProgressEvent{
		Step:   AnswerProgressStepGenerate,
		Status: AnswerProgressStatusFinished,
	})
	ReportProgress(WithProgress(context.Background(), nil), AnswerProgressEvent{
		Step:   AnswerProgressStepThink,
		Status: AnswerProgressStatusStarted,
	})
}

func TestReportProgressReachesAChildContext(t *testing.T) {
	var got []AnswerProgressEvent
	parent := WithProgress(context.Background(), func(event AnswerProgressEvent) {
		got = append(got, event)
	})
	child, cancel := context.WithCancel(parent)
	defer cancel()

	ReportProgress(child, AnswerProgressEvent{
		Step:   AnswerProgressStepRerank,
		Status: AnswerProgressStatusFailed,
	})

	if len(got) != 1 || got[0].Step != AnswerProgressStepRerank ||
		got[0].Status != AnswerProgressStatusFailed || got[0].Detail != nil {
		t.Errorf("reported events = %+v, want the one failed rerank event", got)
	}
}

func TestStartProgressReportsStartedAndFinishEndsIt(t *testing.T) {
	var got []AnswerProgressEvent
	ctx := WithProgress(context.Background(), func(event AnswerProgressEvent) {
		got = append(got, event)
	})
	kept := 2

	progress := StartProgress(ctx, AnswerProgressStepSearch,
		&AnswerProgressDetail{Technique: string(RetrievalTechniqueBM25)})
	progress.Finish(&AnswerProgressDetail{
		Technique: string(RetrievalTechniqueBM25),
		Sources:   &kept,
	})

	want := []AnswerProgressEvent{
		{
			Step:   AnswerProgressStepSearch,
			Status: AnswerProgressStatusStarted,
			Detail: &AnswerProgressDetail{Technique: string(RetrievalTechniqueBM25)},
		},
		{
			Step:   AnswerProgressStepSearch,
			Status: AnswerProgressStatusFinished,
			Detail: &AnswerProgressDetail{Technique: string(RetrievalTechniqueBM25), Sources: &kept},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("reported events = %+v, want %+v", got, want)
	}
}

func TestAFailedProgressKeepsOnlyTheStepIdentity(t *testing.T) {
	for name, tc := range map[string]struct {
		step   AnswerProgressStep
		detail *AnswerProgressDetail
		want   *AnswerProgressDetail
	}{
		"search keeps its technique": {
			step:   AnswerProgressStepSearch,
			detail: &AnswerProgressDetail{Technique: string(RetrievalTechniqueDense)},
			want:   &AnswerProgressDetail{Technique: string(RetrievalTechniqueDense)},
		},
		"think keeps its step": {
			step:   AnswerProgressStepThink,
			detail: &AnswerProgressDetail{Step: 3},
			want:   &AnswerProgressDetail{Step: 3},
		},
		"rewrite drops its query": {
			step:   AnswerProgressStepRewriteQuery,
			detail: &AnswerProgressDetail{Query: "standalone"},
			want:   nil,
		},
		"no detail stays none": {
			step:   AnswerProgressStepGenerate,
			detail: nil,
			want:   nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var got []AnswerProgressEvent
			ctx := WithProgress(context.Background(), func(event AnswerProgressEvent) {
				got = append(got, event)
			})

			StartProgress(ctx, tc.step, tc.detail).Fail()

			if len(got) != 2 {
				t.Fatalf("reported %d events, want started then failed: %+v", len(got), got)
			}
			if failed := got[1]; failed.Step != tc.step ||
				failed.Status != AnswerProgressStatusFailed ||
				!reflect.DeepEqual(failed.Detail, tc.want) {
				t.Errorf("failed event = %+v, want %s failed with detail %+v", failed, tc.step, tc.want)
			}
		})
	}
}

func TestAProgressReportsOnlyItsFirstEnd(t *testing.T) {
	var got []AnswerProgressEvent
	ctx := WithProgress(context.Background(), func(event AnswerProgressEvent) {
		got = append(got, event)
	})

	progress := StartProgress(ctx, AnswerProgressStepRerank, nil)
	progress.Fail()
	progress.Finish(nil)

	if len(got) != 2 {
		t.Fatalf("reported %d events, want started then failed only: %+v", len(got), got)
	}
	if got[1].Status != AnswerProgressStatusFailed {
		t.Errorf("ended with %q, want the first end %q", got[1].Status, AnswerProgressStatusFailed)
	}
}

func TestAProgressDetailKeepsARealZeroAndOmitsTheRest(t *testing.T) {
	zero := 0
	raw, err := json.Marshal(AnswerProgressEvent{
		Step:   AnswerProgressStepSearch,
		Status: AnswerProgressStatusFinished,
		Detail: &AnswerProgressDetail{
			Technique: string(RetrievalTechniqueBM25),
			Sources:   &zero,
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded struct {
		Detail map[string]any `json:"detail"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded.Detail) != 2 || decoded.Detail["technique"] != "bm25" || decoded.Detail["sources"] != float64(0) {
		t.Errorf("detail = %v, want the technique and a real zero sources", decoded.Detail)
	}
	for _, unwanted := range []string{"query", "sub_questions", "step"} {
		if _, ok := decoded.Detail[unwanted]; ok {
			t.Errorf("detail = %v, want no %q", decoded.Detail, unwanted)
		}
	}

	raw, err = json.Marshal(AnswerProgressEvent{
		Step:   AnswerProgressStepGenerate,
		Status: AnswerProgressStatusStarted,
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), `"detail"`) {
		t.Errorf("JSON = %s, want no detail key when the step has none", raw)
	}
}
