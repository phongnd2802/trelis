# Ablation Matrix

Built from 5 Ablation Run results files and the price table alone: the same files, seed and price table give this report byte for byte.

- Golden Set: `eval/data/multihop-rag/strat500-golden.jsonl`
- Golden Set sha256: `01496451025b5d434d5a3a8027505e8986d5d3441012bdc232f80e3f60ead07e`
- Golden Set questions: 500
- top_k: 10
- Bootstrap: 95% confidence, 10000 resamples, seed 1

Confidence intervals are percentile bootstrap intervals over the observations each estimate uses; a Grader's interval covers its ok grades and excludes grader_error and not_applicable.

| Retrieval Config | Variant | Revision | Prompt Set Version | Chat model | Recall@5 | Recall@10 | MRR | nDCG@10 | Latency p50 (ms) | Latency p95 (ms) | Tokens | Cost per Correct Answer (USD) | Scored | Skipped | Error | Concurrency |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 985c47b | c0582c37 | deepseek-v4-flash-0731 | 0.654 [0.625, 0.682] | 0.783 [0.759, 0.806] | 0.825 [0.796, 0.853] | 0.701 [0.678, 0.724] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 985c47b | c0582c37 | deepseek-v4-flash-0731 | 0.729 [0.702, 0.754] | 0.838 [0.817, 0.858] | 0.898 [0.876, 0.919] | 0.771 [0.751, 0.790] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 985c47b | c0582c37 | deepseek-v4-flash-0731 | 0.664 [0.636, 0.691] | 0.800 [0.777, 0.823] | 0.840 [0.813, 0.866] | 0.712 [0.691, 0.733] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 985c47b | c0582c37 | deepseek-v4-flash-0731 | 0.747 [0.721, 0.772] | 0.856 [0.836, 0.875] | 0.892 [0.869, 0.913] | 0.779 [0.760, 0.797] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 985c47b | c0582c37 | deepseek-v4-flash-0731 | 0.667 [0.640, 0.693] | 0.789 [0.765, 0.812] | 0.834 [0.806, 0.861] | 0.706 [0.684, 0.729] | replayed | replayed | — | — | 441 | 59 | 0 | 1 |

Latency is reported only for live and passthrough runs: a record run mixes recorded upstream calls with replayed ones, so its latency measures neither the provider nor the replay; a replay run replays every call, and a run from before model modes is unknown, so those cells show replayed or unknown.

## Runs

| Retrieval Config | Run ID | Harness version |
| --- | --- | --- |
| bm25+dense | tokens_128 | 0.1.0 |
| bm25+dense+rerank | tokens_128 | 0.1.0 |
| bm25+dense | tokens_256 | 0.1.0 |
| bm25+dense+rerank | tokens_256 | 0.1.0 |
| bm25+dense | tokens_512 | 0.1.0 |

## Slices

### comparison_query

167 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.692 [0.643, 0.738] | 0.826 [0.788, 0.864] | 0.802 [0.755, 0.848] | 0.715 [0.677, 0.752] | 167 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.796 [0.755, 0.835] | 0.883 [0.851, 0.914] | 0.905 [0.870, 0.937] | 0.806 [0.773, 0.837] | 167 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.712 [0.666, 0.758] | 0.842 [0.805, 0.878] | 0.837 [0.792, 0.879] | 0.734 [0.697, 0.769] | 167 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.812 [0.772, 0.851] | 0.896 [0.864, 0.924] | 0.913 [0.878, 0.946] | 0.811 [0.782, 0.839] | 167 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.719 [0.673, 0.763] | 0.829 [0.787, 0.867] | 0.839 [0.793, 0.883] | 0.736 [0.699, 0.773] | 167 |

### inference_query

160 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.584 [0.543, 0.624] | 0.725 [0.688, 0.761] | 0.847 [0.803, 0.889] | 0.669 [0.635, 0.703] | 160 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.619 [0.576, 0.661] | 0.781 [0.744, 0.817] | 0.884 [0.845, 0.920] | 0.716 [0.683, 0.749] | 160 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.591 [0.552, 0.630] | 0.740 [0.704, 0.774] | 0.851 [0.807, 0.892] | 0.676 [0.644, 0.708] | 160 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.648 [0.606, 0.690] | 0.803 [0.769, 0.834] | 0.858 [0.817, 0.896] | 0.726 [0.693, 0.757] | 160 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.586 [0.551, 0.623] | 0.727 [0.689, 0.764] | 0.828 [0.783, 0.871] | 0.655 [0.621, 0.688] | 160 |

