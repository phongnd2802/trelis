// Package docling talks to docling-serve's asynchronous conversion API and
// maps the DoclingDocument layout it returns onto the Markdown ingest stores
// as a Document's parsed text (ADR-0019).
package docling

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BBox is one element's bounding box on its page, in Docling's coordinate
// space. CoordOrigin is TOPLEFT or BOTTOMLEFT.
type BBox struct {
	L           float64 `json:"l"`
	T           float64 `json:"t"`
	R           float64 `json:"r"`
	B           float64 `json:"b"`
	CoordOrigin string  `json:"coord_origin"`
}

// LayoutEntry is one DoclingDocument item aligned to the Markdown that became
// the Document's parsed text: the rune range it covers, and where on the
// original page it came from.
type LayoutEntry struct {
	// Start is the first rune of the Markdown the item covers.
	Start int `json:"start"`
	// End is the rune just past the item's last one.
	End int `json:"end"`
	// Page is the item's 1-based page number in the Source File.
	Page int `json:"page"`
	// BBox is the item's bounding box on that page.
	BBox BBox `json:"bbox"`
}

// doclingDocument is the part of docling-core's DoclingDocument the layout
// map needs. Items are resolved by $ref from body.children, so a group can
// nest any item or another group.
type doclingDocument struct {
	Body   doclingNode `json:"body"`
	Texts  []textItem  `json:"texts"`
	Tables []tableItem `json:"tables"`
	Groups []groupItem `json:"groups"`
}

type doclingNode struct {
	Children []reference `json:"children"`
}

type reference struct {
	Ref string `json:"$ref"`
}

type textItem struct {
	Label string       `json:"label"`
	Text  string       `json:"text"`
	Prov  []provenance `json:"prov"`
}

type tableItem struct {
	Data tableData    `json:"data"`
	Prov []provenance `json:"prov"`
}

type tableData struct {
	Cells []tableCell `json:"table_cells"`
}

type tableCell struct {
	Text     string `json:"text"`
	StartRow int    `json:"start_row_offset_idx"`
	StartCol int    `json:"start_col_offset_idx"`
}

type groupItem struct {
	Children []reference `json:"children"`
}

type provenance struct {
	PageNo int  `json:"page_no"`
	BBox   BBox `json:"bbox"`
}

// Align maps doclingJSON, a DoclingDocument, onto markdown. It walks the body
// tree in reading order, matches every text item and table at or after the
// cursor of the previous match, and returns the rune range, page and bounding
// box of each match. Items that cannot be found, or that carry no provenance,
// are left out and the cursor stays where it was. The result is therefore in
// Markdown order and covers only what a reader can highlight.
func Align(doclingJSON []byte, markdown string) ([]LayoutEntry, error) {
	decoded, err := unwrapDocument(doclingJSON)
	if err != nil {
		return nil, err
	}
	var document doclingDocument
	if err := json.Unmarshal(decoded, &document); err != nil {
		return nil, fmt.Errorf("docling: decode layout: %w", err)
	}

	markdownRunes := []rune(markdown)
	folded, starts, ends := fold(markdown)
	entries := make([]LayoutEntry, 0, len(document.Texts)+len(document.Tables))
	cursor := 0

	var walk func([]reference)
	walk = func(refs []reference) {
		for _, ref := range refs {
			kind, index, ok := parseRef(ref.Ref)
			if !ok {
				continue
			}
			switch kind {
			case "texts":
				if index < 0 || index >= len(document.Texts) {
					continue
				}
				item := document.Texts[index]
				if len(item.Prov) == 0 {
					continue
				}
				needle := foldString(item.Text)
				if needle == "" {
					continue
				}
				start, end, next, found := match(folded, starts, ends, cursor, needle)
				if !found {
					continue
				}
				entries = append(entries, newEntry(start, end, item.Prov[0]))
				cursor = next
			case "tables":
				if index < 0 || index >= len(document.Tables) {
					continue
				}
				item := document.Tables[index]
				if len(item.Prov) == 0 {
					continue
				}
				needle := foldString(firstCellText(item.Data.Cells))
				if needle == "" {
					continue
				}
				start, end, next, found := match(folded, starts, ends, cursor, needle)
				if !found {
					continue
				}
				start, end = tableBlock(markdownRunes, start, end)
				entries = append(entries, newEntry(start, end, item.Prov[0]))
				cursor = next
			case "groups":
				if index < 0 || index >= len(document.Groups) {
					continue
				}
				walk(document.Groups[index].Children)
			}
		}
	}
	walk(document.Body.Children)
	return entries, nil
}

// unwrapDocument accepts json_content both as the DoclingDocument object and
// as a JSON string holding it, which docling-serve versions differ on.
func unwrapDocument(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("docling: decode layout: empty DoclingDocument")
	}
	if trimmed[0] != '"' {
		return trimmed, nil
	}
	var encoded string
	if err := json.Unmarshal(trimmed, &encoded); err != nil {
		return nil, fmt.Errorf("docling: decode layout: %w", err)
	}
	return []byte(encoded), nil
}

// newEntry builds a layout entry from an aligned rune range and the item's
// first provenance record.
func newEntry(start, end int, prov provenance) LayoutEntry {
	origin := prov.BBox.CoordOrigin
	if origin == "" {
		origin = "TOPLEFT"
	}
	return LayoutEntry{
		Start: start,
		End:   end,
		Page:  prov.PageNo,
		BBox: BBox{
			L: prov.BBox.L, T: prov.BBox.T, R: prov.BBox.R, B: prov.BBox.B,
			CoordOrigin: origin,
		},
	}
}

