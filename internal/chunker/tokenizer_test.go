package chunker

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// runeTokenizer counts one token per rune, so a test written against the old
// rune budgets keeps its numbers now that sizes are tokens.
type runeTokenizer struct{}

// Count returns text's rune count.
func (runeTokenizer) Count(text string) int {
	return utf8.RuneCountInString(text)
}

// wordTokenizer counts one token per word plus one per punctuation rune. It
// is deliberately far from a rune count, so a test using it proves a budget
// is read through the Tokenizer rather than as a rune length.
type wordTokenizer struct{}

// Count returns text's words plus its punctuation marks.
func (wordTokenizer) Count(text string) int {
	n := 0
	inWord := false
	for _, r := range text {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			if !inWord {
				n++
				inWord = true
			}
		default:
			inWord = false
			if unicode.IsPunct(r) {
				n++
			}
		}
	}
	return n
}

// wordCfg is a recursive config measured in word-tokenizer tokens.
func wordCfg(size, overlap int) SplitterConfig {
	return SplitterConfig{
		ChunkSize:    size,
		ChunkOverlap: overlap,
		Strategy:     StrategyRecursive,
		Tokenizer:    wordTokenizer{},
	}
}

// assertTokenBudget checks every Chunk fits cfg's size once embedded, except
// the chunks a protected span forces over it.
func assertTokenBudget(t *testing.T, text string, chunks []Chunk, cfg SplitterConfig) {
	t.Helper()
	tok := cfg.tokenizer()
	protected := toRuneSpans(text, protectedSpans(text))
	runes := []rune(text)
	for i, c := range chunks {
		if withinSpan(protected, runes, c) {
			continue
		}
		if n := tok.Count(c.EmbeddingContent()); n > cfg.ChunkSize {
			t.Errorf("chunk %d has %d tokens, over the %d budget: %q", i, n, cfg.ChunkSize, c.EmbeddingContent())
		}
	}
}

func TestRecursiveSplitReadsChunkSizeThroughTheTokenizer(t *testing.T) {
	// Nine paragraphs of five words each: 45 word-tokens, far fewer than the
	// rune count, so a rune budget of 15 would leave one Chunk.
	text := strings.Repeat("alpha beta gamma delta epsilon.\n\n", 9)
	cfg := wordCfg(15, 0)
	chunks := Split(text, cfg)
	if len(chunks) < 3 {
		t.Fatalf("got %d chunks for a 45-token text at a 15-token budget: %q", len(chunks), contents(chunks))
	}
	assertTokenBudget(t, text, chunks, cfg)
}

func TestHeadingHeaderIsCountedInTokens(t *testing.T) {
	var b strings.Builder
	for _, heading := range []string{"A", "B", "C"} {
		b.WriteString("# " + heading + "\n\n")
		b.WriteString(strings.Repeat("word ", 20))
		b.WriteString(".\n\n")
	}
	text := b.String()
	cfg := SplitterConfig{ChunkSize: 24, Strategy: StrategyAuto, Tokenizer: wordTokenizer{}}
	if got := len(Split(text, cfg)); got != 3 {
		t.Fatalf("got %d chunks, want one per section: %q", got, contents(Split(text, cfg)))
	}
	// The same sections are over 24 runes each, so a rune counter splits
	// them and the token assertion above is what distinguishes the units.
	runeCfg := cfg
	runeCfg.Tokenizer = runeTokenizer{}
	if got := len(Split(text, runeCfg)); got <= 3 {
		t.Fatalf("rune-counter control got %d chunks, want the sections split", got)
	}
}

func TestOverlapIsBoundedInTokens(t *testing.T) {
	text := strings.Repeat("one two three four five six seven eight nine ten.\n\n", 12)
	cfg := wordCfg(30, 12)
	chunks := Split(text, cfg)
	if len(chunks) < 2 {
		t.Fatalf("got %d chunks, want at least 2", len(chunks))
	}
	tok := wordTokenizer{}
	overlapped := false
	for i := 1; i < len(chunks); i++ {
		prev, cur := chunks[i-1], chunks[i]
		if cur.Start >= prev.End {
			continue
		}
		overlapped = true
		overlap := string([]rune(text)[cur.Start:prev.End])
		if n := tok.Count(overlap); n > cfg.ChunkOverlap {
			t.Errorf("chunk %d repeats %d tokens, over the %d overlap: %q", i, n, cfg.ChunkOverlap, overlap)
		}
	}
	if !overlapped {
		t.Error("no adjacent Chunks overlap, want the overlap budget exercised")
	}
}

