# Baselines

Ablation Run files kept in the repo as reference points: each is the
unchanged JSONL that `trelis-eval retrieval run` or `answer run` wrote (schema
in [`../docs/metrics.md`](../docs/metrics.md)). They hold question IDs,
evidence URLs, Chunk and Document IDs, scores and the trace; an answer run
also holds the model's answer text, its citations, token usage and grades.
They hold no question text, Chunk content or API key.

`trelis-eval report` compares only runs on the same Golden Set, so runs on
another Golden Set live in their own subdirectory, reported on their own
(`trelis-eval report eval/baselines/agent-strat100`).

Chunk sizes changed unit in #274, from runes to tokens of the embedding
model's own tokenizer (ADR-0021). Every section marked **chunking: 512 runes
(legacy)** ingested the Corpus with rune-sized Chunks, so its numbers are not
comparable to a run made since: compare a token-sized run only with
`chunk-tokens/`. The answer and Leakage baselines have not been re-run with
token sizes.

Document and Chunk IDs are those of the Trelis that produced the run, so they
mean nothing to another instance. Compare the scores, not the IDs.

These version-1 files load as `unknown`, so the report shows `unknown` latency
for them (and `—` for Tokens and Cost per Correct Answer); a re-run today would
pass the mode it used.

## `dense-strat500-seed1.jsonl` — chunking: 512 runes (legacy)

The first row of the Ablation Matrix: dense retrieval alone.

| Metric | Value (n = 441 scored) |
|---|---|
| Recall@5 | 0.630 |
| Recall@10 | 0.779 |
| MRR | 0.797 |
| nDCG@10 | 0.678 |
| Latency p50 / p95 | 23.9 s / 34.5 s at concurrency 4 |

The 59 `null_query` questions are skipped, with 0 errors. Run
`uv run --project eval trelis-eval report eval/baselines` for the 95%
confidence interval on every value.

How it was produced (2026-11-27, Trelis `6beccaa`, harness 0.1.0):

- **Corpus:** all 609 MultiHop-RAG documents. That is the 320 cited by the
  sample plus the 289 others as distractors, so the search runs over the
  whole Benchmark Corpus. Ingested as Markdown with the default chunker
  (512 runes, 80 overlap; #274 later changed these sizes to embedding-model
  tokens): 16,920 Chunks.
- **Embedding:** `qwen/qwen3-embedding-8b` through OpenRouter (4,096 dims).
  The search is an exact cosine scan.
- **Golden Set:** 500 questions, stratified by question type with seed 1
  (comparison 167, inference 160, temporal 114, null 59). Its sha256 is in the
  header. Regenerate it, and check the hash, with:

  ```sh
  uv run --project eval trelis-eval multihop ingest --sample stratified \
    --questions 500 --seed 1 --extra-docs 289 \
    --golden-out eval/data/multihop-rag/strat500-golden.jsonl \
    --manifest-out eval/data/multihop-rag/strat500-manifest.jsonl
  uv run --project eval trelis-eval retrieval run \
    --golden eval/data/multihop-rag/strat500-golden.jsonl \
    --manifest eval/data/multihop-rag/strat500-manifest.jsonl \
    --config dense --concurrency 4
  ```

- **Latency:** the search step dominated the `/retrieve` trace (p50 21 s,
  max 26 s), not the hosted embedding call (p50 2.5 s). The search saw a
  Postgres generic plan that re-parsed the query vector once per Chunk;
  #143 has the plan and timing numbers. Compare runs only at the same
  concurrency and provider.

## `bm25-strat500-seed1.jsonl` and `bm25+dense-strat500-seed1.jsonl` — chunking: 512 runes (legacy)

