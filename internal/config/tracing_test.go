package config

import (
	"strings"
	"testing"
)

// validTracingYAML enables tracing with an endpoint and no keys in the file;
// a test that needs keys sets them in the environment.
const validTracingYAML = validYAML + `
tracing:
  enabled: true
  endpoint: https://cloud.langfuse.com/api/public/otel
`

func TestTracingIsOffByDefault(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Tracing.Enabled {
		t.Error("Tracing.Enabled = true, want false unless the config turns it on")
	}
	if cfg.Tracing.Endpoint != "" {
		t.Errorf("Tracing.Endpoint = %q, want empty", cfg.Tracing.Endpoint)
	}
	if cfg.Tracing.ServiceName != "trelis" {
		t.Errorf("Tracing.ServiceName = %q, want trelis", cfg.Tracing.ServiceName)
	}
	if cfg.Tracing.SampleRatio != 1 {
		t.Errorf("Tracing.SampleRatio = %v, want 1", cfg.Tracing.SampleRatio)
	}
	if !cfg.Tracing.CaptureContent {
		t.Error("Tracing.CaptureContent = false, want true by default")
	}
	if cfg.Tracing.MaxContentBytes != 262144 {
		t.Errorf("Tracing.MaxContentBytes = %d, want 262144", cfg.Tracing.MaxContentBytes)
	}
}

func TestTracingReadsItsContentSettings(t *testing.T) {
	path := writeConfig(t, validTracingYAML+`
  capture_content: false
  max_content_bytes: 8192
`)
	t.Setenv("TRELIS_TRACING_PUBLIC_KEY", "pk-lf-public")
	t.Setenv("TRELIS_TRACING_SECRET_KEY", "sk-lf-secret")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Tracing.CaptureContent {
		t.Error("Tracing.CaptureContent = true, want the YAML value false")
	}
	if cfg.Tracing.MaxContentBytes != 8192 {
		t.Errorf("Tracing.MaxContentBytes = %d, want the YAML value 8192", cfg.Tracing.MaxContentBytes)
	}
}

func TestTracingContentSettingsEnvOverride(t *testing.T) {
	t.Setenv("TRELIS_TRACING_CAPTURE_CONTENT", "false")
	t.Setenv("TRELIS_TRACING_MAX_CONTENT_BYTES", "4096")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Tracing.CaptureContent {
		t.Error("Tracing.CaptureContent = true, want the env value false")
	}
	if cfg.Tracing.MaxContentBytes != 4096 {
		t.Errorf("Tracing.MaxContentBytes = %d, want the env value 4096", cfg.Tracing.MaxContentBytes)
	}
}

func TestTracingReadsItsKeysFromTheEnvironmentOnly(t *testing.T) {
	path := writeConfig(t, validTracingYAML)
	t.Setenv("TRELIS_TRACING_PUBLIC_KEY", "pk-lf-public")
	t.Setenv("TRELIS_TRACING_SECRET_KEY", "sk-lf-secret")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Tracing.PublicKey != "pk-lf-public" || cfg.Tracing.SecretKey != "sk-lf-secret" {
		t.Errorf("Tracing keys were not read from the environment")
	}
}

func TestTracingEnabledNeedsBothKeysAndNamesTheVariables(t *testing.T) {
	path := writeConfig(t, validTracingYAML)
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load succeeded without tracing keys, want an error")
	}
	for _, variable := range []string{"TRELIS_TRACING_PUBLIC_KEY", "TRELIS_TRACING_SECRET_KEY"} {
		if !strings.Contains(err.Error(), variable) {
			t.Errorf("error = %v, want it to name %s", err, variable)
		}
	}
}

func TestTracingRejectsKeysInYAML(t *testing.T) {
	path := writeConfig(t, validTracingYAML+`
  public_key: pk-must-not-be-in-the-file
`)
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load accepted tracing.public_key in the YAML file, want an error")
	}
	if strings.Contains(err.Error(), "pk-must-not-be-in-the-file") {
		t.Errorf("error = %v, want it to name the key and not echo its value", err)
	}
}

