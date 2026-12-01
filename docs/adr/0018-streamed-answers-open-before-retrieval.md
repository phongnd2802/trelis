# A streamed answer opens before retrieval, so every step can report progress

Before #258 a streamed `POST /answer` did the whole pre-generation path before writing an SSE header: for a Pipeline Answer it validated, checked `models.chat`, retrieved and opened the chat stream; for an Agent Answer it compacted the Conversation History and made the first chat call. Only then did it create the answer's hub entry and answer with the stream. That made every early failure — a provider rejection included — the same JSON error the non-streamed answer returns, but it also meant a client saw nothing while the embedding, rerank, rewrite or compaction model calls ran. There was no place to report those steps.

#258 makes each step of an answer visible. An Answer Event of type `progress` is only truthful if the work it names happens after the response exists, so the response now opens before retrieval.

## What is still answered before the stream

The checks that make no model call and need no search stay synchronous, in the handler's request:

- authentication (401), body/validation (400, 413), and an unknown or foreign Conversation (404);
- a missing chat role (503) and, for a Pipeline Answer, the retrieval config's own role checks: `models.embedding` for dense, `models.rerank` for rerank, `models.chat` for query rewrite, decomposition or HyDE.

`RetrievalService.CheckConfig` exposes those retrieval checks without searching, so `POST /retrieve`, the JSON answer and the streamed answer agree on the same 400/503. They fail before the answer's hub entry exists, so they are still ordinary JSON error envelopes with no SSE headers.

## What runs inside the stream

Once the hub entry exists and the handler has subscribed, the background generation runs:

- Pipeline: retrieval, the fixed no-source answer when nothing was found, opening the chat stream, and draining it.
- Agent: the history compaction, the first chat call (`Begin`), and the rest of the ReAct loop.

Every failure there — a retrieval or embedding rejection, an opening chat call the provider refuses, a stream that dies — ends the SSE response with the terminal `error` Answer Event. A provider rejection keeps the role-naming message its JSON 502 has, so the client still learns which role refused; any other failure gets the generic message the JSON answer's 500 has. The failure is logged once where it becomes the event, with metadata only and never content.

Each step reports an Answer Event of type `progress` through an observer carried in the context (`types.WithProgress` and `types.ReportProgress`), so the shared retrieval service reports the same steps for a streamed answer without changing `Retrieve`'s signature or affecting `POST /retrieve`, which installs no observer.

## Trade-off

The response and the progress arrive at once, at the cost of a provider rejection no longer being a JSON 502 on the streamed route. A client that only understands a JSON error must now handle the `error` event; the web client already renders it inline. The JSON answer is unchanged and still answers 502.

## Consequences

- The answer's hub entry is created before retrieval, so the pre-stream failure set is exactly "no model call": caller, validation, Conversation ownership, configured roles. A retrieval config that names an unconfigured role is still a pre-stream 503.
- Answer Events of type `progress` go through the existing hub: stored, replayed after `Last-Event-ID` and counted toward the per-answer 10,000-event cap like every other Answer Event (ADR-0010).
- A stream can now have `started` and `progress` Answer Events before the chat stream exists; the terminal event is the only event a client must use to decide the answer ended.
- The event cap and the ten-minute retention are unchanged: each such event adds a handful of bytes to a stream, never a token-sized payload.

## Supersedes

This ADR supersedes the paragraph of [ADR-0010](0010-answer-streams-buffered-in-process.md) that says opening the chat stream happens before the first Answer Event and that only a failure while draining an already-open stream becomes the terminal `error` event. Opening the chat stream now happens inside the stream, after retrieval.

## Considered Options

- **Keep retrieval before the stream and report progress only for generation.** Rejected: the slowest wait — retrieval with embedding, rerank and rewrite calls — would still show nothing, and the progress contract would begin halfway through the answer.
- **Open a placeholder stream, then still answer a pre-generation failure as JSON.** Rejected: the headers are already sent once the response opens, so there is no JSON status left to use; an event is the only channel.
- **Put the progress observer on the answer service and have retrieval call back into it.** Rejected: retrieval is shared with `POST /retrieve` and would need a second dependency or a changed signature; a context value keeps the observer out of the interface and is a no-op for JSON callers.
