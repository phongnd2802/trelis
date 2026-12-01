package service

import (
	"github.com/phongnd2802/trelis/internal/types"
)

// promptAnswer is the embedded prompt that renders one Pipeline Answer's chat
// turns.
const promptAnswer = "answer"

// answerSource is one numbered source as the answer prompt carries it.
type answerSource struct {
	Marker int
	Text   string
}

// answerTurns returns the chat turns for one answer: the rendered system
// prompt and a user message listing the sources in retrieval order as
// [1]..[n], each with its text, then the question.
func answerTurns(query string, results []types.RetrievedChunk) ([]types.ChatTurn, error) {
	sources := make([]answerSource, len(results))
	for i, result := range results {
		sources[i] = answerSource{Marker: i + 1, Text: retrievedChunkText(result)}
	}
	return chatTurns(promptAnswer, map[string]any{
		"sources": sources,
		"query":   query,
	})
}

// retrievedChunkText is the text a source is shown with: chunkText's context
// header above content, the same text ingest embedded.
func retrievedChunkText(c types.RetrievedChunk) string {
	return chunkText(&types.Chunk{Content: c.Content, ContextHeader: c.ContextHeader})
}
