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
