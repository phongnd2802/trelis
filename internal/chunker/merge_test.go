package chunker

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// chunksAt builds Chunks of text's runes between consecutive cuts.
func chunksAt(text string, cuts ...int) []Chunk {
	out := make([]Chunk, 0, len(cuts)-1)
	for i := 0; i+1 < len(cuts); i++ {
		out = append(out, chunkAt(text, i, cuts[i], cuts[i+1]))
	}
	return out
}

func TestMergePeersFusesSmallAdjacentChunks(t *testing.T) {
	text := strings.Repeat("a", 40) + strings.Repeat("b", 40) + strings.Repeat("c", 40)
	chunks := chunksAt(text, 0, 40, 80, 120)
	cfg := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 100, MinChunkSize: 50, MergePeers: true}

	got := mergePeers(text, chunks, cfg, emptyHeader)
	if len(got) != 2 {
		t.Fatalf("got %d chunks %q, want 2", len(got), contents(got))
	}
	if got[0].Start != 0 || got[0].End != 80 || got[1].Start != 80 || got[1].End != 120 {
		t.Fatalf("chunks = %+v, want [0,80) and [80,120)", got)
	}
	assertPositions(t, text, got)
}

func TestMergePeersRespectsTheBudget(t *testing.T) {
	text := strings.Repeat("a", 70) + strings.Repeat("b", 30) + strings.Repeat("c", 30)
	chunks := chunksAt(text, 0, 70, 100, 130)
	cfg := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 100, MinChunkSize: 80, MergePeers: true}

	// The first two fit in the size, the third would pass it.
	got := mergePeers(text, chunks, cfg, emptyHeader)
	if len(got) != 2 || got[0].End != 100 {
		t.Fatalf("chunks = %+v, want a fused [0,100) then the third", got)
	}
	assertPositions(t, text, got)
}

func TestMergePeersCountsTheContextHeaderInTheBudget(t *testing.T) {
	text := strings.Repeat("a", 70) + strings.Repeat("b", 30)
	chunks := chunksAt(text, 0, 70, 100)
	cfg := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 100, MinChunkSize: 80, MergePeers: true}
	header := func(Chunk) string { return strings.Repeat("H", 24) }

	// A 24-rune header costs 26 runes of the budget, leaving 74 for Content:
	// the 100-rune fused Chunk does not fit.
	if got := mergePeers(text, chunks, cfg, header); len(got) != 2 {
		t.Fatalf("chunks = %+v, want them kept apart by the header cost", got)
	}
	// Without the header the same pair would fit.
	if got := mergePeers(text, chunks, cfg, emptyHeader); len(got) != 1 {
		t.Fatalf("chunks = %+v, want the pair fused without a header", got)
	}
}

func TestMergePeersNeverFusesATableContinuation(t *testing.T) {
	text := strings.Repeat("a", 40) + strings.Repeat("b", 40) + strings.Repeat("c", 40)
	cfg := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 200, MinChunkSize: 50, MergePeers: true}

	continuation := chunksAt(text, 0, 40, 80)
	continuation[1].ContextHeader = "| a | b |\n|---|---|"
	if got := mergePeers(text, continuation, cfg, emptyHeader); len(got) != 2 {
		t.Fatalf("chunks = %+v, want the table continuation kept apart", got)
	}
	carrying := chunksAt(text, 0, 40, 80)
	carrying[0].ContextHeader = "| a | b |\n|---|---|"
	if got := mergePeers(text, carrying, cfg, emptyHeader); len(got) != 2 {
		t.Fatalf("chunks = %+v, want the header-carrying Chunk kept apart", got)
	}
}

func TestMergePeersNeverFusesInsideAProtectedSpan(t *testing.T) {
	cfg := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 100, MinChunkSize: 50, MergePeers: true}

	inside := "aaaa`bbbbbbbb`cccc"
	chunks := chunksAt(inside, 0, 9, 18) // the cut at 9 falls inside the inline code
	if got := mergePeers(inside, chunks, cfg, emptyHeader); len(got) != 2 {
		t.Fatalf("chunks = %+v, want the boundary inside the span kept", got)
	}

	outside := "aaaa`bb`cccc"
	chunks = chunksAt(outside, 0, 8, 12) // the cut at 8 is just past the inline code
	if got := mergePeers(outside, chunks, cfg, emptyHeader); len(got) != 1 {
		t.Fatalf("chunks = %+v, want a cut outside the span fused", got)
	}
}

func TestMergePeersNeverEndsInsideAProtectedSpan(t *testing.T) {
	cfg := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 200, MinChunkSize: 50, MergePeers: true}
	before := strings.Repeat("a", 40)
	fence := "```\n" + strings.Repeat("b", 40) + "\n```"
	after := strings.Repeat("c", 40)

	// The second Chunk starts at the fence (rune 42) and ends inside it.
	inside := before + "\n\n" + fence + "\n" + after
	chunks := chunksAt(inside, 0, 42, 72)
	if got := mergePeers(inside, chunks, cfg, emptyHeader); len(got) != 2 {
		t.Fatalf("chunks = %+v, want the Chunk ending inside the fence kept apart", got)
	}

	// The same Chunk trimmed to the fence's end is fused.
	exact := before + "\n\n```\nb\n```"
	chunks = chunksAt(exact, 0, 42, 51)
	if got := mergePeers(exact, chunks, cfg, emptyHeader); len(got) != 1 {
		t.Fatalf("chunks = %+v, want a Chunk ending at the fence's end fused", got)
	}
}

func TestHeuristicTierMergePeersNeverEndsInsideATableRow(t *testing.T) {
	// A headerless table too large for one Chunk, whose first row is over the
	// section budget but not the ancestors budget. Fusing the heading Chunk
	// with the table's first piece would end at a forced cut inside the row;
	// the fused Chunk's larger Content budget would then make the validator
	// call that cut a protected-span break.
	row := "|" + strings.Repeat("x", 168) + "|"
	text := "Chương I\nQUY ĐỊNH CHUNG\n\nĐiều 1. Phạm vi\nNội dung điều một nói về phạm vi điều chỉnh và đối tượng nộp thuế.\n\n" +
		"Điều 2. Đối tượng\nNội dung điều hai nói về cá nhân cư trú và cá nhân không cư trú.\n\n" +
		"Điều 3. Thu nhập\n" + row + "\n" + row

	off := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 200, ChunkOverlap: 0, Strategy: StrategyAuto}
	offChunks, offDiag := SplitWithDiagnostics(text, off)
	if len(offDiag.Rejected) != 0 {
		t.Fatalf("merge off rejected %v, want the test setup accepted", offDiag.Rejected)
	}

	on := off
	on.MergePeers = true
	on.MinChunkSize = 128
	onChunks, onDiag := SplitWithDiagnostics(text, on)
	if len(onDiag.Rejected) != 0 {
		t.Fatalf("merge on rejected %v, want the same output accepted", onDiag.Rejected)
	}
	assertPositions(t, text, onChunks)

	tableStart := utf8.RuneCountInString(text[:strings.Index(text, row)])
	for _, c := range onChunks {
		if c.Start < tableStart && tableStart < c.End {
			t.Fatalf("chunk [%d,%d) fused the heading with the table's first piece", c.Start, c.End)
		}
	}
	if len(onChunks) != len(offChunks) {
		t.Errorf("merge on has %d chunks, merge off %d: the table piece must stay unfused",
			len(onChunks), len(offChunks))
	}
}

func TestHeuristicTierMergePeersNeverEndsInsideACutCodeBlock(t *testing.T) {
	// The fence is over maxProtectedSize, so the splitter force-cuts it. The
	// title before it is small enough that the fused Chunk would fit the
	// Document size, but it would end at the forced cut inside the fence.
	fence := "```\n" + strings.Repeat("d", 7500) + "\n```"
	text := "QUY ĐỊNH CHUNG\n" + strings.Repeat("a", 80) + "\n\n" +
		"THỦ TỤC\n" + fence + "\n\n" +
		"ĐIỀU KHOẢN THI HÀNH\n" + strings.Repeat("c", 80)

	off := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 2000, ChunkOverlap: 0, Strategy: StrategyAuto}
	offChunks, offDiag := SplitWithDiagnostics(text, off)
	if len(offDiag.Rejected) != 0 {
		t.Fatalf("merge off rejected %v, want the test setup accepted", offDiag.Rejected)
	}
	if offDiag.SelectedTier != TierHeuristic {
		t.Fatalf("selected %q, want the heuristic tier", offDiag.SelectedTier)
	}

	on := off
	on.MergePeers = true
	on.MinChunkSize = 128
	onChunks, onDiag := SplitWithDiagnostics(text, on)
	if len(onDiag.Rejected) != 0 {
		t.Fatalf("merge on rejected %v, want the same output accepted", onDiag.Rejected)
	}
	assertPositions(t, text, onChunks)

	fenceStart := utf8.RuneCountInString(text[:strings.Index(text, "```")])
	for _, c := range onChunks {
		if c.Start < fenceStart && fenceStart < c.End {
			t.Fatalf("chunk [%d,%d) fused the title with the fence's first piece", c.Start, c.End)
		}
	}
	if len(onChunks) != len(offChunks) {
		t.Errorf("merge on has %d chunks, merge off %d: the forced cut must stay unfused",
			len(onChunks), len(offChunks))
	}
}

func TestMergePeersFusesOverlappingChunksOnce(t *testing.T) {
	text := strings.Repeat("a", 60) + strings.Repeat("b", 60) + strings.Repeat("c", 60)
	chunks := []Chunk{chunkAt(text, 0, 0, 80), chunkAt(text, 1, 50, 140)}
	cfg := NormalizeSplitterConfig(SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 150, MinChunkSize: 90, MergePeers: true})

	got := mergePeers(text, chunks, cfg, emptyHeader)
	if len(got) != 1 || got[0].Start != 0 || got[0].End != 140 {
		t.Fatalf("chunks = %+v, want the overlapping pair fused into [0,140)", got)
	}
	if want := string([]rune(text)[0:140]); got[0].Content != want {
		t.Fatalf("fused Content = %q, want the rune slice %q", got[0].Content, want)
	}
	if n, sum := len(got[0].Content), len(chunks[0].Content)+len(chunks[1].Content); n >= sum {
		t.Fatalf("fused Content holds %d runes, want the overlap counted once (sum %d)", n, sum)
	}
	if v := ValidateChunks(text, got, cfg); !v.OK {
		t.Fatalf("fused output rejected: %s", v.Reason)
	}
}

func TestRecursiveTierMergePeersKeepsExactSlicesWithOverlap(t *testing.T) {
	// The recursive packer flushes a Chunk only when adding the next unit
	// would pass ChunkSize, and the next Chunk always holds that unit, so no
	// adjacent pair can fit the fusion budget. The fusing rule itself is
	// covered by TestMergePeersFusesOverlappingChunksOnce; this test holds
	// the tier's wiring, overlap and validator acceptance.
	text := prose(6, 4)
	cfg := SplitterConfig{Tokenizer: runeTokenizer{},
		ChunkSize: 200, ChunkOverlap: 80, Strategy: StrategyRecursive,
		MergePeers: true, MinChunkSize: 128,
	}
	chunks, diag := SplitWithDiagnostics(text, cfg)
	if len(diag.Rejected) != 0 {
		t.Fatalf("recursive output rejected: %v", diag.Rejected)
	}
	assertPositions(t, text, chunks)

	off := cfg
	off.MergePeers = false
	if got := Split(text, off); !slices.Equal(got, chunks) {
		t.Fatal("merge_peers changed the recursive output, where no adjacent pair fits the budget")
	}
}

func TestMergePeersOffLeavesTheChunksAlone(t *testing.T) {
	text := strings.Repeat("a", 40) + strings.Repeat("b", 40)
	chunks := chunksAt(text, 0, 40, 80)
	cfg := SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 200, MinChunkSize: 50, MergePeers: false}
	if got := mergePeers(text, chunks, cfg, emptyHeader); len(got) != 2 {
		t.Fatalf("chunks = %+v, want merge_peers off to change nothing", got)
	}
}

