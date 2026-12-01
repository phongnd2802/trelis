package ingest

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/phongnd2802/trelis/internal/config"
	"github.com/phongnd2802/trelis/internal/types"
)

const (
	// parseAndChunkTimeout bounds one parse-and-chunk attempt; a large Source
	// File plus its parse can take minutes.
	parseAndChunkTimeout = 10 * time.Minute
	// embedBatchTimeout bounds one embed-batch attempt: one embeddings request
	// for up to EmbedBatchSize Chunks, plus the client's own retries on 429 or
	// 5xx inside that attempt. It needs far less than a parse does.
	embedBatchTimeout = 5 * time.Minute
	// activityAttempts is how often a retryable activity failure is retried
	// before the Document is marked failed.
	activityAttempts = 5
	// markFailedTimeout bounds the bookkeeping activity; it is short because
	// the workflow has no work left even if it fails.
	markFailedTimeout = time.Minute
	// markFailedAttempts is how often marking a Document failed is retried.
	markFailedAttempts = 3
	// deleteSupersededUploadsTimeout bounds one superseded-upload cleanup
	// attempt; a previous upload may hold several objects.
	deleteSupersededUploadsTimeout = 10 * time.Minute
	// deleteSupersededUploadsAttempts is how often the superseded-upload
	// cleanup is retried before the workflow gives up on it and leaves the
	// prefix to the reconciler.
	deleteSupersededUploadsAttempts = 3
	// deleteObjectsTimeout bounds one delete-objects attempt; a large prefix
	// may take several delete requests.
	deleteObjectsTimeout = 10 * time.Minute
	// deleteObjectsAttempts is how often the delete-objects activity is
	// retried before the cleanup workflow fails.
	deleteObjectsAttempts = 5
	// doclingActivityAttempts is how often a retryable conversion failure is
	// retried before the Document fails with "OCR service unavailable". A
	// rejection does not retry at all.
	doclingActivityAttempts = 3
	// defaultDoclingTimeout bounds one conversion when the workflow def names
	// no timeout, matching parsing.docling.timeout's default.
	defaultDoclingTimeout = 30 * time.Minute
	// defaultDoclingHeartbeatTimeout is the heartbeat interval assumed when
	// the workflow def names none; the worker passes max(1m, 5*poll interval).
	defaultDoclingHeartbeatTimeout = time.Minute
	// ocrUnavailableReason is what a Document records when the conversion
	// fails in a way no typed application error explains, such as exhausted
	// network retries or a heartbeat or start-to-close timeout. It names no
	// endpoint, body or file.
	ocrUnavailableReason = "OCR service unavailable"
	// maxReasonLength keeps a stored failure reason short enough to show
	// beside the Document.
	maxReasonLength = 500
)

// IngestWorkflow is the ingest workflow definition. It holds the model task
// queue and batch size because ActivityOptions and the fan-out shape are
// workflow code, not activity input: every run of one deployed version must
// schedule the same batches on the same queue for the rate limit to hold.
type IngestWorkflow struct {
	// ModelTaskQueue is the queue the embed batches run on, where
	// temporal.model_activities_per_second applies.
	ModelTaskQueue string
	// EmbedBatchSize is how many Chunks one embed-batch activity sends to the
	// provider. Zero falls back to config.DefaultEmbeddingBatchSize.
	EmbedBatchSize int
	// DoclingTimeout bounds one Docling conversion, from the submit through
	// the last poll. Zero uses defaultDoclingTimeout.
	DoclingTimeout time.Duration
	// DoclingHeartbeatTimeout is how long a conversion may go without a poll
	// before Temporal times the attempt out. The worker passes
	// max(1m, 5*poll interval); zero uses defaultDoclingHeartbeatTimeout.
	DoclingHeartbeatTimeout time.Duration
}

// doclingTimeout is the configured conversion bound, or its default.
func (w *IngestWorkflow) doclingTimeout() time.Duration {
	if w.DoclingTimeout > 0 {
		return w.DoclingTimeout
	}
	return defaultDoclingTimeout
}

// doclingHeartbeatTimeout is the configured conversion heartbeat timeout, or
// its default.
func (w *IngestWorkflow) doclingHeartbeatTimeout() time.Duration {
	if w.DoclingHeartbeatTimeout > 0 {
		return w.DoclingHeartbeatTimeout
	}
	return defaultDoclingHeartbeatTimeout
}

// Run parses and chunks one upload of a Document, removes the objects of
// earlier uploads once the new Chunks are committed, embeds every Chunk in
// batches on ModelTaskQueue, then marks the Document completed once no
// embedding is missing. Parse-and-chunk runs with retries; when it still
// fails, the workflow marks the Document failed with a short reason and ends.
// A Source File the parser reports as needing conversion (a scan, or a file
// anydoc could not read) is converted with docling-serve first, on its own
// activity with a heartbeat and DoclingTimeout, and the converted Markdown is
// then parsed and chunked as usual. A rejected conversion fails the Document
// with the converter's safe reason; exhausted network retries, a heartbeat
// timeout or a start-to-close timeout fail it with "OCR service unavailable"
// (ADR-0019). Each batch is scheduled up front and retried alone, so one
// transient model failure neither re-parses the Document nor repeats the
// batches that succeeded. A failed batch, or a complete step that still sees
// an unembedded Chunk, marks the Document failed exactly as a failed parse
// does. A Document that no longer exists, or whose upload a re-upload
// superseded, is the exception: there is no row of this upload to mark, so the
// workflow just ends. A failure removing the earlier uploads is logged and
// does not fail the Document: the #26 reconciler deletes the prefix once the
// Document completes. The input is only the Document and upload IDs and the
// batches pass only seq ranges (ADR-0005). The workflow does no I/O and reads
// no clock, so it stays deterministic.
//
// The input and the workflow ID changed for #25 (from the Document ID alone to
// the Document and upload IDs), and the parse activity gained the optional
// converted input for #76. Trelis has no production deployment, so no run in
// flight at deploy can replay against this code and no workflow.GetVersion is
// needed.
func (w *IngestWorkflow) Run(ctx workflow.Context, documentID, uploadID string) error {
	log := workflow.GetLogger(ctx)
	// No workflow.GetVersion is needed for the Ingest Events (#23): they are
	// written inside the existing activities, so the command sequence this
	// workflow schedules is unchanged and no run in flight replays against
	// different history.
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: parseAndChunkTimeout,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: activityAttempts},
	})

	var outcome types.ParseOutcome
	if err := workflow.ExecuteActivity(ctx, ParseAndChunkActivity, documentID, uploadID,
		(*types.ConvertedSource)(nil)).Get(ctx, &outcome); err != nil {
		return w.fail(ctx, documentID, uploadID, err)
	}
	if outcome.NeedsConversion != "" {
		var converted types.ConvertedSource
		convertCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: w.doclingTimeout(),
			HeartbeatTimeout:    w.doclingHeartbeatTimeout(),
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: doclingActivityAttempts},
		})
		if err := workflow.ExecuteActivity(convertCtx, ConvertWithDoclingActivity,
			documentID, uploadID, outcome.NeedsConversion).Get(convertCtx, &converted); err != nil {
			return w.failConversion(ctx, documentID, uploadID, err)
		}
		if err := workflow.ExecuteActivity(ctx, ParseAndChunkActivity, documentID, uploadID,
			&converted).Get(ctx, &outcome); err != nil {
			return w.fail(ctx, documentID, uploadID, err)
		}
	}
	chunks := outcome.Chunks

	// The new upload's Chunks are committed, so the previous upload's
	// objects are no longer needed (ADR-0006). A failure here is not the
	// Document's failure: the reconciler removes a replaced upload once the
	// Document has completed. A superseded run, though, must end.
	deleteCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: deleteSupersededUploadsTimeout,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: deleteSupersededUploadsAttempts},
	})
	if err := workflow.ExecuteActivity(deleteCtx, DeleteSupersededUploadsActivity, documentID, uploadID).Get(deleteCtx, nil); err != nil {
		if applicationErrorType(err) == supersededUploadType {
			return fmt.Errorf("ingest document %s: %w", documentID, err)
		}
		log.Warn("could not delete superseded uploads; the reconciler will retry",
			"document", documentID, "upload", uploadID, "error", err)
	}

	// No workflow.GetVersion is needed: #22 has not shipped, so no run of the
	// earlier one-embed-activity workflow is replayed against this code.
	batchSize := w.EmbedBatchSize
	if batchSize < 1 {
		batchSize = config.DefaultEmbeddingBatchSize
	}
	batchCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: embedBatchTimeout,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: activityAttempts},
	})
	batchCtx = workflow.WithTaskQueue(batchCtx, w.ModelTaskQueue)

	batches := make([]workflow.Future, 0, (chunks+batchSize-1)/batchSize)
	for from := 0; from < chunks; from += batchSize {
		to := min(from+batchSize, chunks)
		batches = append(batches, workflow.ExecuteActivity(batchCtx, EmbedBatchActivity, documentID, uploadID, from, to))
	}
	// Wait for every batch even after one fails: each future has already been
	// scheduled, and the first error is the one the Document records.
	var batchErr error
	for _, batch := range batches {
		if err := batch.Get(batchCtx, nil); err != nil && batchErr == nil {
			batchErr = err
		}
	}
	if batchErr != nil {
		return w.fail(ctx, documentID, uploadID, batchErr)
	}

	if err := workflow.ExecuteActivity(ctx, CompleteActivity, documentID, uploadID).Get(ctx, nil); err != nil {
		return w.fail(ctx, documentID, uploadID, err)
	}
	log.Info("ingest finished", "document", documentID, "upload", uploadID)
	return nil
}

// DeleteDocumentWorkflow is the cleanup workflow started after a Document
// row is deleted. It first asks Temporal to cancel the current upload's ingest
// workflow, whose ID carries the Document and upload IDs. A run that is
// missing or already closed is fine; any other cancel failure is logged and
// the workflow carries on, because removing the objects does not depend on
// the cancel. It then runs the idempotent delete-objects activity. The
// workflow passes only the Document and upload IDs and does no I/O, so it
// stays deterministic.
//
// The input changed for #25 (from the Document ID alone to the Document and
// upload IDs). Trelis has no production deployment, so no run in flight at
// deploy can replay against this code.
type DeleteDocumentWorkflow struct{}

// Run cancels the current upload's ingest workflow for documentID, then
// removes every object under the Document's prefix. A failed delete-objects
// activity fails the workflow after Temporal has retried it.
func (w *DeleteDocumentWorkflow) Run(ctx workflow.Context, documentID, uploadID string) error {
	log := workflow.GetLogger(ctx)
	if err := workflow.RequestCancelExternalWorkflow(ctx, ingestWorkflowID(documentID, uploadID), "").Get(ctx, nil); err != nil {
		var unknown *temporal.UnknownExternalWorkflowExecutionError
		if !errors.As(err, &unknown) {
			log.Warn("document delete: could not cancel the ingest workflow",
				"document", documentID, "upload", uploadID, "error", err)
		}
	}
	deleteCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: deleteObjectsTimeout,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: deleteObjectsAttempts},
	})
	if err := workflow.ExecuteActivity(deleteCtx, DeleteObjectsActivity, documentID).Get(deleteCtx, nil); err != nil {
		return fmt.Errorf("delete objects of document %s: %w", documentID, err)
	}
	return nil
}

// fail records cause on the Document and returns it, except for a Document
// that no longer exists or an upload a re-upload superseded: there is no row
// of this upload left to mark, and marking the new upload failed would be
// wrong. ctx carries the workflow's default activity options, so MarkFailed
// runs on the ingest queue rather than the model queue.
func (w *IngestWorkflow) fail(ctx workflow.Context, documentID, uploadID string, cause error) error {
	log := workflow.GetLogger(ctx)
	if err := w.cancellation(ctx, documentID, cause); err != nil {
		return err
	}
	switch applicationErrorType(cause) {
	case documentNotFoundType:
		log.Warn("the Document no longer exists; nothing to mark", "document", documentID)
		return fmt.Errorf("ingest document %s: %w", documentID, cause)
	case supersededUploadType:
		log.Warn("the upload was superseded; nothing to mark",
			"document", documentID, "upload", uploadID)
		return fmt.Errorf("ingest document %s: %w", documentID, cause)
	}
	return w.markFailed(ctx, documentID, uploadID, failureReason(cause), cause)
}

// failConversion is fail for a failed Docling conversion. A typed application
// error keeps its meaning: a rejected Source File fails with the converter's
// safe reason, and a gone Document or superseded upload leaves nothing to
// mark. Anything else (exhausted network retries, a heartbeat timeout, a
// start-to-close timeout) records exactly "OCR service unavailable", never
// the raw transport error.
func (w *IngestWorkflow) failConversion(ctx workflow.Context, documentID, uploadID string, cause error) error {
	if err := w.cancellation(ctx, documentID, cause); err != nil {
		return err
	}
	switch applicationErrorType(cause) {
	case documentNotFoundType, supersededUploadType, unparseableDocumentType,
		invalidDocumentIDType, invalidUploadIDType:
		return w.fail(ctx, documentID, uploadID, cause)
	}
	return w.markFailed(ctx, documentID, uploadID, ocrUnavailableReason, cause)
}

// cancellation returns the error a run being cancelled must end with, or nil
// when it is not cancelled. A cancellation means the Document was deleted: its
// row is gone, and a MarkFailed run with the cancelled context would fail
// anyway, so nothing is marked and no conversion reason is recorded. Both the
// context and the cause are checked: an activity that failed for real before
// the cancel arrived still reaches fail with its own error, and that run must
// close cancelled too. No workflow.GetVersion is needed: nothing before #24
// cancelled an ingest, so no run in flight has a cancellation in its history
// to replay against this branch.
func (w *IngestWorkflow) cancellation(ctx workflow.Context, documentID string, cause error) error {
	if err := ctx.Err(); errors.Is(err, workflow.ErrCanceled) {
		workflow.GetLogger(ctx).Info("ingest cancelled; the Document is gone", "document", documentID)
		return err
	}
	if temporal.IsCanceledError(cause) {
		workflow.GetLogger(ctx).Info("ingest cancelled; the Document is gone", "document", documentID)
		return cause
	}
	return nil
}

// markFailed records reason on the Document and returns cause wrapped with
// the Document ID. ctx carries the workflow's default activity options.
func (w *IngestWorkflow) markFailed(ctx workflow.Context, documentID, uploadID, reason string, cause error) error {
	log := workflow.GetLogger(ctx)
	log.Warn("ingest failed; marking the Document failed",
		"document", documentID, "upload", uploadID, "reason", reason)
	failCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: markFailedTimeout,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: markFailedAttempts},
	})
	if err := workflow.ExecuteActivity(failCtx, MarkFailedActivity, documentID, uploadID, reason).Get(failCtx, nil); err != nil {
		return fmt.Errorf("mark document %s failed: %w", documentID, err)
	}
	return fmt.Errorf("ingest document %s: %w", documentID, cause)
}

// failureReason turns an activity failure into the short reason stored on the
// Document. Only an application error type whose message was chosen to be
// shown carries one; for every other failure Temporal puts the raw Go error
// text in Message(), which can name an endpoint, bucket or key that must not
// reach a reader, so it gets the generic sentence.
func failureReason(err error) string {
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) {
		switch appErr.Type() {
		case unparseableDocumentType, embeddingUnconfiguredType:
			if msg := strings.TrimSpace(appErr.Message()); msg != "" {
				return truncate(msg)
			}
		}
	}
	return "the Document could not be ingested"
}

// applicationErrorType returns the Temporal application error type in err, or
// "" when err is not an application error.
func applicationErrorType(err error) string {
	var appErr *temporal.ApplicationError
	if errors.As(err, &appErr) {
		return appErr.Type()
	}
	return ""
}

// truncate caps a reason at maxReasonLength runes, marked as shortened.
func truncate(reason string) string {
	runes := []rune(reason)
	if len(runes) <= maxReasonLength {
		return reason
	}
	return string(runes[:maxReasonLength-1]) + "…"
}
