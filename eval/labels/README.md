# Judge label files

Committed human labels for Judge Calibration, one JSONL file per answer run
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

Store it under the Judge Fingerprints with:

```sh
uv run --project eval trelis-eval calibrate store \
  --labels eval/labels/<name>.jsonl
```

Every `(grader, fingerprint, labels sha256)` is upserted into
`eval/judges/calibration.jsonl`; an older run whose model and Grader major
match the current spec is marked `inferred`. Pass the label file to the
report with `trelis-eval report RESULTS... --labels FILE`; the report also
reads the stored calibration for its Judges table. The sampling, label-file
schema and agreement and kappa rules are in
[../docs/metrics.md](../docs/metrics.md#judge-calibration).