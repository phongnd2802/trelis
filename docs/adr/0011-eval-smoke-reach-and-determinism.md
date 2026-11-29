# The smoke eval reaches embeddings locally, pins BM25's ties and rebuilds its index

`scripts/eval-smoke.sh` (#53) runs a 50-question MultiHop-RAG Benchmark Corpus subset against a throwaway Trelis and writes one BM25 Retrieval Ablation Run and one faithfulness answer Ablation Run. It has to run in CI without provider keys, and two fresh databases have to produce the same ranking, because the replayed chat and judge requests carry the retrieved Chunks in retrieval order. This ADR records the three decisions that make that possible.

## The proxy answers the embedding role locally

The record/replay proxy (ADR-0001) accepts `--fake embedding`. It answers every `POST /embedding/embeddings` with an OpenAI-compatible reply built from the request's input texts: one unit-normalised vector per text, derived by SHA-256 from the text alone, 64 floats unless `--fake-dimensions` says otherwise, with `usage` counted in whitespace tokens and the request's `model` echoed. It writes no fixture and no miss.

Only `embedding` has a fake answer. Embedding every Chunk of the smoke subset would otherwise need thousands of committed fixtures, but those vectors are only used by dense Retrieval, which is meaningless when the vectors are made up. The smoke eval therefore measures BM25 and does not run dense.

## Equal BM25 scores are ordered by the Chunk text

`SearchBM25Chunks` orders equal BM25 scores by the Chunk's `context_header` and `content` under `COLLATE "C"`, then by Chunk ID. Before #53 the tie-break was the Chunk ID alone, which is a random UUID assigned on every ingest: two fresh ingests of the same Documents ranked tied Chunks differently, so the answer prompt differed and replay missed. `COLLATE "C"` makes the text order byte-wise whatever the database locale is. The ID remains the last resort when the text itself is identical, where either order shows the model the same prompt. This is a production retrieval order, not a smoke-only switch.

## The setup script rebuilds the BM25 index after ingest

Ingest inserts each Chunk and then updates its embedding. pg_search 0.27.1 counts the index rows left behind by those updates until a merge removes them, and the resulting corpus statistics shift BM25 scores from one fresh database to the next. `scripts/eval-smoke.sh` therefore runs `REINDEX INDEX chunks_bm25_idx` after ingest and before the runs: the rebuilt index holds only live Chunks, so the scores and the top-10 order match across databases.

That step lives in the setup script, not the Python harness. ADR-0001 keeps the harness HTTP-only: it does not import Go code, read Postgres or call the admin CLI. `scripts/eval-smoke.sh` is the layer that owns the throwaway database through `scripts/smoke-env.sh`, so it is also the layer that prepares the database for a reproducible run.

## Consequences

- A fake role other than embedding needs its own explicit implementation; `--fake ROLE` rejects anything else.
- Dense Retrieval in the smoke eval is not meaningful, and no gated metric measures it.
- Two fresh databases rank the same only with both the text tie order and the index rebuild; either one alone leaves enough variation to change a prompt.
- Rebuilding the BM25 index costs one pass over the smoke corpus after ingest. It is not part of production ingest.
