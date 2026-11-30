# Model clients

Part of the [feature map](../feature-map.md), which holds the status legend and the other areas.

Each role (`models.chat`, `models.extraction`, `models.judge`, `models.embedding`, `models.rerank`) points at its own OpenAI-compatible provider; config in `internal/config/models.go`, documented in `config/trelis.yaml`. Every call logs one `model call` line (`internal/logger/modelcall.go`) and opens one model-call span (`internal/tracing/modelcall.go`): its role, model, protocol, operation, attempt count and, when the provider reports it, token usage and the cost from the role's optional `price` table. The embedding client is called by the ingest embed-batch activities and dense retrieval; the rerank client is called by retrieval when a request names rerank; the chat client is called by the Pipeline Answer service and, with tool definitions, by the Agent Answer loop. The extraction and judge clients are **partial**.

A provider status 401, 402, 403 or 429 — its credentials, credit, permission or rate limit — becomes a 502 `ErrModelProvider` (`internal/models/providererror/`), with a message that names the model role and never the provider's body; any other provider failure stays a generic 500. The original `*api.HTTPError` stays in the chain, so ingest still classifies a failed batch by `api.HTTPStatusCode`.

| Feature | Status | Where | Tests | Decisions / issues |
|---|---|---|---|---|
| Chat role builder (picks the protocol, wraps the model-call log, adapts to `interfaces.Generator`) | done | `internal/models/chat/chat.go`, `internal/models/chat/generator.go` | `internal/models/chat/chat_test.go`, `internal/models/chat/generator_test.go` | #17, #19, #42 |
| Chat Completions protocol (streaming, tool calls) | partial | `internal/models/api/openaicompletions/` | `internal/models/api/openaicompletions/client_test.go` | #17 |
| Responses protocol | partial | `internal/models/api/openairesponses/` | `internal/models/api/openairesponses/client_test.go`, `internal/models/api/openairesponses/golden_test.go` | #19 |
| Shared wire code: retry with backoff and `Retry-After`, SSE reader, stream assembler, capped reads | partial | `internal/models/api/` | `internal/models/api/retry_test.go`, `internal/models/api/sse_test.go`, `internal/models/api/stream_assembler_test.go` | — |
| Embeddings client (batching, dimension checks) | done | `internal/models/embedding/` | `internal/models/embedding/embedding_test.go` | #16, #22 |
| Rerank client (Jina/Cohere schema) | done | `internal/models/rerank/` | `internal/models/rerank/rerank_test.go` | #18, #35 |
| Fake OpenAI-compatible provider for tests | done | `internal/models/modeltest/` | its own tests | #15 |
| Model-call spans: one span per logical call, tokens, Langfuse observation type, retries as events, fixed failure causes, no content; cost from the optional per-role `price` table (`input_per_million`, `output_per_million`) | done | `internal/tracing/modelcall.go`, `internal/models/chat/chat.go`, `internal/models/embedding/embedding.go`, `internal/models/rerank/rerank.go`, `internal/config/models.go` | `internal/models/chat/spans_test.go`, `internal/models/embedding/spans_test.go`, `internal/models/rerank/spans_test.go`, `internal/config/tracing_test.go`, `internal/integration/tracing_test.go` | ADR-0014, #74 |