// chunkDigest hashes the fields that decide a Chunk's content and position.
func chunkDigest(chunks []Chunk) string {
	h := sha256.New()
	for _, c := range chunks {
		_, _ = fmt.Fprintf(h, "%d|%d|%d|%q|%q\n", c.Seq, c.Start, c.End, c.ContextHeader, c.Content)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// TestMergePeersOffMatchesTheOutputBeforeThePostPass compares Split with
// merge_peers off with the digests captured from the code before the pass
// existed: off must change nothing.
func TestMergePeersOffMatchesTheOutputBeforeThePostPass(t *testing.T) {
	sample := loadLegalSample(t)
	body := strings.Repeat("Câu số một nói về thuế thu nhập cá nhân và các khoản giảm trừ. ", 20)
	var headings strings.Builder
	for i := range 6 {
		fmt.Fprintf(&headings, "# Phần %d\n\nNgười nộp thuế phải kê khai đầy đủ thu nhập của mình.\n\n## Điều %d\n\n", i, i+1)
		headings.WriteString(body)
		headings.WriteString("\n\n")
	}
	table := "| Bậc | Thuế suất |\n|---|---|\n| 1 | 5% |\n| 2 | 10% |"
	crafted := body + "\n\n" + table + "\n\n```\nfunc main() {}\n```\n\n" + body

	cases := []struct {
		name string
		text string
		cfg  SplitterConfig
		want string
	}{
		{
			name: "sample with auto",
			text: sample,
			cfg:  SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 512, ChunkOverlap: 80, Strategy: StrategyAuto, MergePeers: false},
			want: "064d8ffb63754d112ff1dd40fe5d1bc671e3c6fe898812b6b8c2313e1b832dcf",
		},
		{
			name: "sample recursive",
			text: sample,
			cfg:  SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 200, ChunkOverlap: 40, Strategy: StrategyRecursive, MergePeers: false},
			want: "f6bc8b52b294ce3fd35a38e5dc7ab915d15f0b3ac73f96638bbfc73c6521b8dd",
		},
		{
			name: "crafted with auto",
			text: crafted,
			cfg:  SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 300, ChunkOverlap: 60, Strategy: StrategyAuto, MergePeers: false},
			want: "53f1815e723d62a50086616f3d803a5bc5a115750da96128505fea2e7bb97987",
		},
		{
			name: "crafted recursive",
			text: crafted,
			cfg:  SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 300, ChunkOverlap: 0, Strategy: StrategyRecursive, MergePeers: false},
			want: "53f1815e723d62a50086616f3d803a5bc5a115750da96128505fea2e7bb97987",
		},
		{
			name: "headings with auto",
			text: headings.String(),
			cfg:  SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 256, ChunkOverlap: 40, Strategy: StrategyAuto, MergePeers: false},
			want: "ee6112d10cfaa34a8ef80b3115ed634ce357911a9e364406e5634a97e6b58d80",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := chunkDigest(Split(tc.text, tc.cfg)); got != tc.want {
				t.Fatalf("digest = %s, want %s: merge_peers off changed the output", got, tc.want)
			}
		})
	}
}

func TestHeadingTierMergePeersKeepsTheHeaderBudget(t *testing.T) {
	text := "# Chương I. Thuế thu nhập\n\n## Điều 1. Phạm vi\n\n" +
		strings.Repeat("a", 140) + "\n\n" + strings.Repeat("b", 40) + "\n\n" + strings.Repeat("c", 130)
	cfg := NormalizeSplitterConfig(SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 200, ChunkOverlap: 0, MergePeers: true})
	chunks := splitHeading(text, cfg)
	assertPositions(t, text, chunks)

	sectionStart := utf8.RuneCountInString(text[:strings.Index(text, "## Điều 1")])
	for i, c := range chunks {
		if got := utf8.RuneCountInString(c.EmbeddingContent()); got > cfg.ChunkSize {
			t.Errorf("chunk %d embeds %d runes, size is %d", i, got, cfg.ChunkSize)
		}
		wantHeader := "Chương I. Thuế thu nhập > Điều 1. Phạm vi"
		if c.Start == sectionStart {
			wantHeader = "Chương I. Thuế thu nhập"
		}
		if c.ContextHeader != wantHeader {
			t.Errorf("chunk %d ContextHeader = %q, want %q", i, c.ContextHeader, wantHeader)
		}
	}
}

