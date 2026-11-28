package service

import (
	"github.com/phongnd2802/trelis/internal/types"
)

// hydeSystemPrompt is the system message of a HyDE call: one short passage,
// written as it would appear in a document, that answers the question.
const hydeSystemPrompt = `Write one short passage, as it would appear in a document, that answers the question. ` +
	`Write the passage in the language of the question. ` +
	`Output only the passage, with no explanation, labels or quotation marks. ` +
	`It is fine for the passage to contain plausible but unverified details.`

// hydeTurns returns the chat turns for one HyDE call: the system prompt and a
// user message carrying the question.
func hydeTurns(query string) []types.ChatTurn {
	return []types.ChatTurn{
		{Role: types.ChatRoleSystem, Content: hydeSystemPrompt},
		{Role: types.ChatRoleUser, Content: query},
	}
}
