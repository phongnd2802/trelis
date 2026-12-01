# Traces carry content; the trace sink is operator-level

Ticket #269 asks that a trace show what a model saw and said: prompts, messages, completions, tool arguments and results, the question and the final answer. ADR-0014 said spans carry metadata only. This ADR replaces that section with content capture behind one flag, states plainly who may read the result, and keeps the parts of ADR-0014 that still hold: fixed status descriptions, route patterns, and no Authorization header, API key, cookie or vendor body. It is numbered 0017 because 0016 was reserved for #263.

## The trace sink is operator-level

With `tracing.capture_content` on, a trace holds Document text: the numbered sources a Pipeline Answer sends, the Chunks an Agent Tool returned, and every answer. Langfuse access is therefore operator-level access, not Document-level access. Whoever can read the tracing backend can read every Document, Restricted ones included.

The Leakage rate measures the HTTP API, not the trace sink: a non-zero rate means the API leaked, and access to traces is a separate, trusted operator role. Langfuse is never exposed publicly. A public demo either turns `tracing.capture_content` off or points `tracing.endpoint` at its own Langfuse that visitors cannot read. `tracing.enabled` stays false by default, so a deployment that does not trace builds no exporter and writes no content.

## One flag, two settings

`tracing.capture_content` defaults to true and only has an effect while `tracing.enabled` is true. `tracing.max_content_bytes` defaults to 262144 and must be at least 1024, because the truncation suffix needs room to say how much was cut; validation names the key. Both are registered as defaults, so `TRELIS_TRACING_CAPTURE_CONTENT` and `TRELIS_TRACING_MAX_CONTENT_BYTES` override them like the other tracing keys, and both are documented in `config/trelis.yaml` next to the flag that turns tracing on.

## What is recorded

- **Chat generation**, on every chat-role call the server makes (answer, rewrite, compact, decompose, HyDE and each agent step). The input is `{"messages":[...],"tools":[...]}`, or the bare messages array when no tools are offered; both use the OpenAI-style shapes the wire already sends. The output is `{"role":"assistant","content":...,"tool_calls":[...]}`. A streamed call records the answer text assembled when the stream ends — the partial text included when it stopped or failed — and thinking chunks are not part of it. A failed call records its input and no output.
- **Agent Tool span**, built-in and External Tools alike. The input is the tool call's arguments, recorded as JSON when they parse and as a string when they do not. The output is the message the model reads: the result text with its numbered sources, or the tool error message it receives. A blocked or unavailable tool records its arguments and the message the model gets. A tool name the model invented appears in the input as `{"name":...,"arguments":...}` only, never as the `trelis.tool.name` attribute, which stays reserved for registered tools.
- **Retrieval step**, the `retrieve` span around `Retrieve`. Its input is `{"query":...}`. Its output is `{"query":<query searched>,"rewritten_query":<when one ran>,"results":[{"chunk_id":...,"score":...}]}`. It never repeats the Chunk text, which the generation input already carries. Its metadata keeps the techniques the request ran (`trelis.retrieval.techniques`) and the number of results (`trelis.retrieval.results`).
- **Answer trace**. Langfuse v4 has no trace-level input/output: its trace list shows one row per root observation, reading that span's `langfuse.observation.input` and `output`. The root HTTP request span therefore carries the question as its observation input, and a JSON answer's cleaned answer as its observation output. The answer's own span carries the same question and answer on the observation pair, plus the legacy `langfuse.trace.input`/`output` pair that trace-level evaluators still read. Both pairs are the plain question and answer text, never JSON-quoted, with the answer cleaned as the client receives it, including the fixed no-source sentence. A streamed answer's request span ends before the answer, so only its question reaches the root; its answer lands on the answer span (on both pairs, the trace one for legacy evaluators).
- **Not recorded**: embedding inputs, rerank inputs and anything in ingest. Logs stay metadata-only under the Logging rule, a failed span keeps its fixed status description, and Authorization headers, API keys and cookies are never recorded.

## Four attributes, one mapping

The content keys are the observation pair and the legacy trace pair: `langfuse.observation.input`, `langfuse.observation.output`, `langfuse.trace.input` and `langfuse.trace.output`. Langfuse v4 has no trace-level input/output, so its trace list reads the root observation's pair: the request span carries the question and, for a JSON answer, the answer. The answer span carries both pairs; `langfuse.trace.*` is kept for legacy trace-level LLM-as-a-judge evaluators, not for the list. The question and answer helpers write plain strings on both pairs, so the list shows readable text, while generation, tool and retrieval content stays JSON. `gen_ai.input.messages` is deliberately not written: it would duplicate the generation input and double the span. The keys, the encoding, the capture flag, the size limit and the truncation all live in `internal/tracing/content.go`, so another backend means renaming the keys there, not touching a call site.

## Truncation

Each attribute value is cut at `tracing.max_content_bytes` at a UTF-8 rune boundary — a multibyte rune at the limit is dropped whole, never split — and ends with `…[truncated N bytes]`, where N is the number of bytes removed. The limit bounds the content kept; the suffix is not counted against it, so a value can exceed the limit by the suffix's length and a reader always learns why it ended.

## Considered Options

- **Spans carry metadata only (ADR-0014).** Rejected by #269: a trace that cannot show the prompt cannot explain a wrong answer, and reconstructing the content elsewhere defeats the point of the trace. The trust assumption is now stated instead of enforced by omission.
- **Record prompts and completions behind a flag (rejected in ADR-0014).** Superseded: the flag now exists, access is documented as operator-level, and it defaults to true only because it is inert while tracing is off, which stays the default.
- **Write `gen_ai.input.messages` as well.** Rejected: it duplicates the generation input and doubles the span size; Langfuse reads the `langfuse.observation.*` pair.
- **Record the retrieved Chunk text on the retrieval span.** Rejected: the generation input already carries it, so a second copy only grows the trace.
- **Send content to a separate sink with its own access control.** Rejected for now: one trace with the generation and its content is what makes an answer debuggable, and a second sink would need correlation and an access policy of its own. Revisit if trace readers must be separated from generation readers.

## Consequences

- Langfuse becomes a copy of every Document it traces. Retention, backups and access to it follow Document policy, not just tracing policy; an operator must keep it off the public network.
- Span size grows with the prompt and the answer. `max_content_bytes` bounds one attribute, not a trace.
- Tests that prove a span is clean run with capture off, which is what `tracing.capture_content: false` promises. Embedding, rerank and ingest spans must stay clean with capture on, and are tested that way.
- The package default before `Setup` runs is capture on with 262144 bytes, so a span test sees content unless it says otherwise; `Setup` applies the configured values.
