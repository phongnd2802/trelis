package ingest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/phongnd2802/trelis/internal/chunker"
	"github.com/phongnd2802/trelis/internal/logger"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// fakeIngestService answers ParseAndChunk and ConvertSource with fixed
// results and records what the activities passed in; the other methods are
// never called here, so the embedded interface can stay nil.
type fakeIngestService struct {
	interfaces.IngestService
	report    types.ChunkingResult
	attempt   int
	uploadID  uuid.UUID
	converted *types.ConvertedSource
	// convertedSource and convertErr are what ConvertSource answers.
	convertedSource types.ConvertedSource
	convertErr      error
	convertReason   types.ConversionReason
	heartbeatCalls  int
}

func (f *fakeIngestService) ParseAndChunk(_ context.Context, _ uuid.UUID, uploadID uuid.UUID,
	attempt int, converted *types.ConvertedSource,
) (types.ChunkingResult, error) {
	f.attempt = attempt
	f.uploadID = uploadID
	f.converted = converted
	return f.report, nil
}

func (f *fakeIngestService) ConvertSource(_ context.Context, _ uuid.UUID, _ uuid.UUID,
	reason types.ConversionReason, heartbeat func(),
) (types.ConvertedSource, error) {
	f.convertReason = reason
	if heartbeat != nil {
		heartbeat()
		f.heartbeatCalls++
	}
	return f.convertedSource, f.convertErr
}

func TestParseAndChunkActivityLogsTheChunkingReport(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	previous := zap.L()
	zap.ReplaceGlobals(zap.New(core))
	t.Cleanup(func() { zap.ReplaceGlobals(previous) })

	documentID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000d1")
	uploadID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000e1")
	report := types.ChunkingResult{
		Chunks:       7,
		ParentChunks: 2,
		Tier:         string(chunker.TierHeuristic),
		TierChain:    []string{string(chunker.TierHeuristic), string(chunker.TierRecursive)},
		Rejected: []types.ChunkingRejection{
			{Tier: string(chunker.TierHeading), Reason: "chunk 0 at [0,12) cuts a protected span"},
		},
	}
	service := &fakeIngestService{report: report}
	activity := NewActivities(service, nil)

	// The activity environment supplies the activity context ParseAndChunk
	// reads its attempt from, which a direct call does not.
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.ParseAndChunk)
	val, err := env.ExecuteActivity(activity.ParseAndChunk, documentID.String(), uploadID.String(),
		(*types.ConvertedSource)(nil))
	if err != nil {
		t.Fatalf("ParseAndChunk: %v", err)
	}
	var got types.ParseOutcome
	if err := val.Get(&got); err != nil {
		t.Fatalf("read ParseAndChunk result: %v", err)
	}
	if got.Chunks != report.Chunks || got.NeedsConversion != "" {
		t.Errorf("ParseAndChunk = %+v, want the stored Chunk count and no conversion", got)
	}
	if service.attempt != 1 {
		t.Errorf("service got attempt %d, want the activity's first attempt 1", service.attempt)
	}
	if service.uploadID != uploadID {
		t.Errorf("service got upload %s, want %s", service.uploadID, uploadID)
	}

	entries := logs.FilterMessage("ingest: Chunks stored").All()
	if len(entries) != 1 {
		t.Fatalf("logger saw %d Chunks stored lines, want one per Document: %v", len(entries), logs.All())
	}
	entry := entries[0]
	if entry.Level != zapcore.InfoLevel {
		t.Errorf("level = %v, want INFO", entry.Level)
	}
	fields := entry.ContextMap()
	want := map[string]any{
		"chunks":         int64(7),
		"parent_chunks":  int64(2),
		"tier":           string(chunker.TierHeuristic),
		"tier_chain":     []string{string(chunker.TierHeuristic), string(chunker.TierRecursive)},
		"rejected_tiers": []string{"heading: chunk 0 at [0,12) cuts a protected span"},
	}
	for key, value := range want {
		if fmt.Sprint(fields[key]) != fmt.Sprint(value) {
			t.Errorf("%s = %v, want %v", key, fields[key], value)
		}
	}
	if fmt.Sprint(fields["document"]) != documentID.String() {
		t.Errorf("document = %v, want %s", fields["document"], documentID)
	}
	if fmt.Sprint(fields["upload"]) != uploadID.String() {
		t.Errorf("upload = %v, want %s", fields["upload"], uploadID)
	}
	// The line carries IDs, counts and fixed validator reasons only. The
	// activity never receives Chunk text, so no content field or value can
	// appear; assert the shape rather than trusting the caller.
	if len(fields) != len(want)+2 {
		t.Errorf("log fields = %v, want document and upload plus %d report fields", fields, len(want))
	}
	if line := fmt.Sprint(entry); strings.Contains(line, "context_header") || strings.Contains(line, "content") {
		t.Errorf("the Chunks stored line carries Chunk content: %s", line)
	}
}

func TestParseAndChunkActivityReportsTheConversionReason(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	previous := zap.L()
	zap.ReplaceGlobals(zap.New(core))
	t.Cleanup(func() { zap.ReplaceGlobals(previous) })

	documentID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000d7")
	uploadID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000e7")
	service := &fakeIngestService{report: types.ChunkingResult{
		NeedsConversion: types.ConversionReasonScanned,
	}}
	activity := NewActivities(service, nil)

	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.ParseAndChunk)
	val, err := env.ExecuteActivity(activity.ParseAndChunk, documentID.String(), uploadID.String(),
		(*types.ConvertedSource)(nil))
	if err != nil {
		t.Fatalf("ParseAndChunk: %v", err)
	}
	var got types.ParseOutcome
	if err := val.Get(&got); err != nil {
		t.Fatalf("read ParseAndChunk result: %v", err)
	}
	if got.NeedsConversion != types.ConversionReasonScanned || got.Chunks != 0 {
		t.Errorf("ParseAndChunk = %+v, want the scanned reason and no Chunks", got)
	}
	entries := logs.FilterMessage("ingest: Source File needs conversion").All()
	if len(entries) != 1 || entries[0].ContextMap()["reason"] != string(types.ConversionReasonScanned) {
		t.Errorf("logger saw %v, want one conversion line with the reason", logs.All())
	}
	if _, ok := entries[0].ContextMap()["chunks"]; ok {
		t.Errorf("conversion line = %v, want no chunks field, which is always 0 there", entries[0].ContextMap())
	}
}

func TestConvertWithDoclingActivityConvertsAndHeartbeats(t *testing.T) {
	documentID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000d8")
	uploadID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000e8")
	service := &fakeIngestService{convertedSource: types.ConvertedSource{
		Converter: types.DocumentParserDocling,
		Key:       "converted.md",
	}}
	activity := NewActivities(service, nil)

	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.ConvertWithDocling)
	val, err := env.ExecuteActivity(activity.ConvertWithDocling, documentID.String(), uploadID.String(),
		types.ConversionReasonScanned)
	if err != nil {
		t.Fatalf("ConvertWithDocling: %v", err)
	}
	var converted types.ConvertedSource
	if err := val.Get(&converted); err != nil {
		t.Fatalf("read ConvertWithDocling result: %v", err)
	}
	if converted.Converter != types.DocumentParserDocling || converted.Key != "converted.md" {
		t.Errorf("converted = %+v, want the service's converted Source", converted)
	}
	if service.convertReason != types.ConversionReasonScanned {
		t.Errorf("reason = %q, want %q", service.convertReason, types.ConversionReasonScanned)
	}
	if service.heartbeatCalls != 1 {
		t.Errorf("heartbeats = %d, want one through the activity's callback", service.heartbeatCalls)
	}
}

func TestConvertWithDoclingActivityMapsARejectionToUnparseable(t *testing.T) {
	documentID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000d9")
	uploadID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000e9")
	service := &fakeIngestService{convertErr: types.NewUnparseableError(
		"the Source File could not be parsed", nil)}
	activity := NewActivities(service, nil)

	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.ConvertWithDocling)
	_, err := env.ExecuteActivity(activity.ConvertWithDocling, documentID.String(), uploadID.String(),
		types.ConversionReasonAnydocError)
	if err == nil {
		t.Fatal("ConvertWithDocling = nil, want the rejection reported")
	}
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != unparseableDocumentType {
		t.Fatalf("error = %v, want a non-retryable %s application error", err, unparseableDocumentType)
	}
	if appErr.Message() != "the Source File could not be parsed" {
		t.Errorf("message = %q, want the safe reason", appErr.Message())
	}
}

// fakeCleanupService records the Documents whose objects it was asked to
// delete.
type fakeCleanupService struct {
	interfaces.DocumentCleanupService
	deleted []uuid.UUID
}

func (f *fakeCleanupService) DeleteDocumentObjects(_ context.Context, documentID uuid.UUID) error {
	f.deleted = append(f.deleted, documentID)
	return nil
}

func TestDeleteObjectsActivityCallsTheCleanupServiceWithTheDocumentID(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContext(context.Background(), zap.New(core))
	documentID := uuid.MustParse("0190d2a8-0000-7000-8000-0000000000d2")
	cleanup := &fakeCleanupService{}
	activity := NewActivities(nil, cleanup)

	if err := activity.DeleteObjects(ctx, documentID.String()); err != nil {
		t.Fatalf("DeleteObjects: %v", err)
	}
	if !slices.Equal(cleanup.deleted, []uuid.UUID{documentID}) {
		t.Errorf("DeleteDocumentObjects called with %v, want once with %s", cleanup.deleted, documentID)
	}
	entries := logs.FilterMessage("document delete: objects removed").All()
	if len(entries) != 1 {
		t.Fatalf("logger saw %d objects removed lines, want one: %v", len(entries), logs.All())
	}
	if got := entries[0].ContextMap()["document"]; got != documentID.String() {
		t.Errorf("document = %v, want %s", got, documentID)
	}
}
