package config

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Parsing configures how ingest reads a Source File the in-process parser
// cannot turn into text, or one that is a scan with no text layer.
type Parsing struct {
	// Docling configures the docling-serve fallback converter.
	Docling Docling `mapstructure:"docling"`
}

// Docling configures the docling-serve fallback converter (ADR-0019). A
// Source File anydoc cannot read, or a scan with too little text, is sent to
// docling-serve with OCR and indexed from the Markdown it returns.
type Docling struct {
	// BaseURL is the docling-serve origin, such as http://localhost:5001.
	// Empty disables the fallback, so an unreadable Source File fails ingest
	// with "OCR not configured" instead of being converted.
	BaseURL string `mapstructure:"base_url"`
	// OCREngine names the OCR engine docling-serve runs, used only while the
	// fallback is enabled.
	OCREngine string `mapstructure:"ocr_engine"`
	// OCRLang lists the OCR languages in Tesseract style, such as en and vi.
	// It is required while the fallback is enabled.
	OCRLang []string `mapstructure:"ocr_lang"`
	// MinCharsPerPage is the non-whitespace character count per page below
	// which a PDF counts as a scan. Zero sends every PDF anydoc could not read
	// through Docling; it never sends one anydoc read normally.
	MinCharsPerPage int `mapstructure:"min_chars_per_page"`
	// Timeout bounds one conversion, including the polling.
	Timeout time.Duration `mapstructure:"timeout"`
	// PollInterval is how often the async conversion's status is polled.
	PollInterval time.Duration `mapstructure:"poll_interval"`
}

func init() {
	defaults["parsing.docling.base_url"] = "http://localhost:5001"
	defaults["parsing.docling.ocr_engine"] = "easyocr"
	defaults["parsing.docling.ocr_lang"] = []string{"en", "vi"}
	defaults["parsing.docling.min_chars_per_page"] = 50
	defaults["parsing.docling.timeout"] = 30 * time.Minute
	defaults["parsing.docling.poll_interval"] = 2 * time.Second
}

// Enabled reports whether the fallback is configured. An empty BaseURL is the
// one switch that turns it off.
func (d Docling) Enabled() bool {
	return strings.TrimSpace(d.BaseURL) != ""
}

// validate reports every way the Docling settings cannot run as written. The
// engine and languages are required only while the fallback is enabled, since
// a disabled converter is never dialled.
func (d Docling) validate() []error {
	var errs []error
	if d.Enabled() {
		if u, err := url.Parse(d.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf(
				"parsing.docling.base_url must be an absolute http(s) URL, got %q", d.BaseURL))
		}
		if strings.TrimSpace(d.OCREngine) == "" {
			errs = append(errs, fmt.Errorf(
				"parsing.docling.ocr_engine is required while parsing.docling.base_url is set"))
		}
		if len(nonEmpty(d.OCRLang)) == 0 {
			errs = append(errs, fmt.Errorf(
				"parsing.docling.ocr_lang must list at least one language while parsing.docling.base_url is set"))
		}
	}
	if d.MinCharsPerPage < 0 {
		errs = append(errs, fmt.Errorf("parsing.docling.min_chars_per_page must not be negative, got %d", d.MinCharsPerPage))
	}
	if d.Timeout <= 0 {
		errs = append(errs, fmt.Errorf("parsing.docling.timeout must be greater than 0, got %v", d.Timeout))
	}
	if d.PollInterval <= 0 || d.PollInterval >= d.Timeout {
		errs = append(errs, fmt.Errorf(
			"parsing.docling.poll_interval must be greater than 0 and less than parsing.docling.timeout (%v), got %v",
			d.Timeout, d.PollInterval))
	}
	return errs
}

// nonEmpty returns values without their surrounding space, dropping empty
// ones. An env list such as " " splits into one blank entry, which is not a
// language.
func nonEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Languages returns the configured OCR languages without surrounding space,
// so a list written as "en, vi" reaches docling-serve as en and vi.
func (d Docling) Languages() []string {
	return nonEmpty(d.OCRLang)
}