// parseRef splits "#/texts/3" into its collection and index.
func parseRef(ref string) (kind string, index int, ok bool) {
	rest, found := strings.CutPrefix(ref, "#/")
	if !found {
		return "", 0, false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return "", 0, false
	}
	var n int
	if _, err := fmt.Sscan(parts[1], &n); err != nil {
		return "", 0, false
	}
	return parts[0], n, true
}

// match finds needle in folded at or after cursor. It returns the original
// rune range and the folded position just past the match, which becomes the
// next cursor.
func match(folded []rune, starts, ends []int, cursor int, needle string) (start, end, next int, ok bool) {
	if cursor >= len(folded) {
		return 0, 0, cursor, false
	}
	needleRunes := []rune(needle)
	from := folded[cursor:]
	byteIndex := strings.Index(string(from), string(needleRunes))
	if byteIndex < 0 {
		return 0, 0, cursor, false
	}
	startFolded := cursor + utf8.RuneCountInString(string(from[:byteIndex]))
	endFolded := startFolded + len(needleRunes)
	if endFolded > len(ends) {
		return 0, 0, cursor, false
	}
	return starts[startFolded], ends[endFolded-1], endFolded, true
}

// tableBlock widens a match on a table's first cell to the whole Markdown
// table: from the start of its line through the end of the last consecutive
// pipe-delimited line. A match outside a table keeps its own extent.
func tableBlock(runes []rune, start, end int) (int, int) {
	lineStart := start
	for lineStart > 0 && runes[lineStart-1] != '\n' {
		lineStart--
	}
	lineEnd := endOfLine(runes, lineStart)
	if !isTableLine(runes[lineStart:lineEnd]) {
		return start, end
	}
	blockEnd := lineEnd
	for pos := lineEnd; pos < len(runes); {
		if runes[pos] != '\n' {
			break
		}
		pos++
		nextEnd := endOfLine(runes, pos)
		if !isTableLine(runes[pos:nextEnd]) {
			break
		}
		blockEnd = nextEnd
		pos = nextEnd
	}
	return lineStart, blockEnd
}

// endOfLine returns the rune index of the newline ending the line that starts
// at pos, or len(runes) when there is none.
func endOfLine(runes []rune, pos int) int {
	for i := pos; i < len(runes); i++ {
		if runes[i] == '\n' {
			return i
		}
	}
	return len(runes)
}

// isTableLine reports whether line is a Markdown table row.
func isTableLine(line []rune) bool {
	trimmed := strings.TrimSpace(string(line))
	return strings.HasPrefix(trimmed, "|") && strings.Count(trimmed, "|") >= 2
}

// firstCellText is the text of the first non-blank cell in reading order,
// which is what the Markdown table's first line carries.
func firstCellText(cells []tableCell) string {
	best := tableCell{StartRow: -1, StartCol: -1}
	for _, cell := range cells {
		if strings.TrimSpace(cell.Text) == "" {
			continue
		}
		if best.StartRow < 0 || cell.StartRow < best.StartRow ||
			(cell.StartRow == best.StartRow && cell.StartCol < best.StartCol) {
			best = cell
		}
	}
	return best.Text
}

// fold renders s as the text the Markdown would show a reader: whitespace
// runs collapse to one space, backslash escapes lose their backslash, and
// emphasis and heading markers are dropped. It returns, for every folded
// rune, its span in the original string: a skipped marker immediately after a
// rune widens that rune's end, so "C#" and "snake_case" map back to the whole
// token. fold runs over item text too, so both sides normalise the same way.
func fold(s string) ([]rune, []int, []int) {
	input := []rune(s)
	folded := make([]rune, 0, len(input))
	starts := make([]int, 0, len(input))
	ends := make([]int, 0, len(input))
	lastWasSpace := true
	appendRune := func(r rune, start, end int) {
		folded = append(folded, r)
		starts = append(starts, start)
		ends = append(ends, end)
		lastWasSpace = false
	}
	// skipMarker widens the previous rune over a marker that is not part of
	// the rendered text, unless the marker opens a token after a space.
	skipMarker := func(i int) {
		if !lastWasSpace && len(ends) > 0 {
			ends[len(ends)-1] = i + 1
		}
	}

	for i := 0; i < len(input); i++ {
		switch r := input[i]; {
		case r == '\\' && i+1 < len(input) && isMarkdownPunctuation(input[i+1]):
			i++
			if isMarkdownMarker(input[i]) {
				// An escaped marker is still a marker for matching, so
				// "under\_score" and the plain text "under_score" agree.
				skipMarker(i)
				continue
			}
			appendRune(input[i], i, i+1)
		case unicode.IsSpace(r):
			if !lastWasSpace && len(folded) > 0 {
				folded = append(folded, ' ')
				starts = append(starts, i)
				ends = append(ends, i+1)
				lastWasSpace = true
			}
			for i+1 < len(input) && unicode.IsSpace(input[i+1]) {
				i++
			}
		case isMarkdownMarker(r):
			skipMarker(i)
		default:
			appendRune(r, i, i+1)
		}
	}
	return folded, starts, ends
}

// foldString renders an item's plain text with the same rules as the Markdown,
// so an item such as "C#", "a*b" or "snake_case" matches however the Markdown
// writer spelled it.
func foldString(s string) string {
	folded, _, _ := fold(s)
	return string(folded)
}

// isMarkdownPunctuation reports whether r can be backslash-escaped in
// Markdown.
func isMarkdownPunctuation(r rune) bool {
	return strings.ContainsRune("\\`*_{}[]()#+-.!|>~", r)
}

// isMarkdownMarker reports whether r is an emphasis or heading marker that
// the rendered text does not show.
func isMarkdownMarker(r rune) bool {
	switch r {
	case '*', '_', '`', '#', '~':
		return true
	}
	return false
}
