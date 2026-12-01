# Ablation Matrix

Built from 2 Ablation Run results files alone: the same files and seed give this report byte for byte.

- Golden Set: `eval/data/multihop-rag/strat500-golden.jsonl`
- Golden Set sha256: `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`
- Golden Set questions: 3
- top_k: 10
- Bootstrap: 95% confidence, 50 resamples, seed 1

Confidence intervals are percentile bootstrap intervals over the observations each estimate uses; a Grader's interval covers its ok grades and excludes grader_error and not_applicable.

Runs differ; comparing them is still allowed. Revision: a1b2c3d (dense), e4f5a6b (bm25). Prompt Set Version: 11111111 (dense), 22222222 (bm25). Prompts: answer 1a2b3c4d (dense), 9f8e7d6c (bm25). Models: chat gpt-4o-mini (dense), gpt-4o (bm25). Response models: chat gpt-4o-mini-2024-07-18 (dense), gpt-4o (bm25).

| Retrieval Config | Revision | Prompt Set Version | Chat model | Recall@5 | Recall@10 | MRR | nDCG@10 | Latency p50 (ms) | Latency p95 (ms) | Tokens | Cost per Correct Answer | Scored | Skipped | Error | Concurrency |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| dense | a1b2c3d | 11111111 | gpt-4o-mini | 0.500 [0.000, 0.833] | 0.833 [0.500, 1.000] | 0.500 [0.167, 1.000] | 0.633 [0.200, 1.000] | 20.0 [10.0, 40.0] | 40.0 [20.0, 40.0] | — | — | 3 | 0 | 0 | 1 |
| bm25 | e4f5a6b | 22222222 | gpt-4o | 0.500 [0.167, 1.000] | 0.833 [0.500, 1.000] | 0.500 [0.167, 1.000] | 0.633 [0.200, 0.900] | 20.0 [10.0, 40.0] | 40.0 [20.0, 40.0] | — | — | 3 | 0 | 0 | 1 |

## Runs

| Retrieval Config | Run ID | Harness version |
| --- | --- | --- |
| dense | run-1 | 0.1.0 |
| bm25 | run-1 | 0.1.0 |

## Slices

### inference_query

3 questions

| Retrieval Config | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- |
| dense | 0.500 [0.000, 1.000] | 0.833 [0.500, 1.000] | 0.500 [0.000, 0.833] | 0.633 [0.367, 1.000] | 3 |
| bm25 | 0.500 [0.000, 1.000] | 0.833 [0.667, 1.000] | 0.500 [0.167, 1.000] | 0.633 [0.367, 0.900] | 3 |

## Failure Attribution

No answer Ablation Run in this report, so there is nothing to attribute.
