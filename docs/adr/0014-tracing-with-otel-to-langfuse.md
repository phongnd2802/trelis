# Tracing is OpenTelemetry, exported over OTLP/HTTP to Langfuse or any collector

Ticket #74 asks for one trace per ingest and per request, model-call spans with tokens and cost, and a flag that turns it off. This ADR records why the instrumentation is OpenTelemetry rather than Langfuse's own SDK, why spans were originally limited to metadata (a rule ADR-0017 replaced for content), where cost comes from, and how one trace reaches a Temporal workflow and its activities.

## OpenTelemetry instruments; Langfuse is one OTLP/HTTP backend

Every span is created through the OpenTelemetry API (`internal/tracing`), and `Setup` exports through the OTLP/HTTP exporter (`otlptracehttp`). Langfuse accepts OTLP/HTTP at `<endpoint>/v1/traces` and not gRPC, so the endpoint is a base URL and the exporter speaks protobuf over HTTP. A collector or another OTLP/HTTP backend can replace Langfuse without touching a call site: the only Langfuse-specific parts are the `langfuse.*` attributes and the two headers the exporter sends, Basic `base64(public:secret)` and `x-langfuse-ingestion-version: 4` (without the version header Langfuse can take up to ten minutes to show an ingested trace).

The keys come from `TRELIS_TRACING_PUBLIC_KEY` and `TRELIS_TRACING_SECRET_KEY` in the environment only, never the YAML file, as the MCP secret key does (ADR-0013). Enabling tracing without both fails startup with an error naming the variables, never their values. `TRELIS_TRACING_SECRET_KEY` is a distinct variable from `TRELIS_SECRET_KEY`.

## Spans carry metadata only

> Superseded by [ADR-0017](0017-traces-carry-content.md) for content: with `tracing.capture_content` on, spans carry prompts, completions and tool input/output. The fixed status descriptions, route patterns, and the exclusion of Authorization headers, cookies, API keys and vendor bodies still hold.

A span may carry IDs (Document, Principal, Conversation, answer, workflow, run, activity, Chunk, request), route patterns, roles, model names, protocols, statuses, counts, sizes, durations, attempts, HTTP status codes, token counts, cost, registered tool names and the MCP server names that offer them, and a classified failure cause. It may not carry prompts, messages, completions, tool arguments or results, embedding inputs, Document or Chunk text, file names, queries, rewritten queries, API keys, Authorization headers, cookies or a vendor's error body. This is the Logging rule from `CODING_STANDARDS.md` applied to a second sink: whoever reads a trace is not on a Restricted Document's Access List. A failure sets the span status to Error with a fixed description (`provider_error`, `timeout`, `canceled`, `stream_error`, `error`); `span.RecordError` and `err.Error()` attributes are never used because a wrapped provider error can echo the request. The HTTP middleware overwrites otelhttp's `url.path` with the chi route pattern, so a path naming a Document does not leave the process; query strings, Authorization and bodies are not recorded, and otelhttp's peer-address and user-agent attributes are dropped. An Agent Tool span is named `tool`; a registered tool's name and its MCP server are attributes, while an unknown tool's name is arbitrary model output and is never recorded.

Logs join traces: `logger.Ctx(ctx)` adds `trace_id` and `span_id` from the active span, so a `model call` line and its Langfuse generation share both values.

## Cost comes from a config price table

`models.<role>.price.input_per_million` and `output_per_million` are optional USD prices per one million tokens, each non-negative. When a role has a price and the provider reported usage, the model-call span carries `langfuse.observation.cost_details` as JSON (`{"input":x,"output":y,"total":x+y}`) and `gen_ai.usage.cost` as the total. Without a price no cost attribute is written; a backend may infer one from the model name. The table lives in config rather than being guessed from a catalog, because Trelis talks to arbitrary OpenAI-compatible providers and their prices change independently of this build.

## Off by default, with no exporter and no network

`tracing.enabled` defaults to false. A disabled configuration installs a no-op tracer provider and a W3C TraceContext propagator, returns a shutdown that does nothing, and builds no exporter, so a deployment that does not trace opens no new connection. The code paths are the same: every span call succeeds against the no-op provider. Sampling is parent-based on a root ratio (`tracing.sample_ratio`, default 1), so a caller's decision is followed rather than resampled at every hop.

## One trace per ingest needs the Temporal interceptor

The Temporal OpenTelemetry interceptor is set on the client only. The SDK applies a client interceptor that also implements `WorkerInterceptor` to every worker built from that client, so setting it in worker options too records every workflow and activity span twice. The upload handler's request span is the parent of `StartWorkflow:ingest`; the interceptor marshals the span context into the workflow header, the workflow's `RunWorkflow:ingest` span reads it, the workflow's `StartActivity:*` scheduling span is its child, and the matching `RunActivity:*` span is the scheduling span's child. The model-call span inside an activity is then a child of that activity. This adds headers only: no registered workflow's command sequence changes, so no `workflow.GetVersion` is needed, and the interceptor handles replay determinism. The reconciler starts workflows with no request behind them, so each start is wrapped in its own root span named `reconcile` with the Document and upload IDs.

A streamed answer's generation is detached from the request (`context.WithoutCancel`). Its span is a child of the request span, not a link: OpenTelemetry allows a child to end after its parent, and Langfuse then renders the detached generation inside the request that started it. The request span itself ends when the handler returns, so an SSE connection does not hold a span open for minutes.

## Considered Options

- **Use the Langfuse SDK directly.** Rejected: it ties every call site to one vendor and duplicates what the OpenTelemetry API already provides; OTLP/HTTP keeps the backend replaceable.
- **Record prompts and completions behind a flag.** Superseded by [ADR-0017](0017-traces-carry-content.md): the flag exists as `tracing.capture_content`, with the trust assumption stated as operator-level access to the trace sink.
- **No Temporal propagation, one trace per activity.** Rejected: the acceptance criterion is one trace per ingest, and without the header a workflow and its activities are separate traces with no link to the upload.
- **OTLP/gRPC.** Rejected: Langfuse supports OTLP over HTTP only.
- **Compute cost in the tracing backend.** Kept as a fallback when no price is configured, but a config table gives deterministic numbers for arbitrary providers and works for a self-hosted collector.

## Consequences

- A Langfuse outage cannot fail a request: export runs in a batch processor on its own goroutine, and the global error handler logs one WARN per minute with a fixed cause, never a response body. A shutdown flushes the processor, bounded by `server.shutdown_timeout`, and logs a fixed warning if the flush fails.
- A model provider that reports no usage gets no token or cost attributes, even when a price is configured.
- The tracer provider and interceptor are process-wide. Tests that need spans install an in-memory provider; tests that do not leave the no-op default.
- The HTTP span's route pattern is only known after chi matches, so the span is named by method at start and renamed by the route middleware before it ends. An unknown path is named `unmatched`.