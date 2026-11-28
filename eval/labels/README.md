# Judge label files

Committed human labels for judge calibration, one JSONL file per answer run
and labeller. A file holds a header naming the answer run, Golden Set and
sample, then one line per labelled question with question ids and booleans
only. It never holds question text, answer text or Chunk content.

Create or resume one with:

```sh
uv run --project eval trelis-eval calibrate label \
  --run eval/runs/<run-id>/dense.jsonl \
  --labels-out eval/labels/<name>.jsonl \
  --size 60 --seed 1 --labeller <name>
```

Pass it to the report with `trelis-eval report RESULTS... --labels FILE`. The
sampling, label-file schema and agreement and kappa rules are in
[../docs/metrics.md](../docs/metrics.md#judge-calibration).