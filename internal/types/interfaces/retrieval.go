package interfaces

import (
	"context"

	"github.com/phongnd2802/trelis/internal/types"
)

// RetrievalService answers a query with ranked Chunks, always only from the
// Documents the Principal in ctx can read. Retrieve validates the config
// against the Retrieval Techniques this build implements and runs every
// candidate one it names, fusing several with Reciprocal Rank Fusion and
// reranking when the config asks for it; it answers with *errors.AppError for
// anything the client should see.
type RetrievalService interface {
	// CheckConfig returns the error Retrieve would answer for req before doing
	// any work: a validation error for a config this build cannot run, or the
	// service-unavailable error a missing model role it names would give. It
	// makes no model call and searches nothing, so a streamed answer can call
	// it before opening its stream and keep those errors JSON.
	CheckConfig(req *types.RetrievalRequest) error

	// Retrieve validates req, resolves the caller's readable Documents, runs
	// the requested candidate Retrieval Techniques over them and returns their
	// ranked Chunks, fused when more than one ran and reranked when requested,
	// with the trace of the steps it took.
	Retrieve(ctx context.Context, req *types.RetrievalRequest) (*types.RetrievalResult, error)
}

// HistoryCompactor prepares Conversation History for a prompt. The retrieval
// service implements it with the same budget and compaction call its
// query_rewrite stage uses, so an Agent Answer carries history exactly as a
// Pipeline Answer does.
type HistoryCompactor interface {
	// CompactHistory returns history's turns kept verbatim and the summary of
	// the older ones, with the compact_history trace step and usage of the
	// chat call that wrote it. A history that fits the budget returns every
	// turn, no summary and a zero Step.
	CompactHistory(ctx context.Context, history []types.ConversationTurn) (*types.CompactedHistory, error)
}

// RetrievalWithHistory is the retrieval use case with its Conversation
// History compaction. Both share one history budget, so an answer compacts
// history with exactly the rules the query_rewrite stage uses.
type RetrievalWithHistory interface {
	RetrievalService
	HistoryCompactor
}
