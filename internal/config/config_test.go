package config

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/phongnd2802/trelis/internal/chunker"
	"github.com/phongnd2802/trelis/internal/models/api"
	"github.com/phongnd2802/trelis/internal/secrets"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	// A key in the developer's shell must not reach a test that did not set
	// one; a test that needs a key sets it after this call.
	t.Setenv(secretKeyEnv, "")
	t.Setenv(tracingPublicKeyEnv, "")
	t.Setenv(tracingSecretKeyEnv, "")
	path := filepath.Join(t.TempDir(), "trelis.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// unsetLoggingEnv removes the logging variables a developer's shell might
// carry, so a test sees the defaults it expects.
func unsetLoggingEnv(t *testing.T) {
	t.Helper()
	t.Setenv(envName("env"), "")
	for _, key := range logKeys {
		t.Setenv(envName(key), "")
	}
}

const validYAML = `
server:
  addr: ":9090"
  shutdown_timeout: 5s
`

func TestLoadReadsYAML(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Addr != ":9090" {
		t.Errorf("Server.Addr = %q, want %q", cfg.Server.Addr, ":9090")
	}
	if cfg.Server.ShutdownTimeout != 5*time.Second {
		t.Errorf("Server.ShutdownTimeout = %v, want 5s", cfg.Server.ShutdownTimeout)
	}
}

func TestLoadEnvOverridesIndividualKeys(t *testing.T) {
	t.Setenv("TRELIS_SERVER_ADDR", "127.0.0.1:7000")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Addr != "127.0.0.1:7000" {
		t.Errorf("Server.Addr = %q, want the env value 127.0.0.1:7000", cfg.Server.Addr)
	}
	if cfg.Server.ShutdownTimeout != 5*time.Second {
		t.Errorf("Server.ShutdownTimeout = %v, want 5s from YAML", cfg.Server.ShutdownTimeout)
	}
}

func TestSwaggerIsOffByDefault(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.Swagger {
		t.Error("Server.Swagger = true, want false unless the config or the env turns it on")
	}
}

func TestSwaggerIsReadFromEnv(t *testing.T) {
	t.Setenv("TRELIS_SERVER_SWAGGER", "true")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Server.Swagger {
		t.Error("Server.Swagger = false, want the env value true")
	}
}

func TestLoadEnvOverridesKeyMissingFromYAML(t *testing.T) {
	t.Setenv("TRELIS_SERVER_SHUTDOWN_TIMEOUT", "30s")

	cfg, err := Load(writeConfig(t, "server:\n  addr: \":8080\"\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Server.ShutdownTimeout != 30*time.Second {
		t.Errorf("Server.ShutdownTimeout = %v, want 30s from env", cfg.Server.ShutdownTimeout)
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		env     map[string]string
		wantMsg string
	}{
		{"unknown key", validYAML + "  port: 1\n", nil, "port"},
		{"empty addr", "server:\n  addr: \"\"\n  shutdown_timeout: 5s\n", nil, "server.addr"},
		{"addr without port", "server:\n  addr: \"localhost\"\n  shutdown_timeout: 5s\n", nil, "server.addr"},
		{"zero shutdown timeout", "server:\n  addr: \":8080\"\n  shutdown_timeout: 0s\n", nil, "server.shutdown_timeout"},
		{"shutdown timeout without unit", "server:\n  addr: \":8080\"\n  shutdown_timeout: 5\n", nil, "server.shutdown_timeout"},
		{"bad env addr names the env var", validYAML, map[string]string{"TRELIS_SERVER_ADDR": "localhost"}, "TRELIS_SERVER_ADDR"},
		{"bad duration", "server:\n  addr: \":8080\"\n  shutdown_timeout: soon\n", nil, "shutdown_timeout"},
		{"bad env duration names the env var", validYAML, map[string]string{"TRELIS_SERVER_SHUTDOWN_TIMEOUT": "soon"}, "TRELIS_SERVER_SHUTDOWN_TIMEOUT"},
		{"malformed yaml", "server: [\n", nil, "trelis.yaml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load(writeConfig(t, tc.yaml))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestLoadMissingFileNamesThePath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.yaml")
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("Load(missing) err = %v, want it to name %s", err, path)
	}
}

const depsYAML = `
server:
  addr: ":8080"
  shutdown_timeout: 5s
postgres:
  host: db
  port: 5433
  dbname: trelis
  user: trelis
  password: from-yaml
neo4j:
  host: graph
  port: 7688
  user: neo4j
  password: graphpw
temporal:
  host: temporal
  port: 7234
  namespace: trelis
`

func TestLoadDependencies(t *testing.T) {
	t.Setenv("TRELIS_POSTGRES_PASSWORD", "s3cr/t @x")

	cfg, err := Load(writeConfig(t, depsYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got, want := cfg.Postgres.DSN(), "postgres://trelis:s3cr%2Ft%20%40x@db:5433/trelis?sslmode=disable"; got != want {
		t.Errorf("Postgres.DSN() = %q, want %q", got, want)
	}
	if got, want := cfg.Neo4j.URI(), "bolt://graph:7688"; got != want {
		t.Errorf("Neo4j.URI() = %q, want %q", got, want)
	}
	if cfg.Neo4j.User != "neo4j" || cfg.Neo4j.Password != "graphpw" {
		t.Errorf("Neo4j credentials = %q/%q, want neo4j/graphpw", cfg.Neo4j.User, cfg.Neo4j.Password)
	}
	if got, want := cfg.Temporal.HostPort(), "temporal:7234"; got != want {
		t.Errorf("Temporal.HostPort() = %q, want %q", got, want)
	}
	if cfg.Temporal.Namespace != "trelis" {
		t.Errorf("Temporal.Namespace = %q, want trelis", cfg.Temporal.Namespace)
	}
	if cfg.Temporal.TaskQueue != "trelis-ingest" {
		t.Errorf("Temporal.TaskQueue = %q, want trelis-ingest", cfg.Temporal.TaskQueue)
	}
	if cfg.Temporal.ModelTaskQueue != "trelis-models" {
		t.Errorf("Temporal.ModelTaskQueue = %q, want trelis-models", cfg.Temporal.ModelTaskQueue)
	}
	if cfg.Temporal.ModelActivitiesPerSecond != 5 {
		t.Errorf("Temporal.ModelActivitiesPerSecond = %v, want 5", cfg.Temporal.ModelActivitiesPerSecond)
	}
}

func TestTemporalModelQueueIsReadFromEnv(t *testing.T) {
	t.Setenv("TRELIS_TEMPORAL_MODEL_TASK_QUEUE", "models-test")
	t.Setenv("TRELIS_TEMPORAL_MODEL_ACTIVITIES_PER_SECOND", "2.5")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Temporal.ModelTaskQueue != "models-test" {
		t.Errorf("Temporal.ModelTaskQueue = %q, want the env value models-test", cfg.Temporal.ModelTaskQueue)
	}
	if cfg.Temporal.ModelActivitiesPerSecond != 2.5 {
		t.Errorf("Temporal.ModelActivitiesPerSecond = %v, want the env value 2.5", cfg.Temporal.ModelActivitiesPerSecond)
	}
}

func TestTemporalTaskQueueIsReadFromEnv(t *testing.T) {
	t.Setenv("TRELIS_TEMPORAL_TASK_QUEUE", "ingest-test")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Temporal.TaskQueue != "ingest-test" {
		t.Errorf("Temporal.TaskQueue = %q, want the env value ingest-test", cfg.Temporal.TaskQueue)
	}
}

func TestLoadDependencyDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got, want := cfg.Postgres.DSN(), "postgres://trelis@localhost:5432/trelis?sslmode=disable"; got != want {
		t.Errorf("default Postgres.DSN() = %q, want %q", got, want)
	}
	if got, want := cfg.Neo4j.URI(), "bolt://localhost:7687"; got != want {
		t.Errorf("default Neo4j.URI() = %q, want %q", got, want)
	}
	if got, want := cfg.Temporal.HostPort(), "localhost:7233"; got != want {
		t.Errorf("default Temporal.HostPort() = %q, want %q", got, want)
	}
	if cfg.Temporal.TaskQueue != "trelis-ingest" {
		t.Errorf("default Temporal.TaskQueue = %q, want trelis-ingest", cfg.Temporal.TaskQueue)
	}
	if cfg.Temporal.ModelTaskQueue != "trelis-models" {
		t.Errorf("default Temporal.ModelTaskQueue = %q, want trelis-models", cfg.Temporal.ModelTaskQueue)
	}
	if cfg.Temporal.ModelActivitiesPerSecond != 5 {
		t.Errorf("default Temporal.ModelActivitiesPerSecond = %v, want 5", cfg.Temporal.ModelActivitiesPerSecond)
	}
	if cfg.Storage.MaxFileSize() != 50<<20 {
		t.Errorf("default max file size = %d bytes, want 50 MB", cfg.Storage.MaxFileSize())
	}
	if s := cfg.Storage.S3; s.Bucket != "trelis" || s.Region != "us-east-1" || s.CreateBucket || s.Endpoint != "" {
		t.Errorf("default storage.s3 = %+v, want bucket trelis in us-east-1, not created on start, AWS endpoint", s)
	}
}

const modelsYAML = `
server:
  addr: ":8080"
  shutdown_timeout: 5s
models:
  chat:
    base_url: http://litellm:4000/v1
    model: gpt-4o-mini
    api_key: sk-chat
  extraction:
    protocol: openai-completions
    base_url: https://openrouter.ai/api/v1
    model: qwen/qwen3-32b
  judge:
    base_url: https://api.openai.com/v1
    model: gpt-4.1
  embedding:
    base_url: http://litellm:4000/v1
    model: text-embedding-3-small
    api_key: sk-embed
    batch_size: 16
  rerank:
    base_url: https://api.jina.ai/v1
    model: jina-reranker-v2-base-multilingual
    api_key: sk-rerank
`

func TestLoadModelRoles(t *testing.T) {
	t.Setenv("TRELIS_MODELS_JUDGE_API_KEY", "sk-judge")

	cfg, err := Load(writeConfig(t, modelsYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Models{
		Chat: ChatRole{Protocol: "openai-completions", Endpoint: Endpoint{
			BaseURL: "http://litellm:4000/v1", Model: "gpt-4o-mini", APIKey: "sk-chat"}},
		Extraction: ChatRole{Protocol: "openai-completions", Endpoint: Endpoint{
			BaseURL: "https://openrouter.ai/api/v1", Model: "qwen/qwen3-32b"}},
		Judge: ChatRole{Protocol: "openai-completions", Endpoint: Endpoint{
			BaseURL: "https://api.openai.com/v1", Model: "gpt-4.1", APIKey: "sk-judge"}},
		Embedding: EmbeddingRole{BatchSize: 16, Endpoint: Endpoint{
			BaseURL: "http://litellm:4000/v1", Model: "text-embedding-3-small", APIKey: "sk-embed"},
			Tokenizer: Tokenizer{Name: DefaultTokenizerName, Path: DefaultTokenizerPath, SHA256: DefaultTokenizerSHA256}},
		Rerank: RerankRole{Endpoint: Endpoint{
			BaseURL: "https://api.jina.ai/v1", Model: "jina-reranker-v2-base-multilingual", APIKey: "sk-rerank"}},
	}
	if cfg.Models != want {
		t.Errorf("Models = %+v,\nwant     %+v", cfg.Models, want)
	}
}

func TestLoadRerankRoleOnItsOwn(t *testing.T) {
	t.Setenv("TRELIS_MODELS_RERANK_BASE_URL", "http://localhost:4000/v1")
	t.Setenv("TRELIS_MODELS_RERANK_MODEL", "local-rerank")
	t.Setenv("TRELIS_MODELS_RERANK_API_KEY", "sk-local")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := RerankRole{Endpoint: Endpoint{
		BaseURL: "http://localhost:4000/v1", Model: "local-rerank", APIKey: "sk-local"}}
	if cfg.Models.Rerank != want {
		t.Errorf("Models.Rerank = %+v,\nwant          %+v", cfg.Models.Rerank, want)
	}
	// A provider for one role is not a provider for the others.
	if cfg.Models.Chat.Configured() || cfg.Models.Extraction.Configured() ||
		cfg.Models.Judge.Configured() || cfg.Models.Embedding.Configured() {
		t.Errorf("Models = %+v, want the other roles unconfigured", cfg.Models)
	}
}

func TestLoadEmbeddingRoleOnItsOwn(t *testing.T) {
	t.Setenv("TRELIS_MODELS_EMBEDDING_BASE_URL", "http://localhost:4000/v1")
	t.Setenv("TRELIS_MODELS_EMBEDDING_MODEL", "local-embed")
	t.Setenv("TRELIS_MODELS_EMBEDDING_API_KEY", "sk-local")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := EmbeddingRole{BatchSize: DefaultEmbeddingBatchSize, Endpoint: Endpoint{
		BaseURL: "http://localhost:4000/v1", Model: "local-embed", APIKey: "sk-local"},
		Tokenizer: Tokenizer{Name: DefaultTokenizerName, Path: DefaultTokenizerPath, SHA256: DefaultTokenizerSHA256}}
	if cfg.Models.Embedding != want {
		t.Errorf("Models.Embedding = %+v,\nwant             %+v", cfg.Models.Embedding, want)
	}
	// A provider for one role is not a provider for the others.
	if cfg.Models.Chat.Configured() || cfg.Models.Extraction.Configured() || cfg.Models.Judge.Configured() {
		t.Errorf("Models = %+v, want the chat roles unconfigured", cfg.Models)
	}
}

func TestLoadEmbeddingBatchSizeFromEnv(t *testing.T) {
	t.Setenv("TRELIS_MODELS_EMBEDDING_BATCH_SIZE", "8")

	cfg, err := Load(writeConfig(t, modelsYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.Models.Embedding.BatchSize; got != 8 {
		t.Errorf("Models.Embedding.BatchSize = %d, want the env value 8 over the 16 in YAML", got)
	}
}

func TestLoadModelRolesFromEnvOnly(t *testing.T) {
	t.Setenv("TRELIS_MODELS_CHAT_BASE_URL", "http://localhost:4000/v1")
	t.Setenv("TRELIS_MODELS_CHAT_MODEL", "local")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Models.Chat.Configured() || cfg.Models.Chat.Model != "local" {
		t.Errorf("Models.Chat = %+v, want the env values", cfg.Models.Chat)
	}
	if cfg.Models.Judge.Configured() {
		t.Errorf("Models.Judge = %+v, want unconfigured", cfg.Models.Judge)
	}
}

func TestLoadResponsesProtocolFromEnv(t *testing.T) {
	t.Setenv("TRELIS_MODELS_CHAT_BASE_URL", "http://localhost:4000/v1")
	t.Setenv("TRELIS_MODELS_CHAT_MODEL", "local")
	t.Setenv("TRELIS_MODELS_CHAT_PROTOCOL", "openai-responses")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Models.Chat.Protocol != api.APIOpenAIResponses {
		t.Errorf("Models.Chat.Protocol = %q, want %q", cfg.Models.Chat.Protocol, api.APIOpenAIResponses)
	}
}

// The rejection has to say which protocols this build does ship, or an
// operator cannot tell a typo from an unsupported provider.
func TestLoadRejectsUnknownProtocolNamingBoth(t *testing.T) {
	t.Setenv("TRELIS_MODELS_CHAT_PROTOCOL", "grpc")

	_, err := Load(writeConfig(t, modelsYAML))
	if err == nil {
		t.Fatal("Load succeeded, want an error")
	}
	for _, want := range []string{string(api.APIOpenAICompletions), string(api.APIOpenAIResponses)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

func TestLoadIgnoresAKeyWithoutAProvider(t *testing.T) {
	t.Setenv("TRELIS_MODELS_JUDGE_API_KEY", "sk-left-over")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Models.Judge.Configured() {
		t.Errorf("Models.Judge = %+v, want unconfigured with only a key", cfg.Models.Judge)
	}
}

func TestLoadRejectsInvalidModelRoles(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantMsg string
	}{
		{"model without base url", map[string]string{"TRELIS_MODELS_CHAT_BASE_URL": " "}, "models.chat.base_url"},
		{"base url without model", map[string]string{"TRELIS_MODELS_JUDGE_MODEL": " "}, "models.judge.model"},
		{"base url not http", map[string]string{"TRELIS_MODELS_EXTRACTION_BASE_URL": "litellm:4000"}, "models.extraction.base_url"},
		{"unknown protocol", map[string]string{"TRELIS_MODELS_CHAT_PROTOCOL": "grpc"}, "models.chat.protocol"},
		{"embedding model without base url", map[string]string{"TRELIS_MODELS_EMBEDDING_BASE_URL": " "}, "models.embedding.base_url"},
		{"embedding batch size zero", map[string]string{"TRELIS_MODELS_EMBEDDING_BATCH_SIZE": "0"}, "models.embedding.batch_size"},
		{"embedding batch size negative", map[string]string{"TRELIS_MODELS_EMBEDDING_BATCH_SIZE": "-4"}, "models.embedding.batch_size"},
		{"rerank model without base url", map[string]string{"TRELIS_MODELS_RERANK_BASE_URL": " "}, "models.rerank.base_url"},
		{"rerank base url without model", map[string]string{"TRELIS_MODELS_RERANK_MODEL": " "}, "models.rerank.model"},
		{"rerank base url not http", map[string]string{"TRELIS_MODELS_RERANK_BASE_URL": "jina.ai"}, "models.rerank.base_url"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load(writeConfig(t, modelsYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestLoadRejectsInvalidDependencies(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantMsg string
	}{
		{"empty postgres host", map[string]string{"TRELIS_POSTGRES_HOST": " "}, "postgres.host"},
		{"postgres port zero", map[string]string{"TRELIS_POSTGRES_PORT": "0"}, "postgres.port"},
		{"postgres port too big", map[string]string{"TRELIS_POSTGRES_PORT": "70000"}, "postgres.port"},
		{"postgres port not a number", map[string]string{"TRELIS_POSTGRES_PORT": "abc"}, "postgres.port"},
		{"empty postgres dbname", map[string]string{"TRELIS_POSTGRES_DBNAME": " "}, "postgres.dbname"},
		{"empty postgres user", map[string]string{"TRELIS_POSTGRES_USER": " "}, "postgres.user"},
		{"bad sslmode", map[string]string{"TRELIS_POSTGRES_SSLMODE": "maybe"}, "postgres.sslmode"},
		{"empty neo4j host", map[string]string{"TRELIS_NEO4J_HOST": " "}, "neo4j.host"},
		{"neo4j port too big", map[string]string{"TRELIS_NEO4J_PORT": "99999"}, "neo4j.port"},
		{"empty temporal host", map[string]string{"TRELIS_TEMPORAL_HOST": " "}, "temporal.host"},
		{"temporal port zero", map[string]string{"TRELIS_TEMPORAL_PORT": "0"}, "temporal.port"},
		{"empty temporal namespace", map[string]string{"TRELIS_TEMPORAL_NAMESPACE": " "}, "temporal.namespace"},
		{"empty temporal task queue", map[string]string{"TRELIS_TEMPORAL_TASK_QUEUE": " "}, "temporal.task_queue"},
		{"empty temporal model task queue", map[string]string{"TRELIS_TEMPORAL_MODEL_TASK_QUEUE": " "}, "temporal.model_task_queue"},
		{"model task queue same as ingest queue", map[string]string{"TRELIS_TEMPORAL_MODEL_TASK_QUEUE": " trelis-ingest "}, "temporal.model_task_queue"},
		{"model activities per second zero", map[string]string{"TRELIS_TEMPORAL_MODEL_ACTIVITIES_PER_SECOND": "0"}, "temporal.model_activities_per_second"},
		{"model activities per second negative", map[string]string{"TRELIS_TEMPORAL_MODEL_ACTIVITIES_PER_SECOND": "-1"}, "temporal.model_activities_per_second"},
		{"empty bucket", map[string]string{"TRELIS_STORAGE_S3_BUCKET": " "}, "storage.s3.bucket"},
		{"empty region", map[string]string{"TRELIS_STORAGE_S3_REGION": " "}, "storage.s3.region"},
		{"endpoint not a URL", map[string]string{"TRELIS_STORAGE_S3_ENDPOINT": "localhost:9000"}, "storage.s3.endpoint"},
		{"access key without secret", map[string]string{"TRELIS_STORAGE_S3_ACCESS_KEY_ID": "trelis"}, "storage.s3.secret_access_key"},
		{"storage max size zero", map[string]string{"TRELIS_STORAGE_MAX_FILE_SIZE_MB": "0"}, "storage.max_file_size_mb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load(writeConfig(t, depsYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestS3StorageIsReadFromEnv(t *testing.T) {
	for k, v := range map[string]string{
		"TRELIS_STORAGE_S3_ENDPOINT":          "http://silo:9000",
		"TRELIS_STORAGE_S3_BUCKET":            "docs",
		"TRELIS_STORAGE_S3_ACCESS_KEY_ID":     "trelis",
		"TRELIS_STORAGE_S3_SECRET_ACCESS_KEY": "s3cr3t-dev",
		"TRELIS_STORAGE_S3_FORCE_PATH_STYLE":  "true",
		"TRELIS_STORAGE_S3_CREATE_BUCKET":     "true",
	} {
		t.Setenv(k, v)
	}
	cfg, err := Load(writeConfig(t, depsYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := S3{Endpoint: "http://silo:9000", Region: "us-east-1", Bucket: "docs", AccessKeyID: "trelis", SecretAccessKey: "s3cr3t-dev", ForcePathStyle: true, CreateBucket: true}
	if cfg.Storage.S3 != want {
		t.Errorf("storage.s3 = %+v, want %+v", cfg.Storage.S3, want)
	}
}

func TestLogDefaultsFollowEnv(t *testing.T) {
	devFile := LogFile{Enabled: true, Path: "logs/trelis.log", MaxSizeMB: 100, MaxBackups: 7, MaxAgeDays: 28, Compress: true}
	prodFile := LogFile{Enabled: true, Path: "/var/log/trelis/trelis.log", MaxSizeMB: 100, MaxBackups: 7, MaxAgeDays: 28, Compress: true}
	cases := []struct {
		name string
		env  string
		want Log
	}{
		{"development", EnvDevelopment, Log{Level: "debug", Format: "console", AddSource: true, File: devFile}},
		{"production", EnvProduction, Log{Level: "info", Format: "json", AddSource: false, File: prodFile}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			unsetLoggingEnv(t)
			t.Setenv("TRELIS_ENV", tc.env)

			cfg, err := Load(writeConfig(t, validYAML))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Log != tc.want {
				t.Errorf("Log = %+v,\nwant   %+v", cfg.Log, tc.want)
			}
		})
	}
}

func TestExplicitLogKeysWinOverEnvDefaults(t *testing.T) {
	unsetLoggingEnv(t)
	t.Setenv("TRELIS_ENV", EnvProduction)
	t.Setenv("TRELIS_LOG_FORMAT", "console")
	t.Setenv("TRELIS_LOG_FILE_ENABLED", "false")

	cfg, err := Load(writeConfig(t, validYAML+`
log:
  level: debug
  add_source: true
  file:
    compress: false
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Log.Level != "debug" {
		t.Errorf("Log.Level = %q, want the YAML debug over the production default", cfg.Log.Level)
	}
	if cfg.Log.Format != "console" {
		t.Errorf("Log.Format = %q, want the env console over the production default", cfg.Log.Format)
	}
	if !cfg.Log.AddSource {
		t.Error("Log.AddSource = false, want the YAML true")
	}
	if cfg.Log.File.Enabled {
		t.Error("Log.File.Enabled = true, want the env false")
	}
	if cfg.Log.File.Compress {
		t.Error("Log.File.Compress = true, want the YAML false")
	}
}

func TestLogFileCanBeDisabledInDevelopment(t *testing.T) {
	unsetLoggingEnv(t)

	cfg, err := Load(writeConfig(t, validYAML+"log:\n  file:\n    enabled: false\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Log.File.Enabled {
		t.Error("Log.File.Enabled = true, want the explicit false to beat the development default")
	}
}

func TestLoadRejectsInvalidLogging(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		env     map[string]string
		wantMsg string
	}{
		{"unknown env", validYAML, map[string]string{"TRELIS_ENV": "staging"}, "env"},
		{"unknown level", validYAML + "log:\n  level: trace\n", nil, "log.level"},
		{"unknown level from env", validYAML, map[string]string{"TRELIS_LOG_LEVEL": "trace"}, "TRELIS_LOG_LEVEL"},
		{"unknown format", validYAML + "log:\n  format: xml\n", nil, "log.format"},
		{"unknown format from env", validYAML, map[string]string{"TRELIS_LOG_FORMAT": "xml"}, "TRELIS_LOG_FORMAT"},
		{"zero max size", validYAML + "log:\n  file:\n    max_size_mb: 0\n", nil, "log.file.max_size_mb"},
		{"negative backups", validYAML + "log:\n  file:\n    max_backups: -1\n", nil, "log.file.max_backups"},
		{"negative max age", validYAML + "log:\n  file:\n    max_age_days: -1\n", nil, "log.file.max_age_days"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			unsetLoggingEnv(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load(writeConfig(t, tc.yaml))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestConfigErrorNamesAnEnvOverrideOnce(t *testing.T) {
	unsetLoggingEnv(t)
	t.Setenv("TRELIS_LOG_LEVEL", "trace")

	_, err := Load(writeConfig(t, validYAML))
	if err == nil {
		t.Fatal("Load succeeded, want an error")
	}
	if n := strings.Count(err.Error(), "TRELIS_LOG_LEVEL"); n != 1 {
		t.Errorf("error names TRELIS_LOG_LEVEL %d times, want once: %v", n, err)
	}
}

func TestChunkingDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Chunking{
		Strategy:        chunker.StrategyAuto,
		ChunkSize:       chunker.DefaultChunkSize,
		ChunkOverlap:    chunker.DefaultChunkOverlap,
		MergePeers:      true,
		MinChunkSize:    chunker.DefaultMinChunkSize,
		ParentChild:     false,
		ParentChunkSize: chunker.DefaultParentChunkSize,
	}
	if cfg.Chunking != want {
		t.Errorf("Chunking = %+v, want %+v", cfg.Chunking, want)
	}
	// Off means no Parent Chunk size reaches the chunker, so it returns one
	// Parent Chunk per Chunk and the service stores only the Chunks.
	if got := cfg.Chunking.SplitterConfig().ParentChunkSize; got != 0 {
		t.Errorf("SplitterConfig().ParentChunkSize = %d with parent-child off, want 0", got)
	}
	splitter := cfg.Chunking.SplitterConfig()
	if !splitter.MergePeers || splitter.MinChunkSize != chunker.DefaultMinChunkSize {
		t.Errorf("SplitterConfig() merge settings = %+v, want them passed through", splitter)
	}
}

func TestChunkingIsReadFromEnv(t *testing.T) {
	for key, value := range map[string]string{
		"TRELIS_CHUNKING_STRATEGY":          chunker.StrategyRecursive,
		"TRELIS_CHUNKING_CHUNK_SIZE":        "300",
		"TRELIS_CHUNKING_CHUNK_OVERLAP":     "20",
		"TRELIS_CHUNKING_MERGE_PEERS":       "false",
		"TRELIS_CHUNKING_MIN_CHUNK_SIZE":    "64",
		"TRELIS_CHUNKING_PARENT_CHILD":      "true",
		"TRELIS_CHUNKING_PARENT_CHUNK_SIZE": "900",
	} {
		t.Setenv(key, value)
	}

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Chunking{
		Strategy:        chunker.StrategyRecursive,
		ChunkSize:       300,
		ChunkOverlap:    20,
		MergePeers:      false,
		MinChunkSize:    64,
		ParentChild:     true,
		ParentChunkSize: 900,
	}
	if cfg.Chunking != want {
		t.Errorf("Chunking = %+v, want the env values %+v", cfg.Chunking, want)
	}
	splitter := cfg.Chunking.SplitterConfig()
	if splitter.Strategy != chunker.StrategyRecursive || splitter.ChunkSize != 300 ||
		splitter.ChunkOverlap != 20 || splitter.MergePeers || splitter.MinChunkSize != 64 ||
		splitter.ParentChunkSize != 900 {
		t.Errorf("SplitterConfig() = %+v, want the env values", splitter)
	}
}

func TestChunkingIsReadFromYAML(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML+`
chunking:
  strategy: recursive
  chunk_size: 256
  chunk_overlap: 32
  merge_peers: false
  min_chunk_size: 64
  parent_child: true
  parent_chunk_size: 1024
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Chunking{
		Strategy:        chunker.StrategyRecursive,
		ChunkSize:       256,
		ChunkOverlap:    32,
		MergePeers:      false,
		MinChunkSize:    64,
		ParentChild:     true,
		ParentChunkSize: 1024,
	}
	if cfg.Chunking != want {
		t.Errorf("Chunking = %+v, want %+v", cfg.Chunking, want)
	}
}

func TestLoadRejectsInvalidChunking(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantMsg string
	}{
		{"unknown strategy", map[string]string{"TRELIS_CHUNKING_STRATEGY": "heading"}, "chunking.strategy"},
		{"zero chunk size", map[string]string{"TRELIS_CHUNKING_CHUNK_SIZE": "0"}, "chunking.chunk_size"},
		{"negative chunk size", map[string]string{"TRELIS_CHUNKING_CHUNK_SIZE": "-8"}, "chunking.chunk_size"},
		{"negative overlap", map[string]string{"TRELIS_CHUNKING_CHUNK_OVERLAP": "-1"}, "chunking.chunk_overlap"},
		{"overlap equals chunk size", map[string]string{
			"TRELIS_CHUNKING_CHUNK_SIZE": "300", "TRELIS_CHUNKING_CHUNK_OVERLAP": "300"}, "chunking.chunk_overlap"},
		{"zero minimum with merge peers on", map[string]string{"TRELIS_CHUNKING_MIN_CHUNK_SIZE": "0"}, "chunking.min_chunk_size"},
		{"minimum at the chunk size", map[string]string{
			"TRELIS_CHUNKING_CHUNK_SIZE": "300", "TRELIS_CHUNKING_MIN_CHUNK_SIZE": "300"}, "chunking.min_chunk_size"},
		{"negative minimum with merge peers off", map[string]string{
			"TRELIS_CHUNKING_MERGE_PEERS": "false", "TRELIS_CHUNKING_MIN_CHUNK_SIZE": "-1"}, "chunking.min_chunk_size"},
		{"Parent Chunk size below twice the Chunk size", map[string]string{
			"TRELIS_CHUNKING_PARENT_CHILD": "true", "TRELIS_CHUNKING_PARENT_CHUNK_SIZE": "1000"}, "chunking.parent_chunk_size"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load(writeConfig(t, validYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestAParentChunkSizeIsIgnoredWhenParentChildIsOff(t *testing.T) {
	t.Setenv("TRELIS_CHUNKING_PARENT_CHUNK_SIZE", "100")

	if _, err := Load(writeConfig(t, validYAML)); err != nil {
		t.Errorf("Load = %v, want a small Parent Chunk size accepted while parent-child is off", err)
	}
}

func TestAMinChunkSizeAtTheChunkSizeIsIgnoredWhenMergePeersIsOff(t *testing.T) {
	t.Setenv("TRELIS_CHUNKING_MERGE_PEERS", "false")
	t.Setenv("TRELIS_CHUNKING_MIN_CHUNK_SIZE", "10000")

	if _, err := Load(writeConfig(t, validYAML)); err != nil {
		t.Errorf("Load = %v, want a minimum over the Chunk size accepted while merge_peers is off", err)
	}
}

func TestFiguresDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Figures{Enabled: true, MinSidePx: 64, MinBytes: 2048, MaxPerDocument: 200}
	if cfg.Figures != want {
		t.Errorf("Figures = %+v, want %+v", cfg.Figures, want)
	}
}

func TestFiguresIsReadFromEnv(t *testing.T) {
	for key, value := range map[string]string{
		"TRELIS_FIGURES_ENABLED":          "false",
		"TRELIS_FIGURES_MIN_SIDE_PX":      "32",
		"TRELIS_FIGURES_MIN_BYTES":        "1024",
		"TRELIS_FIGURES_MAX_PER_DOCUMENT": "10",
	} {
		t.Setenv(key, value)
	}

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Figures{Enabled: false, MinSidePx: 32, MinBytes: 1024, MaxPerDocument: 10}
	if cfg.Figures != want {
		t.Errorf("Figures = %+v, want the env values %+v", cfg.Figures, want)
	}
}

func TestFiguresIsReadFromYAML(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML+`
figures:
  enabled: false
  min_side_px: 16
  min_bytes: 512
  max_per_document: 5
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Figures{Enabled: false, MinSidePx: 16, MinBytes: 512, MaxPerDocument: 5}
	if cfg.Figures != want {
		t.Errorf("Figures = %+v, want %+v", cfg.Figures, want)
	}
}

func TestLoadRejectsInvalidFigures(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantMsg string
	}{
		{"negative min side", map[string]string{"TRELIS_FIGURES_MIN_SIDE_PX": "-1"}, "figures.min_side_px"},
		{"negative min bytes", map[string]string{"TRELIS_FIGURES_MIN_BYTES": "-1"}, "figures.min_bytes"},
		{"negative max", map[string]string{"TRELIS_FIGURES_MAX_PER_DOCUMENT": "-1"}, "figures.max_per_document"},
		{"zero max while enabled", map[string]string{"TRELIS_FIGURES_MAX_PER_DOCUMENT": "0"}, "figures.max_per_document"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load(writeConfig(t, validYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestAZeroFigureLimitIsAcceptedWhileFiguresAreOff(t *testing.T) {
	t.Setenv("TRELIS_FIGURES_ENABLED", "false")
	t.Setenv("TRELIS_FIGURES_MAX_PER_DOCUMENT", "0")

	if _, err := Load(writeConfig(t, validYAML)); err != nil {
		t.Errorf("Load = %v, want figures.max_per_document 0 accepted while figures are off", err)
	}
}

func TestReconcilerIntervalDefaultsToOneMinute(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Reconciler.Interval != time.Minute {
		t.Errorf("Reconciler.Interval = %v, want 1m", cfg.Reconciler.Interval)
	}
}

func TestReconcilerIntervalIsReadFromEnv(t *testing.T) {
	t.Setenv("TRELIS_RECONCILER_INTERVAL", "15s")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Reconciler.Interval != 15*time.Second {
		t.Errorf("Reconciler.Interval = %v, want the env value 15s", cfg.Reconciler.Interval)
	}
}

func TestLoadRejectsNonPositiveReconcilerInterval(t *testing.T) {
	for _, value := range []string{"0s", "-1s"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("TRELIS_RECONCILER_INTERVAL", value)

			_, err := Load(writeConfig(t, validYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), "reconciler.interval") {
				t.Errorf("error %q does not mention reconciler.interval", err)
			}
		})
	}
}

func TestConversationDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Conversation{HistoryMaxTurns: 50, HistoryBudget: 6000}
	if cfg.Conversation != want {
		t.Errorf("Conversation = %+v, want %+v", cfg.Conversation, want)
	}
}

func TestConversationSettingsAreReadFromEnv(t *testing.T) {
	t.Setenv("TRELIS_CONVERSATION_HISTORY_MAX_TURNS", "7")
	t.Setenv("TRELIS_CONVERSATION_HISTORY_BUDGET", "2500")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Conversation{HistoryMaxTurns: 7, HistoryBudget: 2500}
	if cfg.Conversation != want {
		t.Errorf("Conversation = %+v, want the env values %+v", cfg.Conversation, want)
	}
}

func TestLoadRejectsInvalidConversationSettings(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantMsg string
	}{
		{"zero max turns", map[string]string{"TRELIS_CONVERSATION_HISTORY_MAX_TURNS": "0"}, "conversation.history_max_turns"},
		{"too many max turns", map[string]string{"TRELIS_CONVERSATION_HISTORY_MAX_TURNS": "201"}, "conversation.history_max_turns"},
		{"budget below minimum", map[string]string{"TRELIS_CONVERSATION_HISTORY_BUDGET": "999"}, "conversation.history_budget"},
		{"budget above maximum", map[string]string{"TRELIS_CONVERSATION_HISTORY_BUDGET": "100001"}, "conversation.history_budget"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load(writeConfig(t, validYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestAgentMaxStepsDefaultsToEight(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.MaxSteps != 8 {
		t.Errorf("Agent.MaxSteps = %d, want 8", cfg.Agent.MaxSteps)
	}
}

func TestAgentMaxStepsIsReadFromEnv(t *testing.T) {
	t.Setenv("TRELIS_AGENT_MAX_STEPS", "3")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Agent.MaxSteps != 3 {
		t.Errorf("Agent.MaxSteps = %d, want the env value 3", cfg.Agent.MaxSteps)
	}
}

func TestLoadRejectsInvalidAgentMaxSteps(t *testing.T) {
	for _, value := range []string{"0", "21", "-1", "many"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("TRELIS_AGENT_MAX_STEPS", value)

			_, err := Load(writeConfig(t, validYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), "agent.max_steps") {
				t.Errorf("error %q does not mention agent.max_steps", err)
			}
		})
	}
}

func TestMCPDefaultsToNoServersAndATwoMinuteApprovalTimeout(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.MCP.Servers) != 0 {
		t.Errorf("MCP.Servers = %+v, want no servers", cfg.MCP.Servers)
	}
	if cfg.MCP.ApprovalTimeout != 2*time.Minute {
		t.Errorf("MCP.ApprovalTimeout = %v, want 2m", cfg.MCP.ApprovalTimeout)
	}
}

func TestMCPBlockLoadsFromYAML(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML+`
mcp:
  approval_timeout: 45s
  servers:
    - name: fetch
      transport: stdio
      command: uvx
      args: [mcp-server-fetch]
      tools: [fetch]
    - name: docs
      transport: http
      url: http://docs-mcp:8000/mcp
      tools: [search]
      timeout: 5s
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.MCP.ApprovalTimeout != 45*time.Second {
		t.Errorf("MCP.ApprovalTimeout = %v, want the 45s from YAML", cfg.MCP.ApprovalTimeout)
	}
	if len(cfg.MCP.Servers) != 2 {
		t.Fatalf("MCP.Servers = %+v, want two servers", cfg.MCP.Servers)
	}
	fetch := cfg.MCP.Servers[0]
	if fetch.Name != "fetch" || fetch.Transport != MCPTransportStdio || fetch.Command != "uvx" ||
		len(fetch.Args) != 1 || fetch.Args[0] != "mcp-server-fetch" ||
		len(fetch.Tools) != 1 || fetch.Tools[0] != "fetch" {
		t.Errorf("fetch server = %+v, want the stdio entry from YAML", fetch)
	}
	if got := fetch.TimeoutOrDefault(); got != DefaultMCPTimeout {
		t.Errorf("fetch timeout = %v, want the %v default", got, DefaultMCPTimeout)
	}
	docs := cfg.MCP.Servers[1]
	if docs.Name != "docs" || docs.Transport != MCPTransportHTTP ||
		docs.URL != "http://docs-mcp:8000/mcp" || docs.TimeoutOrDefault() != 5*time.Second {
		t.Errorf("docs server = %+v, want the http entry from YAML", docs)
	}
}

func TestLoadRejectsInvalidMCPConfig(t *testing.T) {
	block := func(server string) string {
		return validYAML + "mcp:\n  servers:\n" + server
	}
	cases := []struct {
		name    string
		yaml    string
		wantMsg string
	}{
		{
			name: "missing name",
			yaml: block(`    - transport: stdio
      command: uvx
      tools: [fetch]
`),
			wantMsg: "mcp.servers[0].name",
		},
		{
			name: "invalid name",
			yaml: block(`    - name: "bad name"
      transport: stdio
      command: uvx
      tools: [fetch]
`),
			wantMsg: "mcp.servers[0].name",
		},
		{
			name: "server name contains a double underscore",
			yaml: block(`    - name: "a__b"
      transport: stdio
      command: uvx
      tools: [c]
`),
			wantMsg: "mcp.servers[0].name",
		},
		{
			name: "duplicate name",
			yaml: block(`    - name: fetch
      transport: stdio
      command: uvx
      tools: [fetch]
    - name: fetch
      transport: http
      url: http://docs-mcp:8000/mcp
      tools: [search]
`),
			wantMsg: "mcp.servers[1].name",
		},
		{
			name: "unknown transport",
			yaml: block(`    - name: fetch
      transport: grpc
      command: uvx
      tools: [fetch]
`),
			wantMsg: "mcp.servers[0].transport",
		},
		{
			name: "stdio without command",
			yaml: block(`    - name: fetch
      transport: stdio
      tools: [fetch]
`),
			wantMsg: "mcp.servers[0].command",
		},
		{
			name: "stdio with url",
			yaml: block(`    - name: fetch
      transport: stdio
      command: uvx
      url: http://docs-mcp:8000/mcp
      tools: [fetch]
`),
			wantMsg: "mcp.servers[0].url",
		},
		{
			name: "http without url",
			yaml: block(`    - name: docs
      transport: http
      tools: [search]
`),
			wantMsg: "mcp.servers[0].url",
		},
		{
			name: "http with relative url",
			yaml: block(`    - name: docs
      transport: http
      url: /mcp
      tools: [search]
`),
			wantMsg: "mcp.servers[0].url",
		},
		{
			name: "http with command",
			yaml: block(`    - name: docs
      transport: http
      url: http://docs-mcp:8000/mcp
      command: uvx
      tools: [search]
`),
			wantMsg: "mcp.servers[0].command",
		},
		{
			name: "http with args",
			yaml: block(`    - name: docs
      transport: http
      url: http://docs-mcp:8000/mcp
      args: [mcp-server-fetch]
      tools: [search]
`),
			wantMsg: "mcp.servers[0].args",
		},
		{
			name: "no tools",
			yaml: block(`    - name: fetch
      transport: stdio
      command: uvx
      tools: []
`),
			wantMsg: "mcp.servers[0].tools",
		},
		{
			name: "duplicate tool",
			yaml: block(`    - name: fetch
      transport: stdio
      command: uvx
      tools: [fetch, fetch]
`),
			wantMsg: "mcp.servers[0].tools[1]",
		},
		{
			name: "invalid tool name",
			yaml: block(`    - name: fetch
      transport: stdio
      command: uvx
      tools: ["bad tool"]
`),
			wantMsg: "mcp.servers[0].tools[0]",
		},
		{
			name: "tool name contains a double underscore",
			yaml: block(`    - name: fetch
      transport: stdio
      command: uvx
      tools: ["b__c"]
`),
			wantMsg: "mcp.servers[0].tools[0]",
		},
		{
			name: "agent-facing name too long",
			yaml: block(`    - name: server
      transport: stdio
      command: uvx
      tools: [a-very-long-tool-name-that-pushes-the-joined-name-over-the-limit]
`),
			wantMsg: "mcp.servers[0].tools[0]",
		},
		{
			name: "zero timeout",
			yaml: block(`    - name: fetch
      transport: stdio
      command: uvx
      tools: [fetch]
      timeout: 0s
`),
			wantMsg: "mcp.servers[0].timeout",
		},
		{
			name: "negative timeout",
			yaml: block(`    - name: fetch
      transport: stdio
      command: uvx
      tools: [fetch]
      timeout: -1s
`),
			wantMsg: "mcp.servers[0].timeout",
		},
		{
			name:    "zero approval timeout",
			yaml:    validYAML + "mcp:\n  approval_timeout: 0s\n",
			wantMsg: "mcp.approval_timeout",
		},
		{
			name:    "negative approval timeout",
			yaml:    validYAML + "mcp:\n  approval_timeout: -1s\n",
			wantMsg: "mcp.approval_timeout",
		},
		{
			name:    "approval timeout at the answer generation bound",
			yaml:    validYAML + "mcp:\n  approval_timeout: 5m\n",
			wantMsg: "mcp.approval_timeout",
		},
		{
			name:    "approval timeout over the answer generation bound",
			yaml:    validYAML + "mcp:\n  approval_timeout: 6m\n",
			wantMsg: "mcp.approval_timeout",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.yaml))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestValidateMCPServerUsesTheConfigRules(t *testing.T) {
	timeout := 5 * time.Second
	valid := MCPServer{
		Name: "docs", Transport: MCPTransportHTTP,
		URL: "http://docs-mcp:8000/mcp", Tools: []string{"search"}, Timeout: &timeout,
	}
	if errs := ValidateMCPServer(valid, "server"); len(errs) != 0 {
		t.Fatalf("ValidateMCPServer(valid) = %v, want no errors", errs)
	}

	cases := []struct {
		name   string
		server MCPServer
		key    string
		want   string
	}{
		{"missing name", MCPServer{Transport: MCPTransportHTTP, URL: "http://mcp", Tools: []string{"a"}},
			"server", "server.name is required"},
		{"invalid name", MCPServer{Name: "bad name", Transport: MCPTransportHTTP, URL: "http://mcp", Tools: []string{"a"}},
			"server", "server.name"},
		{"double underscore in name", MCPServer{Name: "a__b", Transport: MCPTransportHTTP, URL: "http://mcp", Tools: []string{"a"}},
			"server", "server.name"},
		{"missing url", MCPServer{Name: "docs", Transport: MCPTransportHTTP, Tools: []string{"a"}},
			"server", "server.url is required"},
		{"relative url", MCPServer{Name: "docs", Transport: MCPTransportHTTP, URL: "/mcp", Tools: []string{"a"}},
			"server", "server.url"},
		{"no tools", MCPServer{Name: "docs", Transport: MCPTransportHTTP, URL: "http://mcp"},
			"server", "server.tools must list at least one tool"},
		{"duplicate tool", MCPServer{Name: "docs", Transport: MCPTransportHTTP, URL: "http://mcp", Tools: []string{"a", "a"}},
			"server", "server.tools[1]"},
		{"invalid tool", MCPServer{Name: "docs", Transport: MCPTransportHTTP, URL: "http://mcp", Tools: []string{"bad tool"}},
			"server", "server.tools[0]"},
		{"agent-facing name too long", MCPServer{Name: "server", Transport: MCPTransportHTTP, URL: "http://mcp",
			Tools: []string{"a-very-long-tool-name-that-pushes-the-joined-name-over-the-limit"}},
			"server", "server.tools[0]"},
		{"zero timeout", MCPServer{Name: "docs", Transport: MCPTransportHTTP, URL: "http://mcp",
			Tools: []string{"a"}, Timeout: new(time.Duration)},
			"server", "server.timeout must be greater than 0"},
		{"a key other than the config position", MCPServer{Name: "docs", Transport: MCPTransportHTTP, Tools: []string{"a"}},
			"mcp server \"docs\"", `mcp server "docs".url is required`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := ValidateMCPServer(tc.server, tc.key)
			if len(errs) == 0 {
				t.Fatal("ValidateMCPServer = no errors, want one")
			}
			if !strings.Contains(errs[0].Error(), tc.want) {
				t.Errorf("error %q does not mention %q", errs[0], tc.want)
			}
		})
	}
}

func TestValidateMCPHTTPConnectChecksOnlyTheEndpoint(t *testing.T) {
	valid := 5 * time.Second
	if errs := ValidateMCPHTTPConnect("http://docs-mcp:8000/mcp", &valid); len(errs) != 0 {
		t.Fatalf("ValidateMCPHTTPConnect(valid) = %v, want no errors", errs)
	}
	if errs := ValidateMCPHTTPConnect("https://docs-mcp/mcp", nil); len(errs) != 0 {
		t.Fatalf("ValidateMCPHTTPConnect(no timeout) = %v, want the default", errs)
	}

	cases := []struct {
		name    string
		url     string
		timeout *time.Duration
		want    string
	}{
		{"missing url", "", nil, "url is required"},
		{"bad scheme", "ftp://docs-mcp/mcp", nil, "must be an absolute http(s) URL"},
		{"relative url", "/mcp", nil, "must be an absolute http(s) URL"},
		{"zero timeout", "http://docs-mcp/mcp", new(time.Duration), "timeout must be greater than 0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := ValidateMCPHTTPConnect(tc.url, tc.timeout)
			if len(errs) == 0 {
				t.Fatal("ValidateMCPHTTPConnect = no errors, want one")
			}
			if !strings.Contains(errs[0].Error(), tc.want) {
				t.Errorf("error %q does not mention %q", errs[0], tc.want)
			}
		})
	}
}

func TestDoclingDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Docling{
		BaseURL:         "http://localhost:5001",
		OCREngine:       "easyocr",
		OCRLang:         []string{"en", "vi"},
		MinCharsPerPage: 50,
		Timeout:         30 * time.Minute,
		PollInterval:    2 * time.Second,
	}
	if !slices.Equal(cfg.Parsing.Docling.OCRLang, want.OCRLang) {
		t.Errorf("Docling.OCRLang = %v, want %v", cfg.Parsing.Docling.OCRLang, want.OCRLang)
	}
	got := cfg.Parsing.Docling
	if got.BaseURL != want.BaseURL || got.OCREngine != want.OCREngine ||
		got.MinCharsPerPage != want.MinCharsPerPage || got.Timeout != want.Timeout ||
		got.PollInterval != want.PollInterval {
		t.Errorf("Docling = %+v, want %+v with ocr_lang %v", got, want, want.OCRLang)
	}
	if !cfg.Parsing.Docling.Enabled() {
		t.Error("Docling.Enabled() = false, want the default base URL to enable the fallback")
	}
}

func TestDoclingIsReadFromEnv(t *testing.T) {
	for key, value := range map[string]string{
		"TRELIS_PARSING_DOCLING_BASE_URL":           "http://docling:5001",
		"TRELIS_PARSING_DOCLING_OCR_ENGINE":         "tesseract",
		"TRELIS_PARSING_DOCLING_OCR_LANG":           "en,vi,fr",
		"TRELIS_PARSING_DOCLING_MIN_CHARS_PER_PAGE": "12",
		"TRELIS_PARSING_DOCLING_TIMEOUT":            "45m",
		"TRELIS_PARSING_DOCLING_POLL_INTERVAL":      "500ms",
	} {
		t.Setenv(key, value)
	}

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	docling := cfg.Parsing.Docling
	if docling.BaseURL != "http://docling:5001" || docling.OCREngine != "tesseract" ||
		docling.MinCharsPerPage != 12 || docling.Timeout != 45*time.Minute ||
		docling.PollInterval != 500*time.Millisecond {
		t.Errorf("Docling = %+v, want the env values", docling)
	}
	if want := []string{"en", "vi", "fr"}; !slices.Equal(docling.OCRLang, want) {
		t.Errorf("Docling.OCRLang = %v, want the env list %v", docling.OCRLang, want)
	}
}

func TestAnEmptyDoclingBaseURLDisablesTheFallback(t *testing.T) {
	t.Setenv("TRELIS_PARSING_DOCLING_BASE_URL", "")

	cfg, err := Load(writeConfig(t, validYAML))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Parsing.Docling.Enabled() {
		t.Error("Docling.Enabled() = true with an empty base_url, want it disabled")
	}
	// The other keys keep their values; disabling is one empty URL.
	if cfg.Parsing.Docling.OCREngine == "" || len(cfg.Parsing.Docling.OCRLang) == 0 {
		t.Errorf("Docling = %+v, want the other settings kept while disabled", cfg.Parsing.Docling)
	}
}

func TestDoclingIsReadFromYAML(t *testing.T) {
	cfg, err := Load(writeConfig(t, validYAML+`
parsing:
  docling:
    base_url: http://docling:5001
    ocr_engine: tesseract
    ocr_lang: [vi, en]
    min_chars_per_page: 0
    timeout: 10m
    poll_interval: 1s
`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	docling := cfg.Parsing.Docling
	want := Docling{
		BaseURL:         "http://docling:5001",
		OCREngine:       "tesseract",
		OCRLang:         []string{"vi", "en"},
		MinCharsPerPage: 0,
		Timeout:         10 * time.Minute,
		PollInterval:    time.Second,
	}
	if docling.BaseURL != want.BaseURL || docling.OCREngine != want.OCREngine ||
		docling.MinCharsPerPage != want.MinCharsPerPage || docling.Timeout != want.Timeout ||
		docling.PollInterval != want.PollInterval {
		t.Errorf("Docling = %+v, want %+v", docling, want)
	}
	if !slices.Equal(docling.OCRLang, want.OCRLang) {
		t.Errorf("Docling.OCRLang = %v, want %v", docling.OCRLang, want.OCRLang)
	}
}

func TestLoadRejectsInvalidDocling(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantMsg string
	}{
		{"base url without a scheme", map[string]string{
			"TRELIS_PARSING_DOCLING_BASE_URL": "docling:5001"}, "parsing.docling.base_url"},
		{"base url not http", map[string]string{
			"TRELIS_PARSING_DOCLING_BASE_URL": "ftp://docling:5001"}, "parsing.docling.base_url"},
		{"empty ocr engine while enabled", map[string]string{
			"TRELIS_PARSING_DOCLING_OCR_ENGINE": " "}, "parsing.docling.ocr_engine"},
		{"empty ocr languages while enabled", map[string]string{
			"TRELIS_PARSING_DOCLING_OCR_LANG": " "}, "parsing.docling.ocr_lang"},
		{"negative min chars per page", map[string]string{
			"TRELIS_PARSING_DOCLING_MIN_CHARS_PER_PAGE": "-1"}, "parsing.docling.min_chars_per_page"},
		{"zero timeout", map[string]string{
			"TRELIS_PARSING_DOCLING_TIMEOUT": "0s"}, "parsing.docling.timeout"},
		{"negative timeout", map[string]string{
			"TRELIS_PARSING_DOCLING_TIMEOUT": "-1s"}, "parsing.docling.timeout"},
		{"zero poll interval", map[string]string{
			"TRELIS_PARSING_DOCLING_POLL_INTERVAL": "0s"}, "parsing.docling.poll_interval"},
		{"poll interval at the timeout", map[string]string{
			"TRELIS_PARSING_DOCLING_TIMEOUT":       "10s",
			"TRELIS_PARSING_DOCLING_POLL_INTERVAL": "10s"}, "parsing.docling.poll_interval"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			_, err := Load(writeConfig(t, validYAML))
			if err == nil {
				t.Fatal("Load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("error %q does not mention %q", err, tc.wantMsg)
			}
		})
	}
}

func TestDoclingEngineAndLanguagesMayBeEmptyWhileDisabled(t *testing.T) {
	t.Setenv("TRELIS_PARSING_DOCLING_BASE_URL", "")
	t.Setenv("TRELIS_PARSING_DOCLING_OCR_ENGINE", "")
	t.Setenv("TRELIS_PARSING_DOCLING_OCR_LANG", "")

	if _, err := Load(writeConfig(t, validYAML)); err != nil {
		t.Errorf("Load = %v, want an empty engine and language list accepted while Docling is off", err)
	}
}

func TestSecretKeyIsReadFromTheEnvironmentOnly(t *testing.T) {
	key := make([]byte, secrets.KeySize)
	for i := range key {
		key[i] = byte(i)
	}
	path := writeConfig(t, validYAML)
	t.Setenv(secretKeyEnv, base64.StdEncoding.EncodeToString(key))

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !bytes.Equal(cfg.SecretKey, key) {
		t.Errorf("SecretKey = %v, want the decoded key", cfg.SecretKey)
	}

	// The YAML file must not be able to carry the key at all.
	if _, err := Load(writeConfig(t, validYAML+"secret_key: c2VjcmV0\n")); err == nil ||
		!strings.Contains(err.Error(), "secret_key") {
		t.Errorf("Load with secret_key in YAML = %v, want an unknown-key error naming it", err)
	}
}

func TestAMalformedSecretKeyFailsStartupWithoutEchoingIt(t *testing.T) {
	const marker = "not-a-real-key-5c1e"
	cases := map[string]string{
		"not base64":   marker + "!!",
		"wrong length": base64.StdEncoding.EncodeToString([]byte("too short")),
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, validYAML)
			t.Setenv(secretKeyEnv, value)
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load = nil error, want the key rejected")
			}
			if !strings.Contains(err.Error(), secretKeyEnv) {
				t.Errorf("error %q does not name %s", err, secretKeyEnv)
			}
			if strings.Contains(err.Error(), value) || strings.Contains(err.Error(), marker) {
				t.Errorf("error %q echoes the key", err)
			}
		})
	}
}

func TestServerPublicURL(t *testing.T) {
	valid := []string{
		"https://trelis.example.com",
		"http://localhost:8080",
		"https://example.com/trelis",
	}
	for _, value := range valid {
		t.Run("valid "+value, func(t *testing.T) {
			cfg, err := Load(writeConfig(t, validYAML+fmt.Sprintf("  public_url: %q\n", value)))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if cfg.Server.PublicURL != value {
				t.Errorf("PublicURL = %q, want %q", cfg.Server.PublicURL, value)
			}
		})
	}
	invalid := map[string]string{
		"relative":     "/trelis",
		"no scheme":    "trelis.example.com",
		"other scheme": "ftp://trelis.example.com",
		"query":        "https://trelis.example.com/?a=1",
		"fragment":     "https://trelis.example.com/#x",
		"user info":    "https://user:pass@trelis.example.com",
	}
	for name, value := range invalid {
		t.Run("invalid "+name, func(t *testing.T) {
			_, err := Load(writeConfig(t, validYAML+fmt.Sprintf("  public_url: %q\n", value)))
			if err == nil || !strings.Contains(err.Error(), "server.public_url") {
				t.Errorf("Load = %v, want a server.public_url error", err)
			}
			if name == "user info" && strings.Contains(err.Error(), "user:pass") {
				t.Errorf("error %q echoes the credentials in the rejected URL", err)
			}
		})
	}
}
