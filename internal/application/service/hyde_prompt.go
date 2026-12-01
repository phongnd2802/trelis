package service

import (
	"github.com/phongnd2802/trelis/internal/types"
)

// promptHyDE is the embedded prompt that renders one HyDE call's chat turns.
const promptHyDE = "hyde"

// hydeTurns returns the chat turns for one HyDE call: the rendered system
// prompt and a user message carrying the question.
func hydeTurns(query string) ([]types.ChatTurn, error) {
	return chatTurns(promptHyDE, map[string]any{"query": query})
}
