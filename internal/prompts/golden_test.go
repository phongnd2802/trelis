package prompts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/phongnd2802/trelis/internal/types"
)

// goldenQuery and the fixtures below are the fixed inputs the goldens were
// written with before the migration, when the prompts were still Go strings.
const goldenQuery = "Thuế thu nhập cá nhân năm 2024 là bao nhiêu?"

// goldenSource is one numbered source as the answer prompt receives it.
type goldenSource struct {
	Marker int
	Text   string
}

// goldenHistoryTurn is one Conversation History turn as the rewrite and
// compact prompts receive it.
type goldenHistoryTurn struct {
	Question string
	Answer   string
}

// TestEmbeddedPromptsMatchGoldens renders every embedded prompt with fixed
// inputs and compares both sides with the text captured before the migration
// from Go constants to YAML. TRELIS_PROMPTS_UPDATE_GOLDEN=1 rewrites the
// goldens for an intended prompt change.
func TestEmbeddedPromptsMatchGoldens(t *testing.T) {
	const summary = "Người dùng hỏi về thuế TNCN."
	sources := []goldenSource{
		{Marker: 1, Text: "Mức thuế suất thấp nhất là 5%."},
		{Marker: 2, Text: "Luật Thuế TNCN — Điều 7\n\nMức thuế suất cao nhất là 35%."},
		{Marker: 3, Text: "Kỳ tính thuế là năm dương lịch."},
	}
	history := []goldenHistoryTurn{
		{Question: "Thuế TNCN là gì?", Answer: "Thuế TNCN là thuế thu nhập cá nhân."},
		{Question: "Ai phải nộp?", Answer: "Cá nhân cư trú và cá nhân không cư trú."},
	}
	longTurn := types.ConversationTurn{
		Question: "Giải thích thuế TNCN.",
		Answer:   strings.Repeat("x", types.ConversationAnswerMaxRunes+10),
	}
	longHistory := []goldenHistoryTurn{
		{Question: longTurn.Question, Answer: longTurn.PromptAnswer()},
	}

	cases := map[string]struct {
		prompt string
		vars   map[string]any
	}{
		"answer-0-sources":     {"answer", map[string]any{"sources": []goldenSource{}, "query": goldenQuery}},
		"answer-1-source":      {"answer", map[string]any{"sources": sources[:1], "query": goldenQuery}},
		"answer-3-sources":     {"answer", map[string]any{"sources": sources, "query": goldenQuery}},
		"rewrite-no-summary":   {"rewrite", map[string]any{"summary": "", "history": history, "query": "và năm 2024 thì sao?"}},
		"rewrite-with-summary": {"rewrite", map[string]any{"summary": summary, "history": history, "query": "và năm 2024 thì sao?"}},
		"rewrite-long-answer":  {"rewrite", map[string]any{"summary": "", "history": longHistory, "query": "và năm 2024 thì sao?"}},
		"compact":              {"compact", map[string]any{"history": history}},
		"decompose":            {"decompose", map[string]any{"query": goldenQuery}},
		"hyde":                 {"hyde", map[string]any{"query": goldenQuery}},
		"agent-no-summary":     {"agent", map[string]any{"summary": "", "query": goldenQuery}},
		"agent-with-summary":   {"agent", map[string]any{"summary": summary, "query": goldenQuery}},
		"agent-max-steps":      {"agent_max_steps", nil},
		"chunk-search":         {"chunk_search", nil},
		"document-read":        {"document_read", nil},
	}

	registry, err := Load()
	if err != nil {
		t.Fatalf("load the embedded prompts: %v", err)
	}
	covered := make(map[string]struct{}, len(cases))
	for name, c := range cases {
		covered[c.prompt] = struct{}{}
		t.Run(name, func(t *testing.T) {
			system, user, err := registry.Render(c.prompt, c.vars)
			if err != nil {
				t.Fatalf("render %s: %v", c.prompt, err)
			}
			compareGolden(t, name+".system.golden", system)
			compareGolden(t, name+".user.golden", user)
		})
	}
	for _, name := range registry.Names() {
		if _, ok := covered[name]; !ok {
			t.Errorf("prompt %q has no golden case", name)
		}
	}
}

// compareGolden compares content with testdata/name, or rewrites it when
// TRELIS_PROMPTS_UPDATE_GOLDEN=1 is set.
func compareGolden(t *testing.T, name, content string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if os.Getenv("TRELIS_PROMPTS_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if content != string(want) {
		t.Errorf("%s = %q, want %q", name, content, want)
	}
}
