package chunker

import (
	"sort"
	"strings"
	"unicode/utf8"
)

// maxProtectedSize is the most tokens a protected span other than a table
// may hold before it is cut anyway: one Chunk of a giant code block or math
// block would be truncated by any embedding model. Tables are split at row
// boundaries when they pass the Chunk size, so they are never cut inside a
// row unless that row is itself over budget.
const maxProtectedSize = 2048

// forceSplitLookback is how far back from a forced cut the splitter looks
// for a line break or space to cut after instead. It is a rune distance, not
// a size.
const forceSplitLookback = 200

// unit is a piece of the text the merge step never cuts: a protected span,
// a table piece, or a separator-split piece of the text between them.
// Offsets are bytes.
type unit struct {
	start, end int
	// header is the ContextHeader a Chunk starting at this unit carries:
	// the header row of a table whose body the unit starts in. It is empty
	// for a unit at the table's first row, which holds the header in its
	// Content, and outside tables.
	header string
}

// splitCaps are the Document-level limits a split inherits. The heading tier
// splits one section at a time, so it passes the caps computed from the
// whole text; a table may stay whole for the Document's Chunk size even when
// a section's own budget is lower.
type splitCaps struct {
	// protected is the most tokens a non-table protected span may hold and
	// still be kept whole.
	protected int
	// table is the token size above which a table is split at its rows.
	table int
}

// splitRecursive is the recursive tier. It splits the text between
// protected spans at cfg.Separators, highest priority first, going down a
// level only for pieces still over ChunkSize; cuts what is left over by
// force; splits a table over ChunkSize at its rows; keeps other protected
// spans as whole units; packs consecutive units into Chunks of at most
// ChunkSize tokens, each starting with the overlap from the one before; and
// finally fuses undersized adjacent Chunks (see mergePeers), the whole text
// counting as one section. cfg must have its defaults applied.
func splitRecursive(text string, cfg SplitterConfig) []Chunk {
	chunks := splitRecursiveLimited(text, cfg, splitCaps{
		protected: maxProtectedSize,
		table:     cfg.ChunkSize,
	}, nil)
	return mergePeers(text, chunks, cfg, emptyHeader)
}

// splitRecursiveLimited is splitRecursive with the Document-level caps
// decided by the caller and the base ContextHeader a Chunk at a given
// relative byte offset will carry. The heading tier splits one section at a
// time but must keep the whole Document's protected and table budgets, so it
// passes the caps computed from the full text; its base header is the
// section's breadcrumb, so merge counts the header the joined Chunk will
// actually embed.
func splitRecursiveLimited(text string, cfg SplitterConfig, caps splitCaps, headerFor func(int) string) []Chunk {
	s := splitter{
		text:      text,
		cfg:       cfg,
		protected: protectedSpans(text),
		caps:      caps,
		headerFor: headerFor,
	}
	return s.merge(s.units())
}

type splitter struct {
	text      string
	cfg       SplitterConfig
	protected []span
	caps      splitCaps
	// headerFor is the base ContextHeader a Chunk starting at a relative
	// byte offset carries, before a table header. Nil means none.
	headerFor func(int) string
	out       []unit
}

// baseHeader returns the header the tier gives a Chunk starting at start.
func (s *splitter) baseHeader(start int) string {
	if s.headerFor == nil {
		return ""
	}
	return s.headerFor(start)
}

func (s *splitter) runes(start, end int) int {
	return utf8.RuneCountInString(s.text[start:end])
}

// tokens returns the tokens of text[start:end] once its surrounding
// whitespace is trimmed, matching the Content EmbeddingContent embeds.
func (s *splitter) tokens(start, end int) int {
	return trimmedTokens(s.cfg.tokenizer(), s.text[start:end])
}

// chunkTokens returns the tokens a Chunk starting at start and ending at end
// would embed with the tier's base header and the table header above it.
func (s *splitter) chunkTokens(start, end int, tableHeader string) int {
	return chunkTokens(s.cfg.tokenizer(), joinContext(s.baseHeader(start), tableHeader), s.text[start:end])
}

// limitAt returns the most tokens a Chunk starting at start may embed,
// including the header it carries and sectionBudget's half-size floor.
func (s *splitter) limitAt(start int, tableHeader string) int {
	return chunkLimit(s.cfg, joinContext(s.baseHeader(start), tableHeader))
}

// units splits the whole text into units, in order and without gaps.
func (s *splitter) units() []unit {
	from := 0
	for _, p := range s.protected {
		s.splitFree(from, p.start, s.cfg.Separators)
		n := s.tokens(p.start, p.end)
		switch {
		case isTableSpan(s.text, p):
			if n > s.caps.table {
				s.tableUnits(p)
			} else {
				s.out = append(s.out, unit{start: p.start, end: p.end})
			}
		case n > s.caps.protected:
			s.forceSplit(p.start, p.end, s.caps.protected)
		default:
			s.out = append(s.out, unit{start: p.start, end: p.end})
		}
		from = p.end
	}
	s.splitFree(from, len(s.text), s.cfg.Separators)
	return s.out
}

