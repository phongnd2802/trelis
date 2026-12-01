package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/phongnd2802/trelis/internal/application/repository"
	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// ToolDocumentRead is the tool that reads consecutive Chunks of one Document.
const ToolDocumentRead = "document_read"

// promptDocumentRead is the embedded prompt that describes the tool.
const promptDocumentRead = "document_read"

// How many Chunks document_read returns when the model leaves limit out, and
// the most it may ask for.
const (
	documentReadLimitDefault = 5
	documentReadLimitMax     = 20
)

// documentReadTool reads a Document's Chunks in seq order, only when the
// caller can read the Document.
type documentReadTool struct {
	chunks      interfaces.ChunkReader
	description string
}

// NewDocumentReadTool returns the document_read tool over chunks.
func NewDocumentReadTool(chunks interfaces.ChunkReader) interfaces.AgentTool {
	description, _ := prompts.MustRender(promptDocumentRead, nil)
	return &documentReadTool{chunks: chunks, description: description}
}

func (t *documentReadTool) Name() string { return ToolDocumentRead }

func (t *documentReadTool) Description() string { return t.description }

func (t *documentReadTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"document_id": {"type": "string", "description": "The Document to read, from a chunk_search result."},
			"from_seq": {"type": "integer", "minimum": 0, "description": "The first Chunk seq to return; defaults to 0."},
			"limit": {"type": "integer", "minimum": 1, "maximum": 20, "description": "How many Chunks to return; defaults to 5 and is capped at 20."}
		},
		"required": ["document_id"]
	}`)
}

// Call reads the requested window. A Document that does not exist and one the
// caller cannot read both answer "document not found", so the model cannot
// learn what exists.
func (t *documentReadTool) Call(ctx context.Context, call types.AgentToolCall) (*types.AgentToolResult, error) {
	var arguments struct {
		DocumentID string `json:"document_id"`
		FromSeq    *int   `json:"from_seq"`
		Limit      *int   `json:"limit"`
	}
	if err := json.Unmarshal(call.Arguments, &arguments); err != nil {
		return nil, &types.AgentToolError{Message: "arguments must be a JSON object with a document_id"}
	}
	documentID, err := uuid.Parse(strings.TrimSpace(arguments.DocumentID))
	if err != nil {
		return nil, &types.AgentToolError{Message: "document_id must be a UUID"}
	}
	fromSeq := 0
	if arguments.FromSeq != nil {
		if *arguments.FromSeq < 0 {
			return nil, &types.AgentToolError{Message: "from_seq must not be negative"}
		}
		fromSeq = *arguments.FromSeq
	}
	limit := documentReadLimitDefault
	if arguments.Limit != nil {
		if *arguments.Limit < 1 {
			return nil, &types.AgentToolError{Message: "limit must be at least 1"}
		}
		limit = min(*arguments.Limit, documentReadLimitMax)
	}
	principal, ok := types.PrincipalFromContext(ctx)
	if !ok {
		return nil, errors.New("document_read: no authenticated principal in context")
	}

	chunks, err := t.chunks.ListReadableDocumentChunks(ctx, principal.ID, documentID, fromSeq, limit)
	if err != nil {
		if errors.Is(err, repository.ErrDocumentNotFound) {
			return nil, &types.AgentToolError{Message: "document not found"}
		}
		return nil, err
	}
	sources := make([]types.RetrievedChunk, 0, len(chunks))
	for _, chunk := range chunks {
		sources = append(sources, types.RetrievedChunk{
			ChunkID:       chunk.ID,
			DocumentID:    chunk.DocumentID,
			Seq:           chunk.Seq,
			Content:       chunk.Content,
			ContextHeader: chunk.ContextHeader,
			// A Document read has no per-technique score or rank, but the
			// answer's debug results must still carry objects: a client
			// decodes them as maps, and null is not a map.
			Scores: map[types.RetrievalTechnique]float64{},
			Ranks:  map[types.RetrievalTechnique]int{},
		})
	}
	text := fmt.Sprintf("%d chunks from seq %d.", len(sources), fromSeq)
	return &types.AgentToolResult{Text: text, Sources: sources}, nil
}
