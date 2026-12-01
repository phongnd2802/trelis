package service

import (
	"slices"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/prompts"
	"github.com/phongnd2802/trelis/internal/types"
)

// historyTurnSeqs returns the seq of every turn, so a split can be compared
// without comparing the turns' slices.
func historyTurnSeqs(turns []types.ConversationTurn) []int64 {
	seqs := make([]int64, len(turns))
	for i, turn := range turns {
		seqs[i] = turn.Seq
	}
	return seqs
}

// smallHistory is three turns whose questions and answers are one rune per
// character, so a budget can be written as a number of turns' worth of text.
func smallHistory() []types.ConversationTurn {
	return []types.ConversationTurn{
		{Seq: 1, Question: "aaaa", Answer: "bbbb"},
		{Seq: 2, Question: "cccc", Answer: "dddd"},
		{Seq: 3, Question: "eeee", Answer: "ffff"},
	}
}

func TestSplitHistoryKeepsEveryTurnWhenItFits(t *testing.T) {
	history := smallHistory()
	older, kept := splitHistory(history, 24)

	if len(older) != 0 {
		t.Errorf("older = %v, want none when every turn fits", historyTurnSeqs(older))
	}
	if got := historyTurnSeqs(kept); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Errorf("kept = %v, want every turn oldest first", got)
	}
}

func TestSplitHistoryKeepsTheNewestTurnsWithinTheBudget(t *testing.T) {
	for name, tc := range map[string]struct {
		budget int
		older  []int64
		kept   []int64
	}{
		"exact boundary for two turns": {budget: 16, older: []int64{1}, kept: []int64{2, 3}},
		"one turn fits":                {budget: 8, older: []int64{1, 2}, kept: []int64{3}},
		"no room but the latest":       {budget: 0, older: []int64{1, 2}, kept: []int64{3}},
		"room for all":                 {budget: 24, older: nil, kept: []int64{1, 2, 3}},
	} {
		t.Run(name, func(t *testing.T) {
			older, kept := splitHistory(smallHistory(), tc.budget)
			if got := historyTurnSeqs(older); !slices.Equal(got, tc.older) {
				t.Errorf("older = %v, want %v", got, tc.older)
			}
			if got := historyTurnSeqs(kept); !slices.Equal(got, tc.kept) {
				t.Errorf("kept = %v, want %v", got, tc.kept)
			}
		})
	}
}

func TestSplitHistoryAlwaysKeepsTheLatestTurnOverBudget(t *testing.T) {
	history := []types.ConversationTurn{
		{Seq: 1, Question: "q", Answer: "a"},
		{Seq: 2, Question: "q", Answer: strings.Repeat("x", 100)},
	}
	older, kept := splitHistory(history, 10)

	if got := historyTurnSeqs(older); !slices.Equal(got, []int64{1}) {
		t.Errorf("older = %v, want the turn before the over-budget latest", got)
	}
	if got := historyTurnSeqs(kept); !slices.Equal(got, []int64{2}) {
		t.Errorf("kept = %v, want the latest turn even though it alone exceeds the budget", got)
	}
}

func TestSplitHistoryCountsAnAnswerTruncatedTheWayTheRewriteDoes(t *testing.T) {
	// The answer is 200 runes over the rewrite's cut, so the turn costs
	// exactly the truncated answer plus one question rune.
	history := []types.ConversationTurn{{
		Seq: 1, Question: "q", Answer: strings.Repeat("x", types.ConversationAnswerMaxRunes+200),
	}}
	budget := types.ConversationAnswerMaxRunes + 1
	older, kept := splitHistory(history, budget)

	if len(older) != 0 || len(kept) != 1 {
		t.Errorf("older/kept = %v/%v, want the turn kept at the truncated cost %d",
			historyTurnSeqs(older), historyTurnSeqs(kept), budget)
	}
}

func TestCompactTurnsCarriesTheOlderTurnsOldestFirst(t *testing.T) {
	older := []types.ConversationTurn{
		{Seq: 1, Question: "first", Answer: strings.Repeat("a", types.ConversationAnswerMaxRunes+10)},
		{Seq: 2, Question: "second", Answer: "short"},
	}
	turns, err := compactTurns(older)
	if err != nil {
		t.Fatalf("compactTurns: %v", err)
	}
	system, _, err := prompts.Render(promptCompact, map[string]any{"history": promptHistory(older)})
	if err != nil {
		t.Fatalf("render the compact prompt: %v", err)
	}

	if len(turns) != 2 || turns[0].Role != types.ChatRoleSystem || turns[0].Content != system {
		t.Fatalf("compact turns = %+v, want the system prompt", turns)
	}
	user := turns[1].Content
	if first, second := strings.Index(user, "Q: first"), strings.Index(user, "Q: second"); first < 0 ||
		second < 0 || first > second {
		t.Errorf("compact user message %q does not carry the turns oldest first", user)
	}
	if !strings.Contains(user, "A: "+strings.Repeat("a", types.ConversationAnswerMaxRunes)+"…") {
		t.Errorf("compact user message %q does not carry the answer cut to %d runes",
			user, types.ConversationAnswerMaxRunes)
	}
}
