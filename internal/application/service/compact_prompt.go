package service

import "github.com/phongnd2802/trelis/internal/types"

// promptCompact is the embedded prompt that renders one Conversation History
// compaction's chat turns.
const promptCompact = "compact"

// compactTurns returns the chat turns for one compaction: the rendered system
// prompt and a user message carrying the older turns oldest first as Q/A
// pairs, each answer truncated to ConversationAnswerMaxRunes runes.
func compactTurns(older []types.ConversationTurn) ([]types.ChatTurn, error) {
	return chatTurns(promptCompact, map[string]any{
		"history": promptHistory(older),
	})
}