func TestHeadingTierMergePeersCountsTheHeaderBudget(t *testing.T) {
	// The heading line becomes a small Chunk of its own; the paragraph after
	// it fits the Document size when fused but not the section budget left
	// by the breadcrumb the first Chunk would carry.
	text := "# Chương I. Thuế thu nhập\n\n## Điều 1. Phạm vi\n\n" +
		strings.Repeat("a", 160) + "\n\n" + strings.Repeat("b", 100) + "\n\n" + strings.Repeat("c", 100)
	cfg := NormalizeSplitterConfig(SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 200, ChunkOverlap: 0, MergePeers: true})
	chunks := splitHeading(text, cfg)
	assertPositions(t, text, chunks)

	if !strings.HasPrefix(chunks[0].Content, "## Điều 1. Phạm vi") || len(chunks) < 2 {
		t.Fatalf("chunks = %q, want the heading line kept apart", contents(chunks))
	}
	fused := chunks[1].End - chunks[0].Start
	if fused > cfg.ChunkSize {
		t.Fatalf("test setup: the first two Chunks total %d runes, over the size", fused)
	}
	if fused <= sectionBudget(cfg, chunks[0].ContextHeader) {
		t.Fatalf("test setup: the first two Chunks total %d runes and fit their budget", fused)
	}
	if chunks[1].ContextHeader != "Chương I. Thuế thu nhập > Điều 1. Phạm vi" {
		t.Errorf("second chunk ContextHeader = %q, want the breadcrumb", chunks[1].ContextHeader)
	}
}

func TestHeadingTierMergePeersNeverCrossesASection(t *testing.T) {
	text := "# A\n\n" + strings.Repeat("a", 60) + "\n\n# B\n\n" + strings.Repeat("b", 60)
	cfg := NormalizeSplitterConfig(SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 100, MergePeers: true})
	chunks := splitHeading(text, cfg)
	if len(chunks) != 2 {
		t.Fatalf("got %d chunks %q, want one per section", len(chunks), contents(chunks))
	}
	for _, c := range chunks {
		if strings.Contains(c.Content, "# A") && strings.Contains(c.Content, "# B") {
			t.Fatalf("a Chunk fused two sections: %q", c.Content)
		}
	}
}

func TestHeuristicTierMergePeersKeepsTheHeaderBudget(t *testing.T) {
	text := "QUY ĐỊNH CHUNG\n\n" + strings.Repeat("a", 180) + "\n\n" +
		strings.Repeat("b", 100) + "\n\n" + strings.Repeat("c", 100)
	cfg := NormalizeSplitterConfig(SplitterConfig{Tokenizer: runeTokenizer{}, ChunkSize: 200, ChunkOverlap: 0, MergePeers: true})
	chunks := splitHeuristic(text, cfg)
	assertPositions(t, text, chunks)

	for i, c := range chunks {
		if got := (runeTokenizer{}).Count(c.EmbeddingContent()); got > cfg.ChunkSize {
			t.Errorf("chunk %d embeds %d runes, size is %d", i, got, cfg.ChunkSize)
		}
	}
	if !strings.HasPrefix(chunks[0].Content, "QUY ĐỊNH CHUNG") {
		t.Errorf("first chunk does not start with the title: %q", chunks[0].Content)
	}
	if c := chunks[0]; c.ContextHeader != "" {
		t.Errorf("first chunk ContextHeader = %q, want the ancestors alone", c.ContextHeader)
	}
	if c := chunks[1]; c.ContextHeader != "QUY ĐỊNH CHUNG" {
		t.Errorf("second chunk ContextHeader = %q, want the breadcrumb", c.ContextHeader)
	}
}

func TestValidatorPassesTheSampleLawWithMergePeers(t *testing.T) {
	text := loadLegalSample(t)
	cfg := DefaultConfig()
	cfg.Strategy = StrategyAuto
	chunks, diag := SplitWithDiagnostics(text, cfg)
	if len(diag.Rejected) != 0 {
		t.Fatalf("rejected tiers = %v, want the %q output accepted", diag.Rejected, diag.SelectedTier)
	}
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	assertPositions(t, text, chunks)
}
