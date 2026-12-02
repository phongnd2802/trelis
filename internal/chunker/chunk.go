// Package chunker splits a Document's text into Chunks.
//
// Every size in SplitterConfig is in tokens of its Tokenizer (the embedding
// model's own tokenizer in the server), with the ContextHeader included;
// Chunk.Start and Chunk.End are rune offsets into the parsed text.
//
// Split resolves a chain of tiers from SplitterConfig.Strategy, runs each
// tier in turn, and returns the first output that ValidateChunks accepts.
// StrategyAuto picks the heading tier when a Document's Markdown headings are
// dense enough and otherwise the heuristic tier when its plain-line sections
// are; both put the section breadcrumb their Content does not already hold in
// ContextHeader. The recursive tier always ends the chain and its output is
// returned even when rejected, so non-blank text always yields Chunks.
// Protected spans (fenced code, math, inline code, links and images) are kept
// whole within a Chunk. A table too large for one Chunk is split at row
// boundaries, and the Chunks after the first carry its header in
// ContextHeader. Overlap between Chunks starts at a semantic boundary.
// Adjacent Chunks of one section that are under MinChunkSize are fused when
// merge_peers is on (the default), never across a section boundary, a
// protected span or a table split at rows.
//
// SplitParentChild packs the child Chunks Split returns into wider parent
// Chunks, never embedded.
package chunker

import (
	"strings"
	"unicode/utf8"
)

// contextSeparator joins a Chunk's ContextHeader to its Content when it is
// embedded.
const contextSeparator = "\n\n"

// Chunk is a contiguous piece of a Document's text.
//
// Content is exactly the source text between Start and End, which are rune
// offsets (so End-Start == utf8.RuneCountInString(Content)), the way
// Postgres counts characters. Context that is not in the source at those
// offsets, such as a heading breadcrumb or the header row of a table that
// continues from the previous Chunk, goes in ContextHeader so the offsets
// stay exact.
type Chunk struct {
	Content       string
	ContextHeader string
	Seq           int
	Start         int
	End           int
}

// EmbeddingContent is the text to embed: ContextHeader (when set), a blank
// line, then Content without its surrounding whitespace.
//
// A Chunk's EmbeddingContent is at most the configured ChunkSize tokens,
// except for three documented cases: a whole protected span (or a forced-cut
// piece of one), a Chunk whose ContextHeader alone costs over half the size
// where sectionBudget's floor lets it reach ChunkSize/2 plus the header cost,
// and a table up to the Document's ChunkSize kept whole inside a section
// whose breadcrumb leaves it less room.
func (c Chunk) EmbeddingContent() string {
	body := strings.TrimSpace(c.Content)
	if c.ContextHeader == "" {
		return body
	}
	return c.ContextHeader + contextSeparator + body
}

// runeIndex converts byte offsets of one text into rune offsets. It is
// fastest when offsets are asked for in increasing order.
type runeIndex struct {
	text       string
	byteAt, at int
}

func (x *runeIndex) runeOffset(b int) int {
	if b < x.byteAt {
		x.byteAt, x.at = 0, 0
	}
	x.at += utf8.RuneCountInString(x.text[x.byteAt:b])
	x.byteAt = b
	return x.at
}
