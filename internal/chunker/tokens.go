package chunker

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Language labels for token estimates.
const (
	LangEnglish    = "en"
	LangVietnamese = "vi"
	LangChinese    = "zh"
	LangMixed      = "mixed"
)

// charsPerToken is roughly how many runes one token covers in common BPE
// vocabularies, rounded down so estimates run high. Vietnamese is low
// because its tone marks break words into several tokens.
var charsPerToken = map[string]float64{
	LangEnglish:    4.0,
	LangVietnamese: 2.0,
	LangChinese:    1.7,
	LangMixed:      3.0,
}

func ratioFor(lang string) float64 {
	if r, ok := charsPerToken[lang]; ok {
		return r
	}
	return charsPerToken[LangMixed]
}

// ApproxTokenCount estimates the tokens in s for lang, without a tokenizer.
// An unknown lang counts as mixed. Non-empty text is at least one token.
func ApproxTokenCount(s, lang string) int {
	n := utf8.RuneCountInString(s)
	if n == 0 {
		return 0
	}
	return max(1, int(float64(n)/ratioFor(lang)+0.5))
}

// Tokenizer counts tokens the way the embedding model does. Chunk sizes,
// overlap, the merge minimum and the parent size are all measured through it,
// so the ContextHeader a Chunk embeds is part of its budget.
type Tokenizer interface {
	// Count returns the number of tokens text occupies.
	Count(text string) int
}

// EstimateTokenizer is the Tokenizer for a build without the embedding
// model's own tokenizer: it estimates from the script mix of each text.
type EstimateTokenizer struct{}

// Count estimates text's tokens from its script mix.
func (EstimateTokenizer) Count(text string) int {
	return ApproxTokenCount(text, DetectLanguage(text))
}

// tokenizer returns cfg's tokenizer, or the estimate when none is set, so a
// literal config and an unconfigured library caller still split.
func (cfg SplitterConfig) tokenizer() Tokenizer {
	if cfg.Tokenizer != nil {
		return cfg.Tokenizer
	}
	return EstimateTokenizer{}
}

// trimmedTokens returns the tokens of text once its surrounding whitespace
// is trimmed, matching the Content EmbeddingContent embeds.
func trimmedTokens(tok Tokenizer, text string) int {
	return tok.Count(strings.TrimSpace(text))
}

// chunkTokens returns the tokens a Chunk with header and content embeds.
func chunkTokens(tok Tokenizer, header, content string) int {
	return tok.Count(Chunk{Content: content, ContextHeader: header}.EmbeddingContent())
}

// maxTokenBytes is a generous ceiling on how many UTF-8 bytes one token
// covers. It bounds the first window tokenPrefix measures, so cutting a huge
// unseparated text costs work proportional to the piece, not to the whole
// remaining text.
const maxTokenBytes = 16

// runeStart moves n back to the start of its rune.
func runeStart(text string, n int) int {
	if n <= 0 {
		return 0
	}
	if n >= len(text) {
		return len(text)
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return n
}

// prefixWithin returns the byte length of the longest prefix of text whose
// count is at most limit, cut at a rune boundary. count sees the candidate
// prefix, so a caller can include a header in the budget. Non-empty text
// with limit at least 1 always yields at least one rune.
func prefixWithin(text string, limit int, count func(string) int) int {
	if text == "" || limit <= 0 {
		return 0
	}
	hi := runeStart(text, min(len(text), limit*maxTokenBytes))
	lo := 0
	if hi > 0 && count(text[:hi]) <= limit {
		lo = hi
		if hi == len(text) {
			return hi
		}
		for {
			next := runeStart(text, min(len(text), hi*2))
			if next <= hi {
				break
			}
			hi = next
			if count(text[:hi]) > limit {
				break
			}
			lo = hi
			if hi == len(text) {
				return hi
			}
		}
	}
	best := lo
	for hi-lo > 1 {
		mid := runeStart(text, (lo+hi)/2)
		if mid <= lo {
			mid = runeStart(text, lo+1)
			if mid <= lo {
				break
			}
		}
		if count(text[:mid]) <= limit {
			best, lo = mid, mid
			continue
		}
		hi = mid
	}
	if best == 0 {
		_, size := utf8.DecodeRuneInString(text)
		return size
	}
	return best
}

// DetectLanguage labels text by script, cheaply, for token estimates only:
// LangChinese when CJK dominates, LangVietnamese when Latin text carries
// Vietnamese letters, LangEnglish for other Latin text, and LangMixed when
// scripts are mixed or there are no letters.
func DetectLanguage(text string) string {
	var cjk, latin, vietnamese int
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul):
			cjk++
		case isVietnameseLetter(r):
			vietnamese++
			latin++
		case unicode.Is(unicode.Latin, r):
			latin++
		}
	}
	total := cjk + latin
	switch {
	case total == 0:
		return LangMixed
	case cjk*100 >= total*15 && latin*100 >= total*15:
		return LangMixed
	case cjk > latin:
		return LangChinese
	case vietnamese*100 >= latin*3:
		// Even short Vietnamese text has a letter with a diacritic in
		// most words; 3% of letters rules out loanwords in English text.
		return LangVietnamese
	default:
		return LangEnglish
	}
}

// isVietnameseLetter reports whether r is a letter only Vietnamese uses:
// đ, ă, ơ, ư, or a vowel from the Latin Extended Additional block (ạ, ế,
// ữ, ...), where most Vietnamese tone-marked vowels live. Accented letters
// French or Spanish share, such as é or á, do not count.
func isVietnameseLetter(r rune) bool {
	switch unicode.ToLower(r) {
	case 'đ', 'ă', 'ơ', 'ư':
		return true
	}
	return r >= 0x1EA0 && r <= 0x1EF9
}