func TestTracingRejectsInvalidSettings(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		errKey string
	}{
		{
			name:   "relative endpoint",
			body:   validYAML + "\ntracing:\n  enabled: true\n  endpoint: cloud.langfuse.com/api/public/otel\n",
			errKey: "tracing.endpoint",
		},
		{
			name:   "endpoint with a query",
			body:   validYAML + "\ntracing:\n  enabled: true\n  endpoint: https://cloud.langfuse.com/api/public/otel?x=1\n",
			errKey: "tracing.endpoint",
		},
		{
			name:   "enabled without an endpoint",
			body:   validYAML + "\ntracing:\n  enabled: true\n",
			errKey: "tracing.endpoint",
		},
		{
			name:   "sample ratio above 1",
			body:   validTracingYAML + "  sample_ratio: 1.5\n",
			errKey: "tracing.sample_ratio",
		},
		{
			name:   "negative sample ratio",
			body:   validTracingYAML + "  sample_ratio: -0.5\n",
			errKey: "tracing.sample_ratio",
		},
		{
			name:   "blank service name",
			body:   validTracingYAML + "  service_name: \" \"\n",
			errKey: "tracing.service_name",
		},
		{
			name:   "max content bytes below the floor",
			body:   validYAML + "\ntracing:\n  max_content_bytes: 1023\n",
			errKey: "tracing.max_content_bytes",
		},
		{
			name:   "negative max content bytes",
			body:   validYAML + "\ntracing:\n  max_content_bytes: -1\n",
			errKey: "tracing.max_content_bytes",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfig(t, tc.body)
			t.Setenv("TRELIS_TRACING_PUBLIC_KEY", "pk")
			t.Setenv("TRELIS_TRACING_SECRET_KEY", "sk")
			_, err := Load(path)
			if err == nil {
				t.Fatalf("Load accepted %s, want an error naming %s", tc.name, tc.errKey)
			}
			if !strings.Contains(err.Error(), tc.errKey) {
				t.Errorf("error = %v, want it to name %s", err, tc.errKey)
			}
		})
	}
}

func TestModelPriceIsOptionalPerRole(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML+`
models:
  chat:
    base_url: http://localhost:4000/v1
    model: local-chat
    price:
      input_per_million: 0.15
      output_per_million: 0.6
  embedding:
    base_url: http://localhost:4000/v1
    model: local-embedding
    price:
      input_per_million: 0.02
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p := cfg.Models.Chat.Price; p.InputPerMillion == nil || *p.InputPerMillion != 0.15 ||
		p.OutputPerMillion == nil || *p.OutputPerMillion != 0.6 {
		t.Errorf("Chat price = %+v, want 0.15 input and 0.6 output", p)
	}
	if p := cfg.Models.Embedding.Price; p.InputPerMillion == nil || *p.InputPerMillion != 0.02 ||
		p.OutputPerMillion != nil {
		t.Errorf("Embedding price = %+v, want 0.02 input and no output price", p)
	}
	if p := cfg.Models.Rerank.Price; p.InputPerMillion != nil || p.OutputPerMillion != nil {
		t.Errorf("Rerank price = %+v, want no price", p)
	}
}

func TestModelPriceEnvOverride(t *testing.T) {
	t.Setenv("TRELIS_MODELS_CHAT_PRICE_INPUT_PER_MILLION", "1.25")
	cfg, err := Load(writeConfig(t, validYAML+`
models:
  chat:
    base_url: http://localhost:4000/v1
    model: local-chat
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if p := cfg.Models.Chat.Price.InputPerMillion; p == nil || *p != 1.25 {
		t.Errorf("Chat input price = %v, want the env value 1.25", p)
	}
}

func TestModelPriceRejectsNegativeValues(t *testing.T) {
	cases := []struct {
		name string
		body string
		key  string
	}{
		{
			name: "input",
			body: validYAML + `
models:
  chat:
    base_url: http://localhost:4000/v1
    model: local-chat
    price:
      input_per_million: -0.1
`,
			key: "models.chat.price.input_per_million",
		},
		{
			name: "output",
			body: validYAML + `
models:
  rerank:
    base_url: http://localhost:4000/v1
    model: local-rerank
    price:
      output_per_million: -1
`,
			key: "models.rerank.price.output_per_million",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.body))
			if err == nil {
				t.Fatalf("Load accepted a negative %s price", tc.name)
			}
			if !strings.Contains(err.Error(), tc.key) {
				t.Errorf("error = %v, want it to name %s", err, tc.key)
			}
		})
	}
}

func TestModelPriceAcceptsZero(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML+`
models:
  chat:
    base_url: http://localhost:4000/v1
    model: local-chat
    price:
      input_per_million: 0
      output_per_million: 0
`))
	if err != nil {
		t.Fatalf("Load rejected a zero price: %v", err)
	}
	if p := cfg.Models.Chat.Price; p.InputPerMillion == nil || *p.InputPerMillion != 0 ||
		p.OutputPerMillion == nil || *p.OutputPerMillion != 0 {
		t.Errorf("Chat price = %+v, want both sides set to 0", p)
	}
}
