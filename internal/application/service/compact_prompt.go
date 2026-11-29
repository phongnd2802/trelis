package service

import "github.com/phongnd2802/trelis/internal/types"

// compactSystemPrompt is the system message of a Conversation History
// compaction: one short passage that keeps what a follow-up may refer to, in
// the conversation's language.
const compactSystemPrompt = `Summarize the earlier turns of this conversation into one short passage. ` +
	`Keep every entity, document name, number and date a follow-up question may refer to. ` +
	`Write the summary in the language of the conversation. ` +
	`Output only the summary, with no explanation, labels or quotation marks.`

// compactTurns returns the chat turns for one compaction: the system prompt
// and a user message carrying the older turns oldest first as Q/A pairs, each
// answer truncated to ConversationAnswerMaxRunes runes.
func compactTurns(older []types.ConversationTurn) []types.ChatTurn {
	return []types.ChatTurn{
		{Role: types.ChatRoleSystem, Content: compactSystemPrompt},
		{Role: types.ChatRoleUser, Content: renderHistory(older)},
	}
}