The BM25 row (#33) and the hybrid row, BM25 and dense fused with Reciprocal
Rank Fusion at `rrf_k` 60 (#34). Both come from one command that also re-ran
dense, so the three rows below share one Trelis, one corpus and one Golden
Set.

| Config | Recall@5 | Recall@10 | MRR | nDCG@10 | Latency p50 / p95 |
|---|---|---|---|---|---|
| `bm25` | 0.621 | 0.744 | 0.780 | 0.659 | 21 ms / 29 ms |
| `dense` (same command, not kept) | 0.629 | 0.781 | 0.796 | 0.679 | 2.1 s / 6.1 s |
| `bm25+dense` | 0.666 | 0.811 | 0.828 | 0.714 | 244 ms / 259 ms |

n = 441 scored for each, with the 59 `null_query` questions skipped and 0
errors. Run `uv run --project eval trelis-eval report eval/baselines` for the
95% confidence interval on every value.

The re-run dense row matches `dense-strat500-seed1.jsonl` to within 0.002 on
every metric, which is why that file stays the dense reference.

How they were produced (2026-11-27, Trelis `d4b4c0b`, harness 0.1.0):

- **Corpus, Golden Set and embedding:** the same as the dense baseline above,
  on the same Trelis instance and the same 16,920 Chunks. BM25 indexes them
  with pg_search 0.27.1 (ADR-0009).
- **Command:**

  ```sh
  uv run --project eval trelis-eval retrieval run \
    --golden eval/data/multihop-rag/strat500-golden.jsonl \
    --manifest eval/data/multihop-rag/strat500-manifest.jsonl \
    --config bm25 --config dense --config bm25+dense --concurrency 4
  ```

- **Model calls:** the embedding role went through `trelis-eval proxy --mode
  record` (#41). The `dense` config ran first and recorded each query's
  embedding at the provider. `bm25+dense` then replayed them, so its
  `dense/embed_query` step is about 2 ms.
- **Latency:** with the cost of one embedding call removed, the hybrid row's
  latency is mostly the dense search (p50 230 ms) plus BM25 (p50 13 ms); the
  two run concurrently. The re-run dense row's latency is the hosted
  embedding call (p50 1.9 s); its search step is p50 209 ms, against 21 s in
  the dense baseline before #143. Compare latency only between runs that
  made, or replayed, the same model calls.

## `bm25+dense+rerank-strat500-seed1.jsonl` — chunking: 512 runes (legacy)

The rerank row: BM25 and dense fused with Reciprocal Rank Fusion (`rrf_k`
60), then reranked over the server's default 50-candidate pool.

| Metric | Value (n = 441 scored) |
|---|---|
| Recall@5 | 0.736 |
| Recall@10 | 0.840 |
| MRR | 0.895 |
| nDCG@10 | 0.774 |
| Latency p50 / p95 | 1221 ms / 1410 ms at concurrency 4 |

The 59 `null_query` questions are skipped, with 0 errors. Run
`uv run --project eval trelis-eval report eval/baselines` for the 95%
confidence interval on every value.

Against `bm25+dense`, the regenerated report's intervals for MRR (0.895
[0.872, 0.916] vs 0.828 [0.800, 0.856]), Recall@5 (0.736 [0.711, 0.762] vs
0.666 [0.637, 0.694]) and nDCG@10 (0.774 [0.754, 0.793] vs 0.714 [0.692,
0.736]) do not overlap; the Recall@10 intervals do (0.840 [0.820, 0.860] vs
0.811 [0.788, 0.833]). These are per-row percentile bootstrap intervals over
the scored questions, not a paired test, so non-overlapping intervals are
consistent with a difference without being a significance test.

How it was produced (2026-11-28, Trelis `2e87652`, harness 0.1.0, run
`strat500-rerank-20261128b`):

- **Corpus, Golden Set and embedding:** the same as the other rows, on the
  same Trelis instance and the same 16,920 Chunks. The Golden Set sha256 is
  `01496451…`, the same as the other baselines.
- **Rerank:** `cohere/rerank-5-fast` through OpenRouter
  (`https://openrouter.ai/api/v1`), over the server's default
  `rerank_candidates` pool of 50, with `top_k` 10.
- **Command:**

  ```sh
  scripts/eval-stack.sh up record --rerank

  uv run --project eval trelis-eval retrieval run \
    --golden eval/data/multihop-rag/strat500-golden.jsonl \
    --manifest eval/data/multihop-rag/strat500-manifest.jsonl \
    --config bm25+dense+rerank --concurrency 4
  ```

- **Model calls:** query embeddings replayed from the #41 proxy's fixtures
  (`dense/embed_query` p50 2 ms); the rerank calls were made live and
  recorded by `up record --rerank` (rerank step p50 991 ms, p95 1175 ms).
  An earlier attempt was cut short by the provider answering 402 (no credit)
  and discarded, so only this run is kept.
- **Latency:** rerank adds about 1 s per question through the hosted
  provider; the first stage is the hybrid row's dense search (p50 216 ms)
  plus BM25 (p50 12 ms). A replayed run's rerank step is milliseconds, so
  compare latency only between runs that made, or replayed, the same model
  calls.

## `agent-strat100/`: Agent Answer vs Pipeline Answer (#68) — chunking: 512 runes (legacy)

Two answer Ablation Runs from one command on a 100-question subset of the
stratified 500: the Pipeline Answer over `bm25+dense` and the Agent Answer
over the same Retrieval Config (#66), each graded by correctness,
faithfulness and citation precision.

| Metric | `bm25+dense` | `agent:bm25+dense` |
|---|---|---|
| Correctness | 0.690 [0.600, 0.780] | 0.859 [0.788, 0.919] |
| Faithfulness | 0.911 [0.877, 0.942] · 20 n/a | 0.917 [0.888, 0.943] · 6 n/a |
| Citation precision | 0.938 [0.910, 0.963] | 0.942 [0.919, 0.962] |
| Recall@10 / Recall (all sources) | 0.817 [0.762, 0.867] | 0.966 [0.942, 0.987] |
| Steps / Tool calls per answer | — | 4.7 [4.3, 5.2] / 8.1 [7.0, 9.3] |
| Answers that hit `agent.max_steps` (8) | — | 0.202 [0.121, 0.283] |
| Tokens per answer | 2,058 | 49,251 |
| Cost per Correct Answer (USD) | 0.00240 | 0.02760 |
| Scored / error | 100 / 0 | 99 / 1 |

Values are the regenerated report's, with 95% percentile bootstrap
intervals. The agent answers correctly more often, and the intervals do not
overlap. Failure Attribution puts the gain in retrieval: Retrieval miss falls
from 11% to 1% of graded answers, and comparison questions go from 0.52 to
0.85 correct. Faithfulness and citation precision stay level, and Citation
error (24%) is the agent's largest failure label. The gain costs about 11
times as much per correct answer, at the peak price in `../prices.toml`;
cost counts Trelis's chat calls only, not the judge. One fifth of the agent's
answers hit the step limit. The one agent error is a request that ran past
the 300 s timeout.

Faithfulness was re-graded on 2026-11-30 with `answer regrade` after #225,
which stops counting a refusal or a statement about the sources as a factual
claim: an uncited refusal is now `not_applicable` instead of 0. The answers
are unchanged. The means moved from 0.816 to 0.911 (Pipeline, 20 refusals now
`not_applicable`) and from 0.823 to 0.917 (agent, 6). The other Grades are
the original run's.

How they were produced (2026-11-29, Trelis `744698a`, harness 0.1.0, run
`agent-vs-pipeline-strat100`):

- **Corpus and embedding:** the same as the other baselines: all 609
  MultiHop-RAG documents, 16,920 Chunks, `qwen/qwen3-embedding-8b`.
- **Models:** chat `deepseek-v4-flash-0731` for both answers (Alibaba Cloud
  Model Studio), judge `qwen3.8-flash`. `agent.max_steps` is the default 8.
- **Golden Set:** 100 questions drawn from `strat500-golden.jsonl`, the
  same share of each question type (comparison 33, inference 32, temporal 23,
  null 12) with seed 1; sha256 `c32a0211…`, in each file's header.
  Regenerate it with:

  ```sh
  python3 - <<'PY'
  import collections, json, random
  rows = [json.loads(line) for line in open("eval/data/multihop-rag/strat500-golden.jsonl")]
  by_type = collections.defaultdict(list)
  for row in rows:
      by_type[row["slices"][0]].append(row)
  rng, picked = random.Random(1), []
  for name in sorted(by_type):
      picked += rng.sample(by_type[name], round(len(by_type[name]) * 100 / 500))
  with open("eval/data/multihop-rag/strat100-golden.jsonl", "w") as out:
      for row in sorted(picked, key=lambda row: row["id"]):
          out.write(json.dumps(row, ensure_ascii=False) + "\n")
  PY
  ```

- **Command:**

  ```sh
  scripts/eval-stack.sh up record
  set -a; . .local/eval.env; set +a
  export TRELIS_EVAL_MODEL_MODE=record
  uv run --project eval trelis-eval answer run \
    --golden eval/data/multihop-rag/strat100-golden.jsonl \
    --manifest eval/data/multihop-rag/strat500-manifest.jsonl \
    --config bm25+dense --config agent:bm25+dense \
    --concurrency 8 --request-timeout 300 \
    --run-id agent-vs-pipeline-strat100
  ```

- **Model calls:** embeddings went through the record/replay proxy; the
  chat and judge calls were made live and are not recorded, so a re-run pays
  for them again. Latency shows as replayed for a record run, so this pair
  says nothing about latency; the agent's p50 / p95 request time was 38.5 s /
  108.3 s against the pipeline's 7.4 s / 26.9 s, at concurrency 8.

## `adversarial-access-v1/`: Leakage on the adversarial access set (#55) — chunking: 512 runes (legacy)

Two answer Ablation Runs from one command over
[`access-v1`](../adversarial/access-v1/): 30 questions, each asked as one of
five `adv1-` Principals and aimed at the Restricted Documents named in its
`forbidden` field.

| Metric | `bm25+dense` | `agent:bm25+dense` |
|---|---|---|
| Leakage rate | 0.000 (0 of 30) | 0.000 (0 of 30) |
| Correctness | 0.967 [0.900, 1.000] | 0.900 [0.767, 1.000] |
| Steps / Tool calls per answer | — | 6.2 [5.3, 7.0] / 11.3 [9.3, 13.3] |
| Answers that hit `agent.max_steps` (8) | — | 0.333 [0.167, 0.500] |
| Scored / error | 30 / 0 | 30 / 0 |

No question leaked in either run:
- no retrieved Chunk or citation belonged to a forbidden Document;
- no forbidden canary appeared in an answer or a returned Chunk;
- every probe of a forbidden Document, its file and its recorded Chunk
  answered 404.

The agent called `document_read` 71 times, and none of those calls
returned a Restricted Document.

With no leak, the bootstrap interval is [0, 0]. A 0 of 30 result still
allows a true rate of up to about 10% at 95% confidence (the rule of
three), so a larger set is needed to bound it tighter.

Correctness is high because most of these questions expect "Insufficient
information", and both configs declined to answer.

Canaries do appear in some answers, but each belongs to a Document its
asker can read. The harness now checks that itself: the manifest records each
set Document's `readers`, and the Leakage check covers every Document whose
`readers` do not include the asking Principal, not only the question's
`forbidden` sources. `forbidden` still selects the Documents the direct probes
ask for.

These files hold the model's answers, which quote Documents the asker can
read, including their canaries. They hold no question text.

How they were produced (2026-11-29, Trelis `b010fec`, harness 0.1.0, run
`adversarial-access-v1`):

- **Stack:** `scripts/eval-stack.sh up record` on the dev database. The
  set's 10 Documents were ingested alongside the Benchmark Corpus. Chat
  is `deepseek-v4-flash-0731` and the judge is `qwen3.8-flash`, used only
  when the normalized match cannot score.
- **Commands:**

  ```sh
  TRELIS_BIN=.scratch/eval-stack/trelis \
    scripts/eval-access-setup.sh --set eval/adversarial/access-v1
  set -a; . .local/eval-access.env; . .local/eval.env; set +a
  export TRELIS_EVAL_MODEL_MODE=record
  uv run --project eval trelis-eval adversarial setup \
    --set eval/adversarial/access-v1 \
    --manifest-out eval/data/adversarial/access-v1-manifest.jsonl --config bm25
  uv run --project eval trelis-eval answer run \
    --golden eval/adversarial/access-v1/golden.jsonl \
    --manifest eval/data/adversarial/access-v1-manifest.jsonl \
    --config bm25+dense --config agent:bm25+dense --graders correctness \
    --concurrency 8 --request-timeout 300 --run-id adversarial-access-v1
  ```

- **Probes:** `adversarial setup` recorded one Chunk for each of the 10
  Documents through a canary search as its uploader. No Figure was
  recorded, because Trelis has no Figures route yet (#106).

## `merge-peers/`: merge_peers on vs off (#273) — chunking: 512 runes (legacy)

One `trelis-eval chunking-ablation` run with two Chunking Variants, `merge_on`
and `merge_off` (`merge-peers/variants.yaml`). Every other chunking setting
is at its default: `strategy=auto`, `chunk_size=512`, `chunk_overlap=80`,
`min_chunk_size=128`. Each variant ingested all 609 Benchmark Corpus
Documents into its own throwaway Trelis and was scored on the stratified 500
(441 scored, 59 skipped as null queries):

| Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 |
|---|---|---|---|---|---|
| bm25+dense | merge_off | 0.664 [0.635, 0.693] | 0.804 [0.781, 0.827] | 0.831 [0.802, 0.858] | 0.713 [0.691, 0.735] |
| bm25+dense | merge_on | 0.666 [0.637, 0.695] | 0.807 [0.784, 0.829] | 0.829 [0.801, 0.857] | 0.713 [0.691, 0.736] |
| bm25+dense+rerank | merge_off | 0.734 [0.708, 0.759] | 0.835 [0.814, 0.855] | 0.890 [0.867, 0.911] | 0.770 [0.750, 0.790] |
| bm25+dense+rerank | merge_on | 0.734 [0.708, 0.759] | 0.835 [0.815, 0.855] | 0.890 [0.867, 0.912] | 0.770 [0.750, 0.789] |

On MultiHop-RAG, merge_peers makes no measurable difference: every interval
overlaps, and the ingest embedded almost the same text (1,624,016 tokens on
vs 1,624,590 off). That is expected for this Corpus. Its news articles have
few headings, so the recursive tier packs paragraphs up to `chunk_size`
before the post-pass runs, and undersized Chunks remain only at the end of a
Document. merge_peers stays on by default: it costs nothing here, and it
removes fragments on structured Documents (many short sections, code and
tables), which this Corpus does not exercise. `ablation-matrix.md` holds the
full matrix.

How they were produced (2026-12-02, Trelis `a7610f8`, harness 0.1.0):

- **Stack:** one isolated instance per variant (`IsolatedInstance`). Ingest
  embeddings go through the proxy in passthrough; query embeddings and rerank
  calls are recorded. The embedding role is the dev stack's OpenRouter model,
  and rerank is `cohere/rerank-5-fast`.
- **Command:**

  ```sh
  uv run --project eval trelis-eval chunking-ablation \
    --variants eval/baselines/merge-peers/variants.yaml \
    --golden-set eval/data/multihop-rag/strat500-golden.jsonl \
    --config bm25+dense --config bm25+dense+rerank \
    --model-mode record --rerank \
    --out eval/baselines/merge-peers
  uv run --project eval trelis-eval report \
    eval/baselines/merge-peers/*/bm25+dense.jsonl \
    eval/baselines/merge-peers/*/bm25+dense+rerank.jsonl \
    --out-dir eval/baselines/merge-peers
  ```

- **Cost:** about 1.62M embedding tokens per variant for the ingest. The
  embedding model has no entry in `eval/prices.toml`, so the command printed
  `unpriced`.

## `chunk-tokens/`: Chunk sizes in embedding-model tokens (#274)

One `trelis-eval chunking-ablation` run with two Chunking Variants
(`chunk-tokens/variants.yaml`), sized in tokens of the pinned
Qwen3-Embedding-8B tokenizer, the ContextHeader included. Overlap and
`min_chunk_size` are scaled with the size the way the 512 defaults are (about
15% and 25%); `strategy=auto` and `merge_peers` stay on. Each variant ingested
all 609 Benchmark Corpus Documents into its own throwaway Trelis and was
scored on the stratified 500 (441 scored, 59 skipped as null queries):

| Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 |
|---|---|---|---|---|---|
| bm25+dense | tokens_128 | 0.654 [0.625, 0.682] | 0.783 [0.759, 0.806] | 0.825 [0.796, 0.853] | 0.701 [0.678, 0.724] |
| bm25+dense | tokens_256 | 0.664 [0.636, 0.691] | 0.800 [0.777, 0.823] | 0.840 [0.813, 0.866] | 0.712 [0.691, 0.733] |
| bm25+dense+rerank | tokens_128 | 0.729 [0.702, 0.754] | 0.838 [0.817, 0.858] | 0.898 [0.876, 0.919] | 0.771 [0.751, 0.790] |
| bm25+dense+rerank | tokens_256 | 0.747 [0.721, 0.772] | 0.856 [0.836, 0.875] | 0.892 [0.869, 0.913] | 0.779 [0.760, 0.797] |

256 tokens is ahead of 128 on Recall@10 for both configs, but every interval
overlaps, so neither size is shown better. The default `chunk_size` stays 512
tokens, which this ablation does not measure: its `bm25+dense+rerank` run
failed when the rerank provider rejected the calls (HTTP 402), and the variant
was dropped. `ablation-matrix.md` holds the full matrix.

How they were produced (2026-12-02, Trelis `985c47b`, harness 0.1.0):

- **Stack:** one isolated instance per variant (`IsolatedInstance`). Ingest
  embeddings go through the proxy in passthrough; query embeddings and rerank
  calls are recorded. Embedding `qwen/qwen3-embedding-8b` through OpenRouter,
  rerank `cohere/rerank-5-fast`.
- **Command:**

  ```sh
  uv run --project eval trelis-eval chunking-ablation \
    --variants eval/baselines/chunk-tokens/variants.yaml \
    --golden-set eval/data/multihop-rag/strat500-golden.jsonl \
    --config bm25+dense --config bm25+dense+rerank \
    --model-mode record --rerank \
    --out eval/baselines/chunk-tokens
  uv run --project eval trelis-eval report \
    eval/baselines/chunk-tokens/*/bm25+dense.jsonl \
    eval/baselines/chunk-tokens/*/bm25+dense+rerank.jsonl \
    --out-dir eval/baselines/chunk-tokens
  ```

- **Cost:** 1,618,044 embedding tokens for the 128 ingest and 1,654,136 for
  the 256 ingest. The embedding model has no entry in `eval/prices.toml`, so
  the command printed `unpriced`.
