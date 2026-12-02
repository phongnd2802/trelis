//go:build hftokenizers && cgo

package tokenizer

import (
	"bytes"
	"strings"
	"testing"
	"unicode/utf8"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/phongnd2802/trelis/internal/config"
)

const (
	englishText    = "The quick brown fox jumps over the lazy dog."
	vietnameseText = "Thuế thu nhập cá nhân là loại thuế trực thu, đánh vào thu nhập của cá nhân."
)

func loadDefault(t *testing.T) config.Tokenizer {
	t.Helper()
	return config.Tokenizer{
		Name:   config.DefaultTokenizerName,
		Path:   "../../" + config.DefaultTokenizerPath,
		SHA256: config.DefaultTokenizerSHA256,
	}
}

func TestLoadReadsThePinnedTokenizer(t *testing.T) {
	cfg := loadDefault(t)
	tok, info, err := Load(cfg)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if info.Name != config.DefaultTokenizerName {
		t.Errorf("Info.Name = %q, want %q", info.Name, config.DefaultTokenizerName)
	}
	if info.SHA256 != config.DefaultTokenizerSHA256 {
		t.Errorf("Info.SHA256 = %q, want the pinned digest", info.SHA256)
	}
	if got := tok.Count(""); got != 0 {
		t.Errorf("count of empty text = %d, want 0", got)
	}
	// Pinned Qwen3 counts observed on 2026-12-02. A tokenizer.json change is
	// a new pin, so these numbers moving is a deliberate decision.
	if got := tok.Count(englishText); got != 10 {
		t.Errorf("English count = %d, want 10", got)
	}
	if got := tok.Count(vietnameseText); got != 20 {
		t.Errorf("Vietnamese count = %d, want 20", got)
	}
	englishPerRune := float64(tok.Count(englishText)) / float64(utf8.RuneCountInString(englishText))
	vietnamesePerRune := float64(tok.Count(vietnameseText)) / float64(utf8.RuneCountInString(vietnameseText))
	if vietnamesePerRune <= englishPerRune {
		t.Errorf("Vietnamese %.3f tokens/rune is not above English %.3f", vietnamesePerRune, englishPerRune)
	}
}

func TestCountReplacesInvalidUTF8(t *testing.T) {
	cfg := loadDefault(t)
	tok, _, err := Load(cfg)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := tok.Count("\xff"); got != 1 {
		t.Errorf("Count(invalid byte) = %d, want the replacement rune's 1 token", got)
	}
}

func TestCountLogsAndFallsBackWhenEncodingFails(t *testing.T) {
	var logs bytes.Buffer
	previous := zap.L()
	zap.ReplaceGlobals(zap.New(zapcore.NewCore(
		zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
		zapcore.AddSync(&logs),
		zap.DebugLevel,
	)))
	t.Cleanup(func() { zap.ReplaceGlobals(previous) })

	var tok realTokenizer
	if got := tok.Count("\xff"); got != 1 {
		t.Errorf("fallback count = %d, want the replacement rune's 1", got)
	}
	if !strings.Contains(logs.String(), "tokenizer: encode failed, counting runes") {
		t.Errorf("no fallback warning in %q", logs.String())
	}
}

func TestLoadRefusesAWrongSHA256(t *testing.T) {
	cfg := loadDefault(t)
	cfg.SHA256 = strings.Repeat("0", 64)
	_, _, err := Load(cfg)
	if err == nil {
		t.Fatal("Load succeeded with a wrong digest")
	}
	if !strings.Contains(err.Error(), "sha256") || !strings.Contains(err.Error(), cfg.Path) {
		t.Errorf("error %q does not name the digest and the path", err)
	}
}

func TestLoadRefusesAMissingFile(t *testing.T) {
	cfg := loadDefault(t)
	cfg.Path = t.TempDir() + "/tokenizer.json"
	_, _, err := Load(cfg)
	if err == nil {
		t.Fatal("Load succeeded without a file")
	}
	if !strings.Contains(err.Error(), cfg.Path) || !strings.Contains(err.Error(), "make tokenizer") {
		t.Errorf("error %q does not name the path and the fetch command", err)
	}
}
