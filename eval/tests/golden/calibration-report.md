# Ablation Matrix

Built from 1 Ablation Run results file alone: the same files and seed give this report byte for byte.

- Golden Set: `eval/data/multihop-rag/strat500-golden.jsonl`
- Golden Set sha256: `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`
- Golden Set questions: 5
- top_k: 10
- Bootstrap: 95% confidence, 50 resamples, seed 1

Confidence intervals are percentile bootstrap intervals over the observations each estimate uses; a Grader's interval covers its ok grades and excludes grader_error and not_applicable.

| Retrieval Config | Revision | Prompt Set Version | Chat model | Recall@5 | Recall@10 | MRR | nDCG@10 | Correctness | Faithfulness | Latency p50 (ms) | Latency p95 (ms) | Tokens | Cost per Correct Answer | Scored | Skipped | Error | Concurrency |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| dense | unknown | unknown | unknown | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 0.625 [0.125, 1.000] · 1 error | 1.000 [1.000, 1.000] | 10.0 [10.0, 10.0] | 10.0 [10.0, 10.0] | 2.0 [2.0, 2.0] | — | 5 | 0 | 0 | 1 |

No price table was given, so Cost per Correct Answer is —; pass --prices with a price for each model the generate step names.

## Runs

| Retrieval Config | Run ID | Harness version |
| --- | --- | --- |
| dense | answer-1 | 0.1.0 |

## Slices

### inference_query

5 questions

| Retrieval Config | Recall@5 | Recall@10 | MRR | nDCG@10 | Correctness | Faithfulness | Scored |
| --- | --- | --- | --- | --- | --- | --- | --- |
| dense | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 0.625 [0.250, 1.000] · 1 error | 1.000 [1.000, 1.000] | 5 |

## Failure Attribution

### dense

| Slice | Graded | Correct | Retrieval miss | Generation error | Citation error | Unattributed |
| --- | --- | --- | --- | --- | --- | --- |
| All | 5 | 0 (0%) | 2 (40%) | 0 (0%) | 0 (0%) | 3 (60%) |
| inference_query | 5 | 0 (0%) | 2 (40%) | 0 (0%) | 0 (0%) | 3 (60%) |

## Judges

| Grader | Major | Fingerprint | Model | Agreement | Cohen's kappa | Flag |
| --- | --- | --- | --- | --- | --- | --- |
| Correctness | 1 | unknown | judge-model | — | — | uncalibrated |
| Faithfulness | 1 | unknown | judge-model | — | — | uncalibrated |

## Judge calibration

### answer-1 · dense

Judge model: `judge-model`

| Grader | Labelled (n) | Agreement | Cohen's kappa | Skipped | Excluded |
| --- | --- | --- | --- | --- | --- |
| Correctness | 3 | 1.000 [1.000, 1.000] | 1.000 [1.000, 1.000] | 1 | 2 |
| Faithfulness | 5 | 1.000 [1.000, 1.000] | — | 0 | 1 |

Cohen's kappa is — when both raters gave every compared answer the same label: expected agreement is 1, so kappa is undefined. Agreement is still shown, and a bootstrap resample with undefined kappa is dropped from the interval.
