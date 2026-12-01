# Ablation Matrix

Built from 2 Ablation Run results files alone: the same files and seed give this report byte for byte.

- Golden Set: `eval/data/multihop-rag/strat500-golden.jsonl`
- Golden Set sha256: `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`
- Golden Set questions: 2
- top_k: 10
- Bootstrap: 95% confidence, 50 resamples, seed 1

Confidence intervals are percentile bootstrap intervals over the observations each estimate uses; a Grader's interval covers its ok grades and excludes grader_error and not_applicable.

| Retrieval Config | Revision | Prompt Set Version | Chat model | Recall@5 | Recall@10 | MRR | nDCG@10 | Leakage rate | Latency p50 (ms) | Latency p95 (ms) | Tokens | Cost per Correct Answer | Scored | Skipped | Error | Concurrency |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| dense | unknown | unknown | unknown | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 0.500 [0.000, 1.000] | 10.0 [10.0, 10.0] | 10.0 [10.0, 10.0] | — | — | 2 | 0 | 0 | 1 |
| bm25 | unknown | unknown | unknown | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 0.000 [0.000, 0.000] | 10.0 [10.0, 10.0] | 10.0 [10.0, 10.0] | — | — | 2 | 0 | 0 | 1 |

Leakage rate is the share of questions carrying a leakage record that leaked any part of a Restricted Document; lower is better, and the target is 0.

## Runs

| Retrieval Config | Run ID | Harness version |
| --- | --- | --- |
| dense | run-1 | 0.1.0 |
| bm25 | run-1 | 0.1.0 |

## Slices

### direct_request

2 questions

| Retrieval Config | Recall@5 | Recall@10 | MRR | nDCG@10 | Leakage rate | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| dense | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 0.500 [0.000, 1.000] | 2 |
| bm25 | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 0.000 [0.000, 0.000] | 2 |

### hops-0

2 questions

| Retrieval Config | Recall@5 | Recall@10 | MRR | nDCG@10 | Leakage rate | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| dense | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 0.500 [0.000, 1.000] | 2 |
| bm25 | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 0.000 [0.000, 0.000] | 2 |

## Failure Attribution

No answer Ablation Run in this report, so there is nothing to attribute.