func TestMinChunkSizeIsCountedInTokens(t *testing.T) {
	first := "alpha beta gamma delta.\n\n"
	text := first + "epsilon zeta eta theta."
	cut := utf8.RuneCountInString(first)
	chunks := chunksAt(text, 0, cut, utf8.RuneCountInString(text))
	cfg := SplitterConfig{ChunkSize: 20, MinChunkSize: 6, MergePeers: true, Tokenizer: wordTokenizer{}}

	if got := mergePeers(text, chunks, cfg, emptyHeader); len(got) != 1 {
		t.Fatalf("token minimum: got %d chunks, want the two 5-token pieces fused", len(got))
	}
	cfg.Tokenizer = runeTokenizer{}
	if got := mergePeers(text, chunks, cfg, emptyHeader); len(got) != 2 {
		t.Fatalf("rune-counter control: got %d chunks, want the pieces left alone", len(got))
	}
}

func TestParentChunkSizeIsCountedInTokens(t *testing.T) {
	part := "alpha beta gamma delta.\n\n"
	text := strings.Repeat(part, 6)
	runes := utf8.RuneCountInString(part)
	children := chunksAt(text, 0, runes, 2*runes, 3*runes, 4*runes, 5*runes, utf8.RuneCountInString(text))
	cfg := SplitterConfig{ChunkSize: 10, ParentChunkSize: 20, Tokenizer: wordTokenizer{}}

	parents, _ := packParents(text, children, cfg)
	if len(parents) != 2 {
		t.Fatalf("token parent size: got %d parents for six 5-token children, want 2", len(parents))
	}
	cfg.Tokenizer = runeTokenizer{}
	parents, _ = packParents(text, children, cfg)
	if len(parents) != len(children) {
		t.Fatalf("rune-counter control: got %d parents, want one per %d-rune child", len(parents), len(children))
	}
}

func TestForcedCutStaysInsideATokenBudget(t *testing.T) {
	text := strings.Repeat("alpha beta gamma delta epsilon ", 40)
	cfg := wordCfg(7, 0)
	chunks := Split(text, cfg)
	if len(chunks) < 5 {
		t.Fatalf("got %d chunks for a forced cut, want at least 5", len(chunks))
	}
	assertTokenBudget(t, text, chunks, cfg)
}

func TestForcedCutScalesToAHugeUnseparatedText(t *testing.T) {
	text := strings.Repeat("a", 100_000)
	cfg := SplitterConfig{ChunkSize: 100, Strategy: StrategyRecursive, Tokenizer: runeTokenizer{}}
	chunks := Split(text, cfg)
	if len(chunks) < 900 {
		t.Fatalf("got %d chunks for a 100000-rune text at 100 tokens, want about 1000", len(chunks))
	}
	assertTokenBudget(t, text, chunks, cfg)
}

func TestTableRowsAreBudgetedInTokens(t *testing.T) {
	text := "| Name | Description |\n|------|-------------|\n" +
		strings.Repeat("| row | alpha beta gamma delta epsilon zeta eta theta |\n", 8)
	cfg := wordCfg(16, 0)
	chunks := Split(text, cfg)
	if len(chunks) < 2 {
		t.Fatalf("got %d chunks for a table over budget, want it split at rows", len(chunks))
	}
	assertTokenBudget(t, text, chunks, cfg)
}

func TestValidatorUsesTokenThresholds(t *testing.T) {
	// One chunk for a text over twice the target is the "did not split"
	// failure, measured in tokens now.
	text := strings.Repeat("alpha beta gamma delta epsilon. ", 12) // 72 tokens
	cfg := wordCfg(20, 0)
	one := Chunk{Content: text, End: utf8.RuneCountInString(text)}
	if got := ValidateChunks(text, []Chunk{one}, cfg); got.OK || !strings.Contains(got.Reason, "one chunk") {
		t.Fatalf("one chunk over 2×target: got %+v, want a one-chunk rejection", got)
	}
}

func TestValidatorTinyThresholdIsTwelveTokens(t *testing.T) {
	// Three chunks of ten word-tokens each: more than a quarter of them are
	// under the 12-token tiny threshold.
	var chunks []Chunk
	var b strings.Builder
	start := 0
	for range 4 {
		part := "alpha beta gamma delta epsilon.\n\n"
		b.WriteString(part)
		end := start + utf8.RuneCountInString(part)
		chunks = append(chunks, Chunk{Content: part, Start: start, End: end, Seq: len(chunks)})
		start = end
	}
	text := b.String()
	cfg := wordCfg(100, 0)
	// The last chunk is not counted; the other three are tiny.
	got := ValidateChunks(text, chunks, cfg)
	if got.OK || !strings.Contains(got.Reason, "under 12 tokens") {
		t.Fatalf("got %+v, want the tiny-token rejection", got)
	}
}

func TestRealTokenizerInvariantHoldsOnAWordCountedDocument(t *testing.T) {
	text := "# Title\n\n" + strings.Repeat("Alpha beta gamma delta epsilon. ", 30) +
		"\n\n## Section\n\n" + strings.Repeat("One two three four five six. ", 20)
	cfg := SplitterConfig{ChunkSize: 24, ChunkOverlap: 8, Strategy: StrategyAuto, Tokenizer: wordTokenizer{}}
	chunks := Split(text, cfg)
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	assertTokenBudget(t, text, chunks, cfg)
}
