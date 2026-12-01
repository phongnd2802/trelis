package service

import (
	"strings"

	"github.com/phongnd2802/trelis/internal/types"
)

// promptRewrite is the embedded prompt that renders one query rewrite's chat
// turns.
const promptRewrite = "rewrite"

// promptHistoryTurn is one Conversation History turn as the rewrite and
// compact prompts carry it.
type promptHistoryTurn struct {
	Question string
	Answer   string
}

// rewriteTurns returns the chat turns for one query rewrite: the rendered
// system prompt and a user message carrying the summary of any older turns
// that no longer fit the budget, then the Conversation History oldest first as
// Q/A pairs, then the latest question. Each history answer is truncated to
// ConversationAnswerMaxRunes runes with an ellipsis when it was cut. Without
// a summary the user message is byte-identical to the one before compaction
// existed.
func rewriteTurns(history []types.ConversationTurn, query, summary string) ([]types.ChatTurn, error) {
	return chatTurns(promptRewrite, map[string]any{
		"summary": summary,
		"history": promptHistory(history),
		"query":   query,
	})
}

// promptHistory maps turns oldest first to the Q/A pairs both prompts render,
// each answer truncated to ConversationAnswerMaxRunes runes, so a turn costs
// the same in each.
func promptHistory(history []types.ConversationTurn) []promptHistoryTurn {
	turns := make([]promptHistoryTurn, len(history))
	for i, turn := range history {
		turns[i] = promptHistoryTurn{Question: turn.Question, Answer: turn.PromptAnswer()}
	}
	return turns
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
