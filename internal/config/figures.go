package config

import "fmt"

// Figures configures which of the images taken out of a Document become
// Figures and the limits that keep tiny or repeated ones out of the store
// (ADR-0006, GLOSSARY.md).
type Figures struct {
	// Enabled extracts images while parsing and stores the kept ones. With
	// it off, ingest takes no images out of a Document at all.
	Enabled bool `mapstructure:"enabled"`
	// MinSidePx skips an image under this many pixels on either side. It
	// applies only when the bytes can be decoded, so an EMF, WMF or SVG is
	// judged by MinBytes alone.
	MinSidePx int `mapstructure:"min_side_px"`
	// MinBytes skips an image smaller than this many bytes.
	MinBytes int64 `mapstructure:"min_bytes"`
	// MaxPerDocument keeps at most this many Figures per Document; a later
	// image is skipped.
	MaxPerDocument int `mapstructure:"max_per_document"`
}

func init() {
	defaults["figures.enabled"] = true
	defaults["figures.min_side_px"] = 64
	defaults["figures.min_bytes"] = 2048
	defaults["figures.max_per_document"] = 200
}

// validate reports every way the Figures settings cannot run as written. A
// zero cap is allowed only while Figures are off, where nothing is selected.
func (f Figures) validate() []error {
	var errs []error
	if f.MinSidePx < 0 {
		errs = append(errs, fmt.Errorf("figures.min_side_px must not be negative, got %d", f.MinSidePx))
	}
	if f.MinBytes < 0 {
		errs = append(errs, fmt.Errorf("figures.min_bytes must not be negative, got %d", f.MinBytes))
	}
	if f.MaxPerDocument < 0 {
		errs = append(errs, fmt.Errorf("figures.max_per_document must not be negative, got %d", f.MaxPerDocument))
	} else if f.Enabled && f.MaxPerDocument < 1 {
		errs = append(errs, fmt.Errorf("figures.max_per_document must be at least 1 while figures are enabled, got %d", f.MaxPerDocument))
	}
	return errs
}