// splitFree splits unprotected text[start:end] at the first of seps it
// holds. Each separator becomes a unit of its own, so the merge step can
// end a Chunk right after it; a piece still over its chunkLimit is split
// at the remaining, lower-priority separators, and then by force.
func (s *splitter) splitFree(start, end int, seps []string) {
	if start >= end {
		return
	}
	if s.chunkTokens(start, end, "") <= s.limitAt(start, "") {
		s.out = append(s.out, unit{start: start, end: end})
		return
	}
	for i, sep := range seps {
		if sep == "" || !strings.Contains(s.text[start:end], sep) {
			continue
		}
		for at := start; at < end; {
			j := strings.Index(s.text[at:end], sep)
			if j < 0 {
				s.splitFree(at, end, seps[i+1:])
				break
			}
			s.splitFree(at, at+j, seps[i+1:])
			s.splitFree(at+j, at+j+len(sep), nil)
			at += j + len(sep)
		}
		return
	}
	s.forceSplit(start, end, s.limitAt(start, ""))
}

// tableUnits appends the units of a table span too large for one Chunk. Rows
// are packed greedily, from the header down; each unit starts at a row and
// ends at the next row's start, so a Chunk boundary between two units is a
// row boundary. The first unit holds the header in its Content; later units
// carry it as ContextHeader, and their budget leaves room for it. A row that
// alone passes its budget is cut inside the row, and every piece after the
// first carries the header too. Sizes are token counts.
func (s *splitter) tableUnits(p span) {
	rows := tableRows(s.text, p)
	if len(rows) == 0 {
		s.forceSplit(p.start, p.end, s.cfg.ChunkSize)
		return
	}
	header := tableHeader(s.text, rows)
	first := true
	for i := 0; i < len(rows); {
		carry := ""
		if !first {
			carry = header
		}
		start := rows[i].start
		limit := s.limitAt(start, carry)
		if first && header != "" {
			// The pieces after the row's first one carry the table header.
			limit = min(limit, s.limitAt(start, header))
		}
		if s.chunkTokens(start, rows[i].end, carry) > limit {
			for k, seg := range s.forceCut(start, rows[i].end, limit, carry) {
				segHeader := carry
				if first {
					if k == 0 {
						segHeader = ""
					} else {
						segHeader = header
					}
				}
				s.out = append(s.out, s.tableUnit(seg.start, seg.end, segHeader))
			}
			i++
			first = false
			continue
		}
		next := i + 1
		end := p.end
		if next < len(rows) {
			end = rows[next].start
		}
		for k := i + 1; k <= len(rows); k++ {
			boundary := p.end
			if k < len(rows) {
				boundary = rows[k].start
			}
			if s.chunkTokens(start, boundary, carry) > limit {
				break
			}
			end, next = boundary, k
		}
		s.out = append(s.out, s.tableUnit(start, end, carry))
		i = next
		first = false
	}
}

// tableUnit is one unit of a table piece and the header a Chunk starting
// there carries.
func (s *splitter) tableUnit(start, end int, header string) unit {
	return unit{start: start, end: end, header: header}
}

// forceSplit cuts text[start:end] into units of at most limit tokens,
// counting the tier's base header.
func (s *splitter) forceSplit(start, end, limit int) {
	for _, p := range s.forceCut(start, end, limit, "") {
		s.out = append(s.out, unit{start: p.start, end: p.end})
	}
}

// forceCut returns the spans forceSplit would make, in order: pieces whose
// EmbeddingContent, base and table headers included, holds at most limit
// tokens; each cut is moved back to just after a line break or space when
// one is close.
func (s *splitter) forceCut(start, end, limit int, tableHeader string) []span {
	var out []span
	for start < end {
		cut := start + prefixWithin(s.text[start:end], limit, func(prefix string) int {
			return s.chunkTokens(start, start+len(prefix), tableHeader)
		})
		if cut <= start {
			_, size := utf8.DecodeRuneInString(s.text[start:end])
			cut = start + size
		}
		if cut < end {
			window := s.text[start:cut]
			back := strings.LastIndexAny(window, "\n ")
			if back >= 0 && s.runes(start+back+1, cut) <= forceSplitLookback && back+1 < len(window) {
				cut = start + back + 1
			}
		}
		out = append(out, span{start: start, end: cut})
		start = cut
	}
	return out
}

// piece is a Chunk's byte range and the ContextHeader it carries.
type piece struct {
	start, end int
	header     string
}

