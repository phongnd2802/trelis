# Ablation Matrix

Built from 2 Ablation Run results files and the price table alone: the same files, seed and price table give this report byte for byte.

- Golden Set: `eval/data/multihop-rag/strat500-golden.jsonl`
- Golden Set sha256: `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`
- Golden Set questions: 2
- top_k: 10
- Bootstrap: 95% confidence, 50 resamples, seed 1

Confidence intervals are percentile bootstrap intervals over the observations each estimate uses; a Grader's interval covers its ok grades and excludes grader_error and not_applicable.

| Retrieval Config | Revision | Prompt Set Version | Chat model | Recall@5 | Recall@10 | MRR | nDCG@10 | Recall (all sources) | Correctness | Steps | Tool calls | Max steps | Latency p50 (ms) | Latency p95 (ms) | Tokens | Cost per Correct Answer (USD) | Scored | Skipped | Error | Concurrency |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| dense | unknown | unknown | unknown | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | — | 0.500 [0.000, 1.000] | — | — | — | 10.0 [10.0, 10.0] | 10.0 [10.0, 10.0] | 12.0 [12.0, 12.0] | 8.000e-05 [4.000e-05, ∞] | 2 | 0 | 0 | 1 |
| agent:dense | unknown | unknown | unknown | — | — | — | — | 0.500 [0.000, 1.000] | 0.500 [0.000, 1.000] | 1.5 [1.0, 2.0] | 0.5 [0.0, 1.0] | 0.500 [0.000, 1.000] | 10.0 [10.0, 20.0] | 20.0 [10.0, 20.0] | 12.0 [12.0, 12.0] | 8.000e-05 [4.000e-05, ∞] | 2 | 0 | 0 | 1 |

An Agent Answer's sources are not a ranked list, so its row shows Recall over all sources, counting each relevant Document once, and shows — for Recall@5, Recall@10, MRR and nDCG@10. Steps and Tool calls are the mean agent_step and tool_call trace steps per scored answer; Max steps is the share whose finish_reason is max_steps.

Cost covers every chat call the answer made, as Trelis's debug usage reports: a Pipeline Answer's generate call and the query rewrite, decomposition and HyDE calls its retrieval makes; an Agent Answer's agent_step calls and the retrieval calls its chunk_search tool makes. Embedding, rerank and the judge are not included.

## Runs

| Retrieval Config | Run ID | Harness version |
| --- | --- | --- |
| dense | run-1 | 0.1.0 |
| agent:dense | agent-1 | 0.1.0 |

## Slices

### inference_query

2 questions

| Retrieval Config | Recall@5 | Recall@10 | MRR | nDCG@10 | Recall (all sources) | Correctness | Scored |
| --- | --- | --- | --- | --- | --- | --- | --- |
| dense | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | — | 0.500 [0.000, 1.000] | 2 |
| agent:dense | — | — | — | — | 0.500 [0.000, 1.000] | 0.500 [0.000, 1.000] | 2 |

## Failure Attribution

### dense

| Slice | Graded | Correct | Retrieval miss | Generation error | Citation error | Unattributed |
| --- | --- | --- | --- | --- | --- | --- |
| All | 2 | 0 (0%) | 1 (50%) | 0 (0%) | 0 (0%) | 1 (50%) |
| inference_query | 2 | 0 (0%) | 1 (50%) | 0 (0%) | 0 (0%) | 1 (50%) |

### agent:dense

| Slice | Graded | Correct | Retrieval miss | Generation error | Citation error | Unattributed |
| --- | --- | --- | --- | --- | --- | --- |
| All | 2 | 0 (0%) | 1 (50%) | 0 (0%) | 0 (0%) | 1 (50%) |
| inference_query | 2 | 0 (0%) | 1 (50%) | 0 (0%) | 0 (0%) | 1 (50%) |

## Judges

| Grader | Major | Fingerprint | Model | Agreement | Cohen's kappa | Flag |
| --- | --- | --- | --- | --- | --- | --- |
| Correctness | 1 | unknown | judge-model | — | — | uncalibrated |
