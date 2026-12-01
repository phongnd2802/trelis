# Ablation Matrix

Built from 4 Ablation Run results files and the price table alone: the same files, seed and price table give this report byte for byte.

- Golden Set: `eval/data/multihop-rag/strat500-golden.jsonl`
- Golden Set sha256: `01496451025b5d434d5a3a8027505e8986d5d3441012bdc232f80e3f60ead07e`
- Golden Set questions: 500
- top_k: 10
- Bootstrap: 95% confidence, 10000 resamples, seed 1

Confidence intervals are percentile bootstrap intervals over the observations each estimate uses; a Grader's interval covers its ok grades and excludes grader_error and not_applicable.

| Retrieval Config | Variant | Revision | Prompt Set Version | Chat model | Recall@5 | Recall@10 | MRR | nDCG@10 | Latency p50 (ms) | Latency p95 (ms) | Tokens | Cost per Correct Answer (USD) | Scored | Skipped | Error | Concurrency |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | a7610f8 | c0582c37 | deepseek-v4-flash-0731 | 0.664 [0.635, 0.693] | 0.804 [0.781, 0.827] | 0.831 [0.802, 0.858] | 0.713 [0.691, 0.735] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | a7610f8 | c0582c37 | deepseek-v4-flash-0731 | 0.734 [0.708, 0.759] | 0.835 [0.814, 0.855] | 0.890 [0.867, 0.911] | 0.770 [0.750, 0.790] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | a7610f8 | c0582c37 | deepseek-v4-flash-0731 | 0.666 [0.637, 0.695] | 0.807 [0.784, 0.829] | 0.829 [0.801, 0.857] | 0.713 [0.691, 0.736] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | a7610f8 | c0582c37 | deepseek-v4-flash-0731 | 0.734 [0.708, 0.759] | 0.835 [0.815, 0.855] | 0.890 [0.867, 0.912] | 0.770 [0.750, 0.789] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |

Latency is reported only for live and passthrough runs: a record run mixes recorded upstream calls with replayed ones, so its latency measures neither the provider nor the replay; a replay run replays every call, and a run from before model modes is unknown, so those cells show replayed or unknown.

## Runs

| Retrieval Config | Run ID | Harness version |
| --- | --- | --- |
| bm25+dense | merge_off | 0.1.0 |
| bm25+dense+rerank | merge_off | 0.1.0 |
| bm25+dense | merge_on | 0.1.0 |
| bm25+dense+rerank | merge_on | 0.1.0 |

## Slices

### comparison_query

167 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.711 [0.663, 0.757] | 0.843 [0.805, 0.879] | 0.838 [0.793, 0.882] | 0.737 [0.701, 0.772] | 167 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.803 [0.765, 0.841] | 0.891 [0.860, 0.921] | 0.915 [0.881, 0.946] | 0.818 [0.787, 0.848] | 167 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.712 [0.663, 0.759] | 0.854 [0.816, 0.889] | 0.835 [0.789, 0.880] | 0.741 [0.704, 0.776] | 167 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.803 [0.764, 0.841] | 0.889 [0.858, 0.920] | 0.915 [0.881, 0.946] | 0.817 [0.785, 0.847] | 167 |

### inference_query

160 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.592 [0.547, 0.635] | 0.761 [0.727, 0.796] | 0.833 [0.787, 0.876] | 0.679 [0.647, 0.711] | 160 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.622 [0.580, 0.665] | 0.765 [0.729, 0.799] | 0.858 [0.815, 0.898] | 0.701 [0.667, 0.734] | 160 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.593 [0.549, 0.635] | 0.756 [0.720, 0.791] | 0.833 [0.787, 0.877] | 0.677 [0.645, 0.709] | 160 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.620 [0.578, 0.663] | 0.763 [0.728, 0.797] | 0.858 [0.815, 0.898] | 0.700 [0.666, 0.733] | 160 |

### null_query

59 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |

### temporal_query

114 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.697 [0.639, 0.754] | 0.807 [0.757, 0.852] | 0.816 [0.756, 0.876] | 0.726 [0.674, 0.775] | 114 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.791 [0.746, 0.835] | 0.852 [0.813, 0.889] | 0.898 [0.854, 0.940] | 0.799 [0.759, 0.837] | 114 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.702 [0.642, 0.759] | 0.807 [0.757, 0.852] | 0.814 [0.752, 0.873] | 0.723 [0.672, 0.772] | 114 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.791 [0.746, 0.835] | 0.857 [0.820, 0.892] | 0.899 [0.855, 0.939] | 0.800 [0.762, 0.836] | 114 |

### hops-0

59 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |

### hops-2

231 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.794 [0.758, 0.831] | 0.890 [0.859, 0.918] | 0.885 [0.849, 0.917] | 0.798 [0.769, 0.825] | 231 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.864 [0.833, 0.892] | 0.929 [0.905, 0.950] | 0.931 [0.905, 0.955] | 0.857 [0.832, 0.880] | 231 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.799 [0.762, 0.833] | 0.896 [0.866, 0.924] | 0.883 [0.848, 0.915] | 0.800 [0.771, 0.827] | 231 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.864 [0.833, 0.892] | 0.931 [0.909, 0.952] | 0.932 [0.905, 0.956] | 0.857 [0.833, 0.880] | 231 |

### hops-3

149 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.553 [0.506, 0.600] | 0.729 [0.691, 0.767] | 0.758 [0.704, 0.813] | 0.628 [0.589, 0.666] | 149 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.633 [0.595, 0.673] | 0.754 [0.720, 0.787] | 0.858 [0.816, 0.898] | 0.698 [0.665, 0.730] | 149 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.555 [0.508, 0.602] | 0.729 [0.689, 0.767] | 0.755 [0.699, 0.809] | 0.626 [0.587, 0.664] | 149 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.633 [0.593, 0.671] | 0.752 [0.718, 0.785] | 0.858 [0.816, 0.898] | 0.697 [0.664, 0.729] | 149 |

### hops-4

61 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.443 [0.389, 0.500] | 0.664 [0.619, 0.709] | 0.803 [0.720, 0.880] | 0.600 [0.556, 0.644] | 61 |
| bm25+dense+rerank | merge_off (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=false, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.492 [0.434, 0.549] | 0.680 [0.627, 0.734] | 0.811 [0.731, 0.884] | 0.621 [0.570, 0.671] | 61 |
| bm25+dense | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.434 [0.381, 0.488] | 0.656 [0.607, 0.701] | 0.806 [0.726, 0.881] | 0.598 [0.552, 0.643] | 61 |
| bm25+dense+rerank | merge_on (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.488 [0.430, 0.549] | 0.676 [0.623, 0.730] | 0.811 [0.733, 0.884] | 0.618 [0.569, 0.669] | 61 |

## Failure Attribution

No answer Ablation Run in this report, so there is nothing to attribute.
