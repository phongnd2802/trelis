package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
)

// The Langfuse keys come from the environment only, never the YAML file:
// whoever reads the file must not be able to read the credential that exports
// traces (ADR-0014).
const (
	tracingPublicKeyEnv = "TRELIS_TRACING_PUBLIC_KEY"
	tracingSecretKeyEnv = "TRELIS_TRACING_SECRET_KEY"
)

// Tracing configures the OpenTelemetry exporter. It is off by default: with
// Enabled false the process builds a no-op tracer provider and opens no
// connection. Endpoint is the OTLP/HTTP base (Langfuse takes
// <endpoint>/v1/traces) and is required when tracing is on. SampleRatio is
// the head-sampling ratio for root spans; a parent's decision is always
// followed.
type Tracing struct {
	// Enabled turns the exporter on. False installs a no-op provider.
	Enabled bool `mapstructure:"enabled"`
	// Endpoint is the OTLP/HTTP base; required when Enabled is true.
	Endpoint string `mapstructure:"endpoint"`
	// ServiceName is the service.name every span records. Default "trelis".
	ServiceName string `mapstructure:"service_name"`
	// SampleRatio is the head-sampling ratio for root spans, from 0 to 1.
	SampleRatio float64 `mapstructure:"sample_ratio"`
	// CaptureContent records prompts, completions and tool input/output on a
	// span, so whoever can read the tracing backend can read every Document,
	// Restricted ones included (ADR-0017). It only matters while Enabled is
	// true. Default true.
	CaptureContent bool `mapstructure:"capture_content"`
	// MaxContentBytes is the most bytes kept of one content attribute; the
	// rest is cut at a UTF-8 boundary and ends with the number of bytes cut.
	// Default 262144; at least 1024 so the suffix fits.
	MaxContentBytes int `mapstructure:"max_content_bytes"`
	// PublicKey and SecretKey are the Langfuse credentials read from
	// TRELIS_TRACING_PUBLIC_KEY and TRELIS_TRACING_SECRET_KEY. They are never
	// read from YAML and never logged.
	PublicKey string `mapstructure:"-"`
	SecretKey string `mapstructure:"-"`
}

// readKeysFromEnv fills the Langfuse credentials from the environment. An
// unset variable stays empty; validation refuses a partially configured pair
// when tracing is enabled.
func (t *Tracing) readKeysFromEnv() {
	t.PublicKey = os.Getenv(tracingPublicKeyEnv)
	t.SecretKey = os.Getenv(tracingSecretKeyEnv)
}

func (t Tracing) validate() []error {
	var errs []error
	if !(t.SampleRatio >= 0 && t.SampleRatio <= 1) {
		errs = append(errs, fmt.Errorf("tracing.sample_ratio must be between 0 and 1, got %v", t.SampleRatio))
	}
	if strings.TrimSpace(t.ServiceName) == "" {
		errs = append(errs, fmt.Errorf("tracing.service_name must not be blank"))
	}
	// The truncation suffix carries a byte count, so a tiny limit could not
	// say how much was cut; 1024 leaves room for it and a useful prefix.
	if t.MaxContentBytes < 1024 {
		errs = append(errs, fmt.Errorf(
			"tracing.max_content_bytes must be at least 1024, got %d", t.MaxContentBytes))
	}
	if t.Endpoint != "" {
		errs = append(errs, validateTracingEndpoint(t.Endpoint)...)
	}
	if !t.Enabled {
		return errs
	}
	if strings.TrimSpace(t.Endpoint) == "" {
		errs = append(errs, fmt.Errorf("tracing.endpoint is required when tracing.enabled is true"))
	}
	if t.PublicKey == "" || t.SecretKey == "" {
		errs = append(errs, fmt.Errorf("%s and %s are required when tracing.enabled is true",
			tracingPublicKeyEnv, tracingSecretKeyEnv))
	}
	return errs
}

// validateTracingEndpoint reports why endpoint cannot be the base of the
// OTLP/HTTP exporter. The keys are sent on every export, so a URL with a
// query, fragment or user info is refused rather than forwarded.
func validateTracingEndpoint(raw string) []error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return []error{fmt.Errorf(
			"tracing.endpoint must be an absolute http(s) URL with no query, fragment or user info")}
	}
	return nil
}
