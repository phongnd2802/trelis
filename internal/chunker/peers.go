package chunker

// mergePeers fuses adjacent undersized Chunks of one section, the
// merge_peers post-pass every tier runs after splitting it.
//
// chunks are the section's Chunks in order and text is the section's text,
// which their offsets refer to. header returns the ContextHeader a Chunk
// carries once the tier's breadcrumb is joined; the fused Chunk keeps the
// first Chunk's header, so that is what its budget counts. The recursive
// tier passes emptyHeader: a Chunk carrying a table header is never fused,
// and the whole Document has no breadcrumb, so no header cost is counted.
//
// A pair is fused when either Chunk has fewer than MinChunkSize tokens
// embedded, neither carries a table header (so neither continues a table
// split at rows), the boundary between them and the fused end are outside
// protected spans, and the exact slice [first.Start, second.End), with the
// header it will carry, embeds within ChunkSize. The fused Chunk keeps the
// first Chunk's Start and ContextHeader and takes the second's End, so
// Content stays the source text at its offsets; an overlap the splitter
// repeated appears once. Seq is renumbered.
func mergePeers(text string, chunks []Chunk, cfg SplitterConfig, header func(Chunk) string) []Chunk {
	if !cfg.MergePeers || len(chunks) < 2 {
		return chunks
	}
	m := peerMerge{
		runes:     []rune(text),
		protected: toRuneSpans(text, protectedSpans(text)),
		cfg:       cfg,
		tok:       cfg.tokenizer(),
		header:    header,
	}
	out := make([]Chunk, 0, len(chunks))
	cur := chunks[0]
	for _, next := range chunks[1:] {
		if m.canFuse(cur, next) {
			cur.End = next.End
			cur.Content = string(m.runes[cur.Start:cur.End])
			continue
		}
		out = append(out, cur)
		cur = next
	}
	out = append(out, cur)
	for i := range out {
		out[i].Seq = i
	}
	return out
}

// peerMerge is the state a mergePeers pass shares across its Chunks.
type peerMerge struct {
	// runes is the section's text, so a fused Chunk is an exact slice.
	runes []rune
	// protected is protected's rune form: a fused Chunk may not start or end
	// inside one.
	protected []span
	cfg       SplitterConfig
	tok       Tokenizer
	header    func(Chunk) string
}

// tokens returns the tokens c embeds with its base header and table header.
func (m peerMerge) tokens(c Chunk) int {
	return chunkTokens(m.tok, joinContext(m.header(c), c.ContextHeader), c.Content)
}

// canFuse reports whether next may join cur under the pass's rule.
func (m peerMerge) canFuse(cur, next Chunk) bool {
	small := m.tokens(cur) < m.cfg.MinChunkSize || m.tokens(next) < m.cfg.MinChunkSize
	if !small || cur.ContextHeader != "" || next.ContextHeader != "" {
		return false
	}
	// The end guard matters when next starts at a protected span, such as a
	// table's first piece: fusing a Chunk ending at a forced cut inside an
	// oversized row can make the cut look invalid under the fused Chunk's
	// larger Content budget.
	if insideSpan(m.protected, next.Start) || insideSpan(m.protected, next.End) {
		return false
	}
	fused := string(m.runes[cur.Start:next.End])
	return chunkTokens(m.tok, joinContext(m.header(cur), cur.ContextHeader), fused) <= m.cfg.ChunkSize
}

// emptyHeader is the ContextHeader a recursive-tier Chunk carries beyond a
// table header: none.
func emptyHeader(Chunk) string { return "" }