### null_query

59 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |

### temporal_query

114 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.696 [0.633, 0.756] | 0.800 [0.754, 0.844] | 0.826 [0.766, 0.883] | 0.725 [0.676, 0.773] | 114 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.784 [0.737, 0.829] | 0.851 [0.811, 0.889] | 0.910 [0.867, 0.948] | 0.797 [0.759, 0.832] | 114 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.696 [0.642, 0.750] | 0.823 [0.779, 0.864] | 0.829 [0.775, 0.881] | 0.730 [0.686, 0.774] | 114 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.789 [0.747, 0.832] | 0.871 [0.835, 0.905] | 0.907 [0.866, 0.945] | 0.806 [0.771, 0.841] | 114 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.705 [0.645, 0.762] | 0.817 [0.775, 0.860] | 0.835 [0.776, 0.888] | 0.733 [0.688, 0.778] | 114 |

### hops-0

59 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | n/a | n/a | n/a | n/a | 0 |

### hops-2

231 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.777 [0.738, 0.814] | 0.868 [0.838, 0.898] | 0.878 [0.843, 0.911] | 0.783 [0.754, 0.811] | 231 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.859 [0.829, 0.890] | 0.926 [0.903, 0.948] | 0.922 [0.894, 0.948] | 0.850 [0.825, 0.875] | 231 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.777 [0.740, 0.814] | 0.898 [0.872, 0.924] | 0.882 [0.848, 0.913] | 0.792 [0.765, 0.817] | 231 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.874 [0.846, 0.903] | 0.944 [0.922, 0.963] | 0.934 [0.909, 0.957] | 0.857 [0.836, 0.877] | 231 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.792 [0.758, 0.827] | 0.883 [0.855, 0.911] | 0.878 [0.843, 0.911] | 0.790 [0.761, 0.818] | 231 |

### hops-3

149 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.550 [0.506, 0.597] | 0.723 [0.685, 0.761] | 0.761 [0.704, 0.815] | 0.629 [0.589, 0.669] | 149 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.633 [0.595, 0.671] | 0.763 [0.727, 0.799] | 0.887 [0.846, 0.923] | 0.707 [0.676, 0.738] | 149 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.575 [0.535, 0.613] | 0.707 [0.669, 0.745] | 0.791 [0.740, 0.840] | 0.636 [0.599, 0.674] | 149 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.640 [0.600, 0.680] | 0.776 [0.743, 0.810] | 0.866 [0.824, 0.907] | 0.715 [0.681, 0.748] | 149 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.541 [0.501, 0.582] | 0.698 [0.655, 0.740] | 0.775 [0.721, 0.825] | 0.619 [0.581, 0.656] | 149 |

### hops-4

61 questions

| Retrieval Config | Variant | Recall@5 | Recall@10 | MRR | nDCG@10 | Scored |
| --- | --- | --- | --- | --- | --- | --- |
| bm25+dense | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.439 [0.393, 0.484] | 0.607 [0.557, 0.656] | 0.780 [0.702, 0.854] | 0.565 [0.516, 0.613] | 61 |
| bm25+dense+rerank | tokens_128 (strategy=auto, chunk_size=128, chunk_overlap=20, merge_peers=true, min_chunk_size=32, parent_child=false, parent_chunk_size=2048) | 0.467 [0.410, 0.529] | 0.684 [0.627, 0.742] | 0.837 [0.766, 0.903] | 0.627 [0.576, 0.678] | 61 |
| bm25+dense | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.451 [0.402, 0.496] | 0.656 [0.607, 0.705] | 0.803 [0.725, 0.878] | 0.596 [0.551, 0.642] | 61 |
| bm25+dense+rerank | tokens_256 (strategy=auto, chunk_size=256, chunk_overlap=40, merge_peers=true, min_chunk_size=64, parent_child=false, parent_chunk_size=2048) | 0.525 [0.471, 0.582] | 0.717 [0.668, 0.762] | 0.794 [0.721, 0.866] | 0.639 [0.588, 0.688] | 61 |
| bm25+dense | tokens_512 (strategy=auto, chunk_size=512, chunk_overlap=80, merge_peers=true, min_chunk_size=128, parent_child=false, parent_chunk_size=2048) | 0.500 [0.455, 0.545] | 0.656 [0.602, 0.709] | 0.814 [0.742, 0.881] | 0.601 [0.553, 0.649] | 61 |

## Failure Attribution

No answer Ablation Run in this report, so there is nothing to attribute.
