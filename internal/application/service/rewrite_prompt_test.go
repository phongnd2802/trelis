package service

import (
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

func TestRewriteTurnsWithoutASummaryIsUnchanged(t *testing.T) {
	turns := rewriteTurns(oneRewriteHistory(), "và năm 2024 thì sao?", "")

	if len(turns) != 2 || turns[0].Role != types.ChatRoleSystem || turns[0].Content != rewriteSystemPrompt {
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
	turns := rewriteTurns(oneRewriteHistory(), "và năm 2024 thì sao?", summary)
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
