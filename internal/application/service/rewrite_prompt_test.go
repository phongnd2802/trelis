package service

import (
	"testing"

	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
)

// renderRewriteSystem renders the rewrite prompt's system message for the same
// inputs the helper under test receives.
func renderRewriteSystem(t *testing.T, history []types.ConversationTurn, query, summary string) string {
	t.Helper()
	system, _, err := prompts.Render(promptRewrite, map[string]any{
		"summary": summary,
		"history": promptHistory(history),
		"query":   query,
	})
	if err != nil {
		t.Fatalf("render the rewrite prompt: %v", err)
	}
	return system
}

func TestRewriteTurnsWithoutASummaryIsUnchanged(t *testing.T) {
	turns, err := rewriteTurns(oneRewriteHistory(), "và năm 2024 thì sao?", "")
	if err != nil {
		t.Fatalf("rewriteTurns: %v", err)
	}

	if len(turns) != 2 || turns[0].Role != types.ChatRoleSystem ||
		turns[0].Content != renderRewriteSystem(t, oneRewriteHistory(), "và năm 2024 thì sao?", "") {
		t.Fatalf("rewrite turns = %+v, want the system prompt", turns)
	}
	want := "Q: Thuế TNCN là gì?\nA: Thuế TNCN là thuế thu nhập cá nhân.\n\n" +
		"Latest question: và năm 2024 thì sao?"
	if turns[1].Content != want {
		t.Errorf("rewrite user message = %q, want %q", turns[1].Content, want)
	}
}

func TestRewriteTurnsPutsTheSummaryBeforeTheKeptTurns(t *testing.T) {
	const summary = "Người dùng hỏi về thuế TNCN."
	turns, err := rewriteTurns(oneRewriteHistory(), "và năm 2024 thì sao?", summary)
	if err != nil {
		t.Fatalf("rewriteTurns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("rewrite turns = %+v, want a system and a user turn", turns)
	}
	want := "Earlier conversation (summary): " + summary + "\n\n" +
		"Q: Thuế TNCN là gì?\nA: Thuế TNCN là thuế thu nhập cá nhân.\n\n" +
		"Latest question: và năm 2024 thì sao?"
	if turns[1].Content != want {
		t.Errorf("rewrite user message = %q, want the summary first then the kept turns %q", turns[1].Content, want)
	}
}
