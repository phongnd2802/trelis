package types

import "context"

// AnswerProgressObserver receives each Answer Event of type progress.
type AnswerProgressObserver func(AnswerProgressEvent)

// progressObserverKey is the context key of the observer a streamed answer
// installs.
type progressObserverKey struct{}

// WithProgress returns ctx carrying observe, which every step that reports
// progress calls through ReportProgress. A streamed answer installs one that
// appends to its Answer Event hub, so a client sees what the answer is doing
// before its first token. POST /retrieve and the JSON answer install none, so
// their steps report nowhere. A nil observer leaves ctx unchanged.
func WithProgress(ctx context.Context, observe AnswerProgressObserver) context.Context {
	if observe == nil {
		return ctx
	}
	return context.WithValue(ctx, progressObserverKey{}, observe)
}

// ReportProgress reports a progress Answer Event to the observer ctx carries,
// if any. It is a no-op without one, so a service can report
// unconditionally.
func ReportProgress(ctx context.Context, event AnswerProgressEvent) {
	if observe, ok := ctx.Value(progressObserverKey{}).(AnswerProgressObserver); ok {
		observe(event)
	}
}

// Progress is one step of a streamed answer that has reported started.
// Finish reports it finished and Fail reports it failed; only the first end is
// reported, so a step ends exactly once.
type Progress struct {
	ctx    context.Context
	step   AnswerProgressStep
	detail *AnswerProgressDetail
	ended  bool
}

// StartProgress reports step started with detail as a progress Answer Event
// and returns the handle that ends it. The detail stays with the handle, so
// Fail can repeat the field that identifies the step.
func StartProgress(ctx context.Context, step AnswerProgressStep, detail *AnswerProgressDetail) *Progress {
	progress := &Progress{ctx: ctx, step: step, detail: detail}
	ReportProgress(ctx, AnswerProgressEvent{
		Step: step, Status: AnswerProgressStatusStarted, Detail: detail,
	})
	return progress
}

// Finish reports the step finished with detail.
func (p *Progress) Finish(detail *AnswerProgressDetail) {
	p.end(AnswerProgressStatusFinished, detail)
}

// Fail reports the step failed. It keeps the field that identifies the step
// across statuses, the technique on search and the step number on think, so a
// client can pair the failure with its start; every other field is left out.
func (p *Progress) Fail() {
	p.end(AnswerProgressStatusFailed, p.failureDetail())
}

// end reports one status for the step, at most once.
func (p *Progress) end(status AnswerProgressStatus, detail *AnswerProgressDetail) {
	if p.ended {
		return
	}
	p.ended = true
	ReportProgress(p.ctx, AnswerProgressEvent{Step: p.step, Status: status, Detail: detail})
}

// failureDetail is the detail a failed step keeps: only what identifies it.
func (p *Progress) failureDetail() *AnswerProgressDetail {
	if p.detail == nil {
		return nil
	}
	if p.detail.Technique == "" && p.detail.Step == 0 {
		return nil
	}
	return &AnswerProgressDetail{Technique: p.detail.Technique, Step: p.detail.Step}
}