// merge packs units into Chunks of at most their chunkLimit tokens. A unit
// over its limit (a protected span) becomes a Chunk of its own. A Chunk that
// starts at a table body unit spends its header's tokens before the rows, so
// it packs fewer of them. Each candidate span is counted whole, because BPE
// counts are not additive across a boundary.
func (s *splitter) merge(units []unit) []Chunk {
	var pieces []piece
	cur := unit{}
	empty := true
	for _, u := range units {
		if empty {
			cur, empty = u, false
			continue
		}
		// A unit ending inside a protected span is a piece the splitter cut
		// at a budget; fusing text before it would make the cut look invalid
		// under the Chunk's larger Content budget. Keep the piece separate.
		if insideSpan(s.protected, u.end) {
			pieces = append(pieces, piece(cur))
			cur, empty = u, false
			continue
		}
		if s.chunkTokens(cur.start, u.end, cur.header) > s.limitAt(cur.start, cur.header) {
			pieces = append(pieces, piece(cur))
			next, none := s.overlap(cur, s.tokens(u.start, u.end))
			if none {
				cur, empty = u, false
				continue
			}
			// The overlap starts in text before any table the Chunk holds,
			// so the header of the Chunk it came from does not apply.
			next.header = ""
			// BPE counts are not additive, so even a tail that fits the
			// reserved room may not fit next to u: drop it rather than
			// overshoot the budget.
			if s.chunkTokens(next.start, u.end, "") > s.limitAt(next.start, "") {
				cur, empty = u, false
				continue
			}
			cur = next
		}
		cur.end = u.end
	}
	if !empty {
		pieces = append(pieces, piece(cur))
	}
	return s.chunks(pieces)
}

// chunks turns byte ranges into Chunks with rune offsets, dropping ranges
// that hold only whitespace.
func (s *splitter) chunks(pieces []piece) []Chunk {
	starts, ends := runeIndex{text: s.text}, runeIndex{text: s.text}
	var out []Chunk
	for _, p := range pieces {
		content := s.text[p.start:p.end]
		if strings.TrimSpace(content) == "" {
			continue
		}
		out = append(out, Chunk{
			Content:       content,
			ContextHeader: p.header,
			Seq:           len(out),
			Start:         starts.runeOffset(p.start),
			End:           ends.runeOffset(p.end),
		})
	}
	return out
}

// runeOffsets returns the byte offset of every rune boundary in text,
// including its end.
func runeOffsets(text string) []int {
	offsets := make([]int, 0, utf8.RuneCountInString(text)+1)
	for at := range text {
		offsets = append(offsets, at)
	}
	return append(offsets, len(text))
}

// overlap returns the tail of cur that the next Chunk repeats, and whether
// there is none. The tail holds at most min(ChunkOverlap, ChunkSize minus
// the next unit's tokens) tokens and starts right after a semantic boundary:
// a paragraph break if there is one, else a line break, else a sentence end,
// the earliest of its kind so the overlap is as long as allowed. A boundary
// inside a protected span, or with only whitespace after it, does not count.
// With no boundary there is no overlap.
func (s *splitter) overlap(cur unit, nextTokens int) (unit, bool) {
	limit := min(s.cfg.ChunkOverlap, s.cfg.ChunkSize-nextTokens)
	if limit <= 0 {
		return unit{}, true
	}
	text := s.text[cur.start:cur.end]
	offsets := runeOffsets(text)
	tok := s.cfg.tokenizer()
	// The earliest rune start whose suffix fits limit tokens is the farthest
	// the overlap may reach back.
	earliest := sort.Search(len(offsets), func(i int) bool {
		return tok.Count(text[offsets[i]:]) <= limit
	})
	if earliest >= len(offsets)-1 {
		return unit{}, true
	}
	window := len(offsets) - 1
	best, bestPriority := -1, 0
	consider := func(endRune, priority int) {
		if endRune < earliest || endRune >= window ||
			insideSpan(s.protected, cur.start+offsets[endRune]) ||
			strings.TrimSpace(text[offsets[endRune]:]) == "" {
			return
		}
		tail := text[offsets[endRune]:]
		if tok.Count(tail) > limit {
			// The earliest fitting start is a rune boundary, so this only
			// guards a count that is not monotone in the starting rune.
			return
		}
		if best < 0 || priority < bestPriority {
			best, bestPriority = endRune, priority
		}
	}
	at := func(i int) string { return text[offsets[i]:offsets[i+1]] }
	for i := 0; i < window; i++ {
		switch {
		case i+1 < window && at(i) == "\n" && at(i+1) == "\n":
			consider(i+2, 1)
		case i+3 < window && at(i) == "\r" && at(i+1) == "\n" && at(i+2) == "\r" && at(i+3) == "\n":
			consider(i+4, 1)
		case at(i) == "\n" && (i == 0 || at(i-1) != "\n") && (i+1 == window || at(i+1) != "\n"):
			consider(i+1, 2)
		case strings.Contains("。？！", at(i)):
			consider(i+1, 3)
		case i+1 < window && strings.Contains(".?!", at(i)) && at(i+1) == " ":
			consider(i+2, 3)
		}
	}
	if best < 0 {
		return unit{}, true
	}
	return unit{start: cur.start + offsets[best], end: cur.end}, false
}
