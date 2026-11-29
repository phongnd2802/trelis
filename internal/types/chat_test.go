package types

import "testing"

func TestTokenUsageAddSumsEveryCount(t *testing.T) {
	first := TokenUsage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}
	second := TokenUsage{PromptTokens: 4, CompletionTokens: 1, TotalTokens: 5}

	got := first.Add(second)
	if want := (TokenUsage{PromptTokens: 7, CompletionTokens: 3, TotalTokens: 10}); got != want {
		t.Errorf("Add = %+v, want %+v", got, want)
	}
	if first != (TokenUsage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}) {
		t.Errorf("Add changed its receiver to %+v, want it unchanged", first)
	}
}
