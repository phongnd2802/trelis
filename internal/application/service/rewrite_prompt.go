package service

import (
	"fmt"
	"strings"

	"github.com/phongnd2802/trelis/internal/types"
)

// rewriteAnswerMaxRunes is how much of each Conversation History answer a
// rewrite prompt carries. An answer is the longest part of the history, so
// cutting it keeps the prompt small without hiding the question's subject.
const rewriteAnswerMaxRunes = 1000

// rewriteSystemPrompt is the system message of a query rewrite: one
// standalone search query, in the question's language, with earlier turns
// resolved.
const rewriteSystemPrompt = `Rewrite the latest question as one standalone search query that makes sense without the conversation. ` +
	`Resolve pronouns and references to earlier turns, for example "and what about 2024?" becomes a query naming what the conversation was about and 2024. ` +
	`Write the query in the language of the latest question. ` +
	`Output only the query, with no explanation, labels or quotation marks.`

// rewriteTurns returns the chat turns for one query rewrite: the system
// prompt and a user message carrying the summary of any older turns that no
// longer fit the budget, then the Conversation History oldest first as
// Q/A pairs, then the latest question. Each history answer is truncated to
// rewriteAnswerMaxRunes runes with an ellipsis when it was cut. Without a
// summary the user message is byte-identical to the one before compaction
// existed.
func rewriteTurns(history []types.ConversationTurn, query, summary string) []types.ChatTurn {
	var b strings.Builder
	if summary != "" {
		fmt.Fprintf(&b, "Earlier conversation (summary): %s\n\n", summary)
	}
	b.WriteString(renderHistory(history))
	b.WriteString("Latest question: ")
	b.WriteString(query)
	return []types.ChatTurn{
		{Role: types.ChatRoleSystem, Content: rewriteSystemPrompt},
		{Role: types.ChatRoleUser, Content: b.String()},
	}
}

// renderHistory renders turns oldest first as Q/A pairs, each answer
// truncated to rewriteAnswerMaxRunes runes. Both the rewrite prompt and the
// compaction prompt carry history this way, so a turn costs the same in each.
func renderHistory(history []types.ConversationTurn) string {
	var b strings.Builder
	for _, turn := range history {
		fmt.Fprintf(&b, "Q: %s\nA: %s\n\n", turn.Question, truncateAnswer(turn.Answer))
	}
	return b.String()
}

// truncateAnswer cuts answer to rewriteAnswerMaxRunes runes, appending an
// ellipsis when it was cut.
func truncateAnswer(answer string) string {
	runes := []rune(answer)
	if len(runes) <= rewriteAnswerMaxRunes {
		return answer
	}
	return string(runes[:rewriteAnswerMaxRunes]) + "…"
}

// cutRunes trims s and cuts it to at most n runes. A blank result means the
// reply carried no usable text.
func cutRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if runes := []rune(s); len(runes) > n {
		return string(runes[:n])
	}
	return s
}
