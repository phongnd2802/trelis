package chunker

import "strings"

// Strategy values for SplitterConfig.Strategy.
const (
	// StrategyAuto profiles the Document and lets it decide which tiers to
	// try: dense Markdown headings get the heading tier then recursive,
	// otherwise enough heuristic sections get the heuristic tier then
	// recursive, and anything else the recursive tier alone.
	StrategyAuto = "auto"
	// StrategyRecursive runs the recursive tier alone.
	StrategyRecursive = "recursive"
)

// Default sizes, in tokens of the configured Tokenizer (the embedding
// model's own tokenizer in a linked build). 512 tokens is a good
// general-purpose baseline; 80 tokens of overlap (about 15%) lets an answer
// that straddles a boundary still be found, at little storage cost. Use 0
// overlap for atomic content such as FAQ entries.
const (
	DefaultChunkSize    = 512
	DefaultChunkOverlap = 80
	// DefaultMinChunkSize is the default size below which merge_peers fuses
	// a Chunk with an adjacent one, in the same unit as ChunkSize.
	DefaultMinChunkSize = 128
	// DefaultParentChunkSize is the default size of a Parent Chunk in
	// parent-child mode.
	DefaultParentChunkSize = 2048
)

// SplitterConfig configures how text is split into Chunks.
type SplitterConfig struct {
	// ChunkSize is the target Chunk size in tokens, ContextHeader included.
	// A Chunk may exceed it only for a whole protected span, a header over
	// half the size (sectionBudget's floor), or a table up to the Document's
	// ChunkSize kept whole in a tighter section (see Chunk.EmbeddingContent).
	ChunkSize int
	// ChunkOverlap is the most tokens a Chunk repeats from the end of the
	// one before it. Overlap always starts at a paragraph, line or sentence
	// boundary; with no such boundary in range there is none. 0 with
	// ChunkSize set means no overlap; with both unset the default applies.
	ChunkOverlap int
	// Separators are tried in order: a piece still over ChunkSize after
	// splitting at one is split at the next.
	Separators []string
	// Strategy picks the tier chain: StrategyRecursive (also the empty
	// value) or StrategyAuto.
	Strategy string
	// Tokenizer counts the tokens every size is measured in. Nil means the
	// estimate tokenizer, so a literal config and an old library caller keep
	// working; cmd/server sets the embedding model's own tokenizer.
	Tokenizer Tokenizer
	// MergePeers fuses adjacent undersized Chunks of the same section after
	// the tier splits it, so short paragraphs under one heading do not
	// become fragment Chunks. The fused Chunk is the exact rune slice from
	// the first Chunk's Start to the second's End. A literal config leaves
	// it off; DefaultConfig turns it on.
	MergePeers bool
	// MinChunkSize is the size in tokens below which a Chunk is undersized
	// for MergePeers. It applies only while MergePeers is on and is kept
	// below ChunkSize.
	MinChunkSize int
	// ParentChunkSize turns on parent-child splitting when over 0: Parent
	// Chunks pack consecutive Chunks into groups of at most this many
	// tokens. NormalizeSplitterConfig raises a set value below twice
	// ChunkSize, because a Parent Chunk barely larger than a Chunk makes the
	// mode pointless. A negative value means off, like 0.
	ParentChunkSize int
}

// DefaultConfig returns the default SplitterConfig.
func DefaultConfig() SplitterConfig {
	return SplitterConfig{
		ChunkSize:    DefaultChunkSize,
		ChunkOverlap: DefaultChunkOverlap,
		Separators:   defaultSeparators(),
		MergePeers:   true,
		MinChunkSize: DefaultMinChunkSize,
	}
}

// defaultSeparators go from paragraphs down to sentence ends, in the
// scripts of both Corpora (Latin and CJK punctuation).
func defaultSeparators() []string {
	return []string{"\n\n", "\n", "。", ". ", "? ", "! ", "; "}
}

// NormalizeSplitterConfig fills unset size, overlap, separator and merge
// fields with the defaults, caps the overlap, keeps MinChunkSize below
// ChunkSize, and raises a set ParentChunkSize to at least twice ChunkSize,
// the same way Split does, so callers that store or show a config see what
// will run.
func NormalizeSplitterConfig(cfg SplitterConfig) SplitterConfig {
	if cfg.ChunkSize <= 0 {
		// A config that sets neither size nor overlap wants both defaults;
		// zero overlap next to an explicit size means no overlap.
		cfg.ChunkSize = DefaultChunkSize
		if cfg.ChunkOverlap == 0 {
			cfg.ChunkOverlap = DefaultChunkOverlap
		}
	}
	if cfg.ChunkOverlap < 0 {
		cfg.ChunkOverlap = DefaultChunkOverlap
	}
	if len(cfg.Separators) == 0 {
		cfg.Separators = defaultSeparators()
	}
	if cfg.MergePeers && cfg.MinChunkSize <= 0 {
		cfg.MinChunkSize = DefaultMinChunkSize
	}
	cfg.ParentChunkSize = max(cfg.ParentChunkSize, 0)
	if cfg.ParentChunkSize > 0 {
		cfg.ParentChunkSize = max(cfg.ParentChunkSize, 2*cfg.ChunkSize)
	}
	return capMergePeers(capOverlap(cfg))
}

// capMergePeers keeps MinChunkSize below ChunkSize, so an undersized Chunk
// always has room to grow.
func capMergePeers(cfg SplitterConfig) SplitterConfig {
	if cfg.MergePeers {
		cfg.MinChunkSize = min(cfg.MinChunkSize, cfg.ChunkSize-1)
	}
	return cfg
}

// capOverlap keeps overlap at most half a Chunk: more makes most Chunks
// near-copies of the previous one.
func capOverlap(cfg SplitterConfig) SplitterConfig {
	cfg.ChunkOverlap = min(cfg.ChunkOverlap, cfg.ChunkSize/2)
	return cfg
}

// NormalizeLineEndings turns CRLF and CR into LF, so the same Document
// uploaded from different systems splits the same way.
func NormalizeLineEndings(text string) string {
	if !strings.Contains(text, "\r") {
		return text
	}
	return strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text)
}
