package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
	"github.com/phongnd2802/trelis/internal/types/interfaces"
)

// ToolChunkSearch is the tool that finds Chunks of the Documents the caller
// can read.
const ToolChunkSearch = "chunk_search"

// promptChunkSearch is the embedded prompt that describes the tool.
const promptChunkSearch = "chunk_search"

// chunkSearchTool searches the caller's readable Documents with the answer
// request's retrieval settings.
type chunkSearchTool struct {
	retrieval   interfaces.RetrievalService
	description string
}

// NewChunkSearchTool returns the chunk_search tool over retrieval.
func NewChunkSearchTool(retrieval interfaces.RetrievalService) interfaces.AgentTool {
	description, _ := prompts.MustRender(promptChunkSearch, nil)
	return &chunkSearchTool{retrieval: retrieval, description: description}
}

func (t *chunkSearchTool) Name() string { return ToolChunkSearch }

func (t *chunkSearchTool) Description() string { return t.description }

func (t *chunkSearchTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "The search query, in the question's language."}
		},
		"required": ["query"]
	}`)
}

// Call searches with the model's query and the answer request's top_k and
// retrieval settings. Retrieval applies the Access List, so a Chunk the
// caller cannot read is never returned.
func (t *chunkSearchTool) Call(ctx context.Context, call types.AgentToolCall) (*types.AgentToolResult, error) {
	var arguments struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(call.Arguments, &arguments); err != nil {
		return nil, &types.AgentToolError{Message: "arguments must be a JSON object with a query"}
	}
	query := strings.TrimSpace(arguments.Query)
	if query == "" {
		return nil, &types.AgentToolError{Message: "query must not be blank"}
	}
	result, err := t.retrieval.Retrieve(ctx, &types.RetrievalRequest{
		Query:           query,
		TopK:            call.TopK,
		RetrievalConfig: call.RetrievalConfig,
	})
	if err != nil {
		// A retrieval validation error is a 4xx AppError the loop returns to
		// the model; any other failure ends the answer.
		return nil, err
	}
	if result == nil {
		return &types.AgentToolResult{Text: "0 chunks found."}, nil
	}
	return &types.AgentToolResult{
		Text:    fmt.Sprintf("%d chunks found.", len(result.Results)),
		Sources: result.Results,
		Usage:   result.ChatUsage,
	}, nil
}
