package chunker

import (
	"slices"
	"testing"
)

func TestNormalizeSplitterConfig(t *testing.T) {
	tests := []struct {
		name        string
		in          SplitterConfig
		wantSize    int
		wantOverlap int
	}{
		{"empty config gets both defaults", SplitterConfig{}, DefaultChunkSize, DefaultChunkOverlap},
		{"explicit zero overlap is kept", SplitterConfig{ChunkSize: 300}, 300, 0},
		{"unset size with zero overlap gets the default overlap", SplitterConfig{ChunkOverlap: 0}, DefaultChunkSize, DefaultChunkOverlap},
		{"negative overlap becomes the default", SplitterConfig{ChunkSize: 300, ChunkOverlap: -1}, 300, DefaultChunkOverlap},
		{"overlap is capped at half the size", SplitterConfig{ChunkSize: 100, ChunkOverlap: 90}, 100, 50},
		{"an explicit size keeps it", SplitterConfig{ChunkSize: 800, ChunkOverlap: 10}, 800, 10},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeSplitterConfig(tt.in)
			if got.ChunkSize != tt.wantSize || got.ChunkOverlap != tt.wantOverlap {
				t.Fatalf("size, overlap = %d, %d; want %d, %d", got.ChunkSize, got.ChunkOverlap, tt.wantSize, tt.wantOverlap)
			}
			if len(got.Separators) == 0 {
				t.Fatal("no separators after defaults")
			}
		})
	}
}

func TestNormalizeSplitterConfigDefaultsAndExplicitFields(t *testing.T) {
	cfg := NormalizeSplitterConfig(SplitterConfig{})
	if cfg.ChunkSize != DefaultChunkSize || cfg.ChunkOverlap != DefaultChunkOverlap {
		t.Fatalf("size, overlap = %d, %d", cfg.ChunkSize, cfg.ChunkOverlap)
	}
	if !slices.Equal(cfg.Separators, DefaultConfig().Separators) {
		t.Fatalf("separators = %q", cfg.Separators)
	}
	if kept := NormalizeSplitterConfig(SplitterConfig{ChunkSize: 256}); kept.ChunkOverlap != 0 {
		t.Fatalf("explicit zero overlap became %d", kept.ChunkOverlap)
	}
	if capped := NormalizeSplitterConfig(SplitterConfig{ChunkSize: 100, ChunkOverlap: 90}); capped.ChunkOverlap != 50 {
		t.Fatalf("overlap 90 on size 100 normalized to %d, want the 50 that runs", capped.ChunkOverlap)
	}
}

func TestMergePeersDefaultsAndCap(t *testing.T) {
	defaults := DefaultConfig()
	if !defaults.MergePeers || defaults.MinChunkSize != DefaultMinChunkSize {
		t.Fatalf("DefaultConfig() = %+v, want merge_peers on with the %d-token minimum", defaults, DefaultMinChunkSize)
	}
	if literal := (SplitterConfig{ChunkSize: 300}); literal.MergePeers || literal.MinChunkSize != 0 {
		t.Fatalf("a literal config = %+v, want merge_peers off and no minimum", literal)
	}

	filled := NormalizeSplitterConfig(SplitterConfig{ChunkSize: 300, MergePeers: true})
	if filled.MinChunkSize != DefaultMinChunkSize {
		t.Fatalf("MinChunkSize = %d, want the default %d", filled.MinChunkSize, DefaultMinChunkSize)
	}
	capped := NormalizeSplitterConfig(SplitterConfig{ChunkSize: 100, MergePeers: true, MinChunkSize: 500})
	if capped.MinChunkSize != 99 {
		t.Fatalf("MinChunkSize = %d, want it capped below ChunkSize at 99", capped.MinChunkSize)
	}
	off := NormalizeSplitterConfig(SplitterConfig{ChunkSize: 100, MinChunkSize: 500})
	if off.MinChunkSize != 500 {
		t.Fatalf("MinChunkSize = %d with merge_peers off, want it left alone", off.MinChunkSize)
	}
}

func TestNormalizeLineEndings(t *testing.T) {
	if got := NormalizeLineEndings("a\r\nb\rc\n"); got != "a\nb\nc\n" {
		t.Fatalf("got %q", got)
	}
}

func TestApproxTokenCount(t *testing.T) {
	tests := []struct {
		text, lang string
		want       int
	}{
		{"", LangEnglish, 0},
		{"abcdefgh", LangEnglish, 2},         // 8 chars / 4
		{"thuế thu nhập", LangVietnamese, 7}, // 13 chars / 2, rounded
		{"税率很高", LangChinese, 2},             // 4 chars / 1.7, rounded
		{"x", LangEnglish, 1},                // never below one token
		{"abcdef", "klingon", 2},             // unknown: mixed, 6 / 3
	}
	for _, tt := range tests {
		if got := ApproxTokenCount(tt.text, tt.lang); got != tt.want {
			t.Errorf("ApproxTokenCount(%q, %q) = %d, want %d", tt.text, tt.lang, got, tt.want)
		}
	}
}

func TestDetectLanguage(t *testing.T) {
	tests := []struct{ text, want string }{
		{"", LangMixed},
		{"The quick brown fox jumps over the lazy dog.", LangEnglish},
		{"Điều 1. Phạm vi điều chỉnh của Luật thuế thu nhập cá nhân.", LangVietnamese},
		{"个人所得税是对个人取得的各项所得征收的一种税。", LangChinese},
		{"12345 !!!", LangMixed},
		{"Le président a été élu à la majorité des voix.", LangEnglish},
		{"La información está también disponible en español.", LangEnglish},
		{"Luat thue thu nhap ca nhan khong dau.", LangEnglish},
	}
	for _, tt := range tests {
		if got := DetectLanguage(tt.text); got != tt.want {
			t.Errorf("DetectLanguage(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
}
