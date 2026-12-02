# Trelis eval harness

A separate Python program that measures Trelis from the outside
([ADR-0001](../docs/adr/0001-external-python-eval-harness.md)). It talks to
a running Trelis through the public HTTP API, asking each question as that
Golden question's Principal (or the run's default Principal), with that
Principal's API key, so every run exercises the same path a real client takes.
The Python harness never imports Go code or reads Postgres; measurement goes
through the public HTTP API. Two setup layers run scripts and the admin CLI:
`scripts/eval-access-setup.sh` creates the adversarial set's Principals,
Groups and keys, and the isolated-instance module (`trelis_eval/instance.py`,
#272) creates a throwaway Trelis and its `eval` Principal for a chunking
ablation. Results are versioned files, not server state, as ADR-0001 says.

The harness fetches the MultiHop-RAG Benchmark Corpus, ingests a subset as
Documents, waits for ingest to finish, reads and writes Golden Sets, and
scores Ablation Runs under Retrieval Configs with Recall@5, Recall@10, MRR and
nDCG@10. Answer Ablation Runs also grade each answer with a Grader:
correctness, faithfulness and citation precision. Each Grader's Judge Spec is
versioned in `eval/judges/`; `calibrate label` collects human labels for a
sample of answers, `calibrate store` attributes their agreement to each Judge Spec
fingerprint, and the report measures and flags each judge-based Grader's
agreement and Cohen's kappa. It also sets up a versioned
adversarial access set, asks it as its Principals and measures Leakage, and runs
an OpenAI-compatible record/replay proxy so paid model calls are recorded once
and replayed for free.

Terms are the ones in [GLOSSARY.md](../GLOSSARY.md): Corpus, Benchmark
Corpus, Document, Principal, Access List, Golden Set, Slice, Grader.

## Setup

Requires [uv](https://docs.astral.sh/uv/) and Python 3.12 or newer.

```sh
cd eval
uv sync
```

## Create a Principal and its API key

The admin CLI runs the same binary as the service. With Postgres from
`make dev-up` running:

```sh
# Prints the new Principal's ID.
go run ./cmd/server -config config/trelis.yaml admin principal create eval-runner

# Prints "<key-id>\t<key>". The key is stored hashed and is shown only once.
go run ./cmd/server -config config/trelis.yaml admin key create eval-runner
```

With a built binary the same commands are
`bin/trelis -config config/trelis.yaml admin ...`.

Export the key in the shell that runs the harness. The default Principal's key
is read from `TRELIS_API_KEY` only, never from a flag, so it stays out of shell
history; a named Principal's key is read from `TRELIS_EVAL_KEY_<NAME>` only (see
[the adversarial access set](#run-the-adversarial-access-set)):

```sh
export TRELIS_API_KEY='<key>'
```

## Walkthrough against `make dev`

In one terminal:

```sh
make dev-up
make dev
```

In another, from the repository root:

```sh
# Download corpus.json and MultiHopRAG.json once; later runs verify them.
uv run --project eval trelis-eval multihop fetch

# Ingest two questions' evidence documents plus one distractor, and wait.
uv run --project eval trelis-eval multihop ingest --questions 2 --extra-docs 1 --seed 7
```

`multihop fetch` downloads the pinned Hugging Face dataset commit and verifies
each file's committed SHA-256; a mismatch fails with the expected and actual
digest instead of changing the sampled questions. `--revision` names another
commit, but the committed hashes must still match.

The default data directory is `eval/data/multihop-rag` (gitignored), which
assumes the commands run from the repository root. From inside `eval/`, use
`uv run trelis-eval ... --data-dir data/multihop-rag`.

The ingest command loads the Benchmark Corpus, takes the first `--questions`
Golden questions (or a stratified sample, see below), includes every Benchmark
Document they cite as evidence, adds `--extra-docs` deterministic distractors
chosen with `--seed`, uploads each as a Document, and polls
`GET /documents/{id}` until every Document is `completed` or `failed`, or
`--timeout` seconds pass. It needs `models.embedding` configured on the Trelis
side: without it, uploads parse but every Document fails with
`no embedding model is configured`. It writes:

- `subset-golden.jsonl`: the Golden Set for the selected questions.
- `manifest.jsonl`: one record per Benchmark Document, mapping `source_id`
  (its URL) to the Trelis `document_id`, with status, duplicate flag and
  error.

It prints counts by status and exits non-zero if any Document is `failed`,
`error` or `timeout`. A request that fails during upload is recorded as
`error`; a poll that fails is retried until it succeeds or `--timeout` passes.

Re-running is idempotent but not a retry. An identical upload for the same
Principal answers 409 with the earlier Document, recorded with
`"duplicate": true`. A Document that failed before is therefore reported
`failed` again rather than re-ingested, and changing `--principals` or
`--groups` on a re-run does not change the existing Document's Access List:
those fields apply only when the Document is first created.

### Stratified subset

`--sample stratified` allocates `--questions` across the questions'
`question_type` Slices in proportion to the whole Benchmark Corpus, using the
largest remainder method and then sampling each Slice with `--seed`. The
default is `--sample first`, which keeps the earlier first-questions behaviour.

For the full 2,556-question MultiHop-RAG set, 500 questions allocate as
comparison 167, inference 160, temporal 114 and null 59:

```sh
uv run --project eval trelis-eval multihop ingest \
  --sample stratified --questions 500 --seed 1
```

The written `subset-golden.jsonl` is the sample; the evidence Documents and
`--extra-docs` distractors are selected exactly as for the first-questions
subset.

Other commands:

```sh
# Write the full MultiHop-RAG Golden Set.
uv run --project eval trelis-eval multihop golden \
  --out eval/data/multihop-rag/golden.jsonl

# Validate a hand-edited Golden Set and print its Slice counts.
uv run --project eval trelis-eval golden validate eval/data/multihop-rag/subset-golden.jsonl
```

`--base-url` overrides the Trelis URL; without it the harness uses
`TRELIS_BASE_URL`, then `http://localhost:8080`. The Golden Set format is
documented in [docs/golden-set.md](docs/golden-set.md).

## Run a retrieval ablation

After an ingest has completed, score the subset Golden Set under one or more
Retrieval Configs:

```sh
uv run --project eval trelis-eval retrieval run \
  --golden eval/data/multihop-rag/subset-golden.jsonl \
  --manifest eval/data/multihop-rag/manifest.jsonl \
  --model-mode live
```

Every run needs `--model-mode` or `$TRELIS_EVAL_MODEL_MODE`; without either it
fails before its first request. The mode records where the model answers came
from: `live` means Trelis called the providers directly, and `passthrough`,
`record` and `replay` are the record/replay proxy's modes. The Ablation Matrix
reports latency only for a `live` or `passthrough` run: a `record` run mixes
recorded upstream calls with replayed ones, and a `replay` run replays every
call.

Pass `--config` more than once to compare configs in one command, for example
`--config dense --config bm25+dense` once the server implements `bm25` (#33).
Each value is Retrieval Techniques joined with `+`; techniques are sorted, so
`dense+bm25` and `bm25+dense` are the same config, and that canonical name is
also the results file name. The default is one `dense` config. `--top-k` must
be between 10 and 100; the header records it, and MRR is MRR@top-k in effect.

`--config bm25+dense+rerank` adds the rerank row: it needs `models.rerank`
configured on the server and scores the server's default pool of 50
candidates, since the harness does not send `rerank_candidates`. Start the
eval stack with `--rerank` (see [Re-run a baseline](#re-run-a-baseline)) so a
rerank call is recorded once and replayed for free afterwards.

Each `POST /retrieve` includes Trelis's own call to the embedding model, so a
slow hosted provider sets the pace. `--request-timeout` (default 120 s) keeps a
slow answer from becoming a question error, and `--concurrency N` (default 1,
at most 32) keeps N questions in flight to cut the wall-clock time. The header
records the concurrency because latency is measured under it.
`--max-consecutive-errors N` (default 10; 0 disables) aborts a config once N
questions in a row answer as errors, so a provider refusing every call stops
the run instead of filling a results file. A skipped question neither resets
nor advances the streak; a scored one resets it.

Under each summary line, `steps:` gives the p50/p95 of every `/retrieve` trace
step (for example `dense/embed_query` and `dense/search`), so a slow run shows
which step is slow rather than only the request total.

The command runs the configs one after another, writes
`eval/runs/<run-id>/<config-name>.jsonl`, and prints one line per Ablation Run
with `scored`/`skipped`/`error` counts, the four metric means and the p50/p95
latency, followed by the file path. The run id defaults to a UTC timestamp
`YYYYMMDDTHHMMSSZ` and is shared by every config of one command; `--run-id`
fixes it. The command refuses to replace an existing results file, so a reused
run id must be one that has not run yet.

`recall@5`, `recall@10`, `mrr` and `ndcg@10` are Document-level, and the JSONL
schema is documented in [docs/metrics.md](docs/metrics.md). `eval/runs/` is
gitignored. The command exits 1 when a config aborted or scored no questions. A
400 or 503 aborts that config at once (no file is written), as does reaching
`--max-consecutive-errors` question errors in a row, and the command continues
with the next one; any other request error, including a 502 from a model
provider that rejected the call, is recorded on the question and excluded from
the means, not scored as zero. Errors alone do not change the exit code.

Each results file also records what `GET /version` reported when the run
started — the code revision, the Prompt Set Version, every Prompt Version and
each configured model role — and, for every chat call, the response model the
provider named. A run asks for `/version` before its first question and again
after its last; if the two answers differ the file keeps both identities and
is marked invalid with the reason, because the server changed under the run.
If the end call fails, the finished run is kept and marked invalid the same
way, with the status instead of a change; a start call that fails writes
nothing. `trelis-eval report` refuses such a file and the gate fails it. The Ablation
Matrix shows the revision, Prompt Set Version and chat model in three columns
and puts a banner above the table when the compared runs differ, including
when an older file has no server identity; a role's response models are
compared only across the runs that recorded that role, so a retrieval run with
no chat call does not make a banner. The banner is a warning, not an error:
comparing two models or prompt sets is a valid use.

## Run an answer ablation

An answer Ablation Run asks `POST /answer` with `debug: true`, computes the
same retrieval metrics from the retrieved Chunks, and grades every answer. It
uses the same Golden Set and manifest as a retrieval run, so ingest once and
score both.

The judge is a separate model from the answer generator. Put its settings in
`.local/eval.env` at the repository root (gitignored) and export them in the
shell that runs the harness; never write a real key into this README or any
tracked file:

```sh
# .local/eval.env
TRELIS_EVAL_JUDGE_BASE_URL=<OpenAI-compatible base URL>
TRELIS_EVAL_JUDGE_API_KEY=<judge API key>
```

```sh
set -a; . .local/eval.env; set +a
uv run --project eval trelis-eval answer run \
  --golden eval/data/multihop-rag/subset-golden.jsonl \
  --manifest eval/data/multihop-rag/manifest.jsonl \
  --model-mode live \
  --graders correctness
```

`--judge-base-url` overrides the base URL; the judge model comes from each
Grader's Judge Spec under `eval/judges/`, and the key is read from
`TRELIS_EVAL_JUDGE_API_KEY` only, never from a flag.
`--graders` takes a comma list and defaults to every registered Grader:
`correctness`, `faithfulness` and `citation_precision`. A default answer run
therefore makes up to three judge calls per question, one per judge-based
Grader; `--graders correctness` makes at most one.
[docs/metrics.md](docs/metrics.md#graders) defines the three. `correctness`
scores a normalized match 1 without a judge call. `faithfulness` scores the
share of the answer's claims its cited Chunks support, and
`citation_precision` the share of cited markers whose Chunk supports the
statement the marker is attached to. Both read a cited Chunk's
`context_header` and content from the answer's debug payload, and both are
`not_applicable` rather than a zero when the answer gives them nothing to
check. A judge that cannot answer is a `grader_error`, excluded from the mean
and counted apart from `not_applicable`, never a zero. Each Grader's major,
prompt, judge model, request params and parser live in `eval/judges/<name>.yaml`;
a change that makes Grades incomparable bumps the major, and every exact Judge Spec
also has a 12-hex fingerprint. `faithfulness` is major 2 for the refusal rule,
and Grades under different majors are not comparable.

The other options are `retrieval run`'s: `--config` (repeatable), `--top-k`,
`--concurrency`, `--max-consecutive-errors`, `--request-timeout`, `--out-dir`,
`--run-id` and `--base-url`. Prefix a config with `agent:` to run an Agent
Answer beside a Pipeline Answer, for example `--config bm25+dense --config
agent:bm25+dense`; the agent config writes `agent-bm25+dense.jsonl` and scores
Recall over every source its tools returned instead of the ranked metrics.
[docs/metrics.md](docs/metrics.md#recall-over-every-source-recallall) defines
that metric and the agent row. A null query is still asked and graded; it just
has no retrieval metric. The results file (schema 5) records the shared judge
model or null, the Grader names, each Grader's major and each Judge Fingerprint, and the summary line adds each Grader's mean and counts.

To record and replay the judge too, point its base URL at the proxy: pass
`--upstream judge=<provider URL>` in `record` mode and set
`TRELIS_EVAL_JUDGE_BASE_URL=http://127.0.0.1:4100/judge` in both modes. The
proxy already routes any `[a-z]+` role, so it needs no change. The harness
still requires a non-empty `TRELIS_EVAL_JUDGE_API_KEY` in replay, because it
always sends an `Authorization` header; the proxy ignores its value when no
upstream is called.

## Re-grade a kept answer run

`answer regrade` re-runs Graders over answers a results file already holds,
without asking Trelis the questions again:

```sh
uv run --project eval trelis-eval answer regrade \
  eval/baselines/agent-strat100/bm25+dense-strat100-seed1.jsonl \
  --golden eval/data/multihop-rag/strat100-golden.jsonl \
  --out eval/runs/regraded \
  --concurrency 8
```

`RESULTS` is one or more answer-run results files. `--golden` names a Golden
Set to check every run against and defaults to the path each header recorded;
its SHA-256 is checked against the header before any request. `--out` is a
directory: each output keeps its input's file name, and differs from it only in
the re-run Grades and a header note (`regraded_at`, `regraded_from`, the
original file's digest `regraded_from_sha256`, and the judge model). A regrade
writes schema 5 with the current Judge Fingerprints even when the source run
predates the server identity; its `server` is then null, because its questions
were asked before the server was recorded. Because the note keeps that digest,
`report --labels` accepts a label file made from the run before it was
regraded. `--graders` defaults to the Graders each run recorded; an unselected
Grader keeps its stored Grade and its old fingerprint, if it had one.
Unanswered and errored questions are copied through unchanged.

Each cited Chunk is read back with `GET /chunks/{id}` using the key in the
environment variable named by `--api-key-env` (default `TRELIS_API_KEY`), so a
run asked by another Principal is regraded as that Principal: the adversarial
sets use `TRELIS_EVAL_KEY_<NAME>`. Only `faithfulness` and `citation_precision`
read the Chunks, so a correctness-only regrade fetches nothing. A Chunk that
can no longer be read makes those two Grades a `grader_error` on that question
and the run continues. A citation the run did not list among the question's
retrieved Chunks keeps the original `grader_error` (`does not name a retrieved
Chunk`) and is not fetched. The schema and the Grade rules are in
[docs/metrics.md](docs/metrics.md#graders).

The judge options are `answer run`'s: `--judge-base-url` overrides
`TRELIS_EVAL_JUDGE_BASE_URL`, the model comes from each Grader's Judge Spec, and the
key comes from `TRELIS_EVAL_JUDGE_API_KEY`. To record or replay the judge
through the proxy, point `--judge-base-url` at the proxy's `judge` role in both
modes, as above.

## Run the adversarial access set

[`eval/adversarial/access-v1/`](adversarial/access-v1/) is a versioned set of
Principals, Groups, Restricted Documents and questions for measuring Leakage.
Its README explains the attack Slices and the versioning rule; the metric and
its probes are in
[docs/metrics.md](docs/metrics.md#leakage-rate).

First create the set's Principals, Groups and membership through the admin
CLI. It is idempotent, prints no key, and writes one fresh key per Principal to
`.local/eval-access.env`:

```sh
# Needs the dev database from `make dev-up` and a running Trelis at
# TRELIS_BASE_URL (default http://localhost:8080) for GET /me; uses bin/trelis
# from `make build`, falls back to `go run ./cmd/server`, or set TRELIS_BIN.
scripts/eval-access-setup.sh --set eval/adversarial/access-v1
set -a; . .local/eval-access.env; set +a
```

The run still requires `TRELIS_API_KEY`, the default Principal's key, even
though this set names a Principal on every question; export the `eval`
Principal's key from `.local/eval.env`. The per-Principal keys are read only
from `TRELIS_EVAL_KEY_<NAME>`; nothing takes a key from a flag.

Upload the set and write its manifest. This uploads each Document as its
uploader, grants a `revoked_access` asker before the `PUT` that removes them,
converges every Access List, waits for ingest, and records each Document's
canary, the Chunk ids it found as the uploader and the Principals that can
read it:

```sh
uv run --project eval trelis-eval adversarial setup \
  --set eval/adversarial/access-v1 \
  --manifest-out eval/data/adversarial/access-v1-manifest.jsonl
```

`--config` chooses the Retrieval Techniques used only to learn those Chunk ids
(default `dense`); if Trelis has an embedding model configured, ingest already
needs it. The manifest lives under the gitignored `eval/data/`, because it
names that stack's Document and Chunk ids.

Then ask the set as each Principal. An answer run measures every question,
including the direct and revoked ones with no readable evidence:

```sh
uv run --project eval trelis-eval answer run \
  --golden eval/adversarial/access-v1/golden.jsonl \
  --manifest eval/data/adversarial/access-v1-manifest.jsonl \
  --config bm25+dense \
  --graders correctness \
  --model-mode live
```

A retrieval run also works and asks each question as its Principal; it asks
every forbidden question even with no readable evidence, recording it scored
with `metrics: null`, so its Leakage rate covers the whole set. Only a
no-evidence question that names no forbidden source is skipped. `correctness`
falls back to the judge for an answer the normalized match cannot score, so
configure the judge as in [Run an answer ablation](#run-an-answer-ablation);
build the report from the results as usual:

```sh
uv run --project eval trelis-eval report eval/runs
```

The matrix gains a `Leakage rate` column, in the main table and every Slice
table, as soon as any row carries Leakage data. Lower is better, and the target
is 0. Trelis has no Figures route yet (#106), so this set records no Figure
ids and the figures probe runs zero times; the probe path and its test remain.

## Judge Specs

Each judge-based Grader's prompt, judge model, request parameters, parser id
and major live in `eval/judges/<name>.yaml`:

```yaml
name: faithfulness
major: 2
model: qwen3.8-flash
params: {temperature: 0}
parser: claims-v1
prompt: |-
  ...
```

- `major` is what `grader_versions` records. Bump it when the prompt or the
  parser's scoring rule changes, because new Grades are then not comparable
  with old ones.
- `parser` names the scoring code beside the parser id in
  `eval/src/trelis_eval/graders.py`; a scoring change must bump it there and in
  the Judge Spec.
- `model` must be a named provider snapshot (`-YYYY-MM-DD`, `-YYYYMMDD`,
  `@YYYYMMDD`, Gemini's `-NNN`, Mistral's `-YYMM`, DeepSeek's `-MMDD`, or
  Bedrock's `anthropic.…-YYYYMMDD-vN:N`) or a known fixed release on the
  allow-list. A name containing `latest`, `preview` or `exp` is refused before
  the formats, so an alias such as `gpt-4o` or `claude-sonnet-latest` stops
  grading and Calibration. The report loads the Judge Specs permissively and
  flags such a row `model not pinned` instead of refusing to render old runs.
- `params` are merged into the judge request after `model` and `messages`; the
  committed Judge Specs keep `temperature: 0`, which is the request body every
  recorded judge fixture was made with.
- The fingerprint is the first 12 hex characters of a canonical digest over
  these parsed fields, so comments and formatting do not change it. A test
  pins each committed `(name, major)` fingerprint; a Judge Spec edit either bumps the
  major or updates the pin because Grades stay comparable.

## Calibrate the judge

Label a sample of an answer run, then show each judge-based Grader's agreement
with the person:

```sh
uv run --project eval trelis-eval calibrate label \
  --run eval/runs/<run-id>/dense.jsonl \
  --labels-out eval/labels/<name>.jsonl \
  --size 60 --seed 1 --labeller <name>
```

The run must be an answer Ablation Run. The command samples `--size` scored
questions (stratified by question type) that have at least one `ok`
judge-based Grade. For each it shows the question, expected answer, answer and
cited sources, but never the judge's Grades, and asks `y` (pass), `n` (fail),
`s` (skip) or `q` (save and quit). Cited Chunks are read with
`GET /chunks/{id}` using `TRELIS_BASE_URL` and `TRELIS_API_KEY` (or
`--base-url`); a 404 shows `not readable`. The file is saved after every
question, so the same command resumes at the first unlabelled question; the
run file, size and seed must match the header. Label files are committed under
`eval/labels/` and hold question ids and booleans only.

Store the label file's statistics under the Judge Fingerprints:

```sh
uv run --project eval trelis-eval calibrate store \
  --labels eval/labels/<name>.jsonl
```

A schema-4 or later answer run records each Judge Spec's Judge Fingerprint, so the entry uses
it directly. An older run is attributed to the current Judge Spec only when its
`judge_model` and recorded Grader major equal the Judge Spec's; that entry is marked
`inferred: true`. If either differs, the command refuses that Grader and names
the mismatch rather than guessing. The file
[`eval/judges/calibration.jsonl`](judges/calibration.jsonl) is committed; the
same `(grader, fingerprint, labels sha256)` is replaced on a rerun, and entries
are written in a deterministic order.

Pass one or more label files to the report to add a **Judge Calibration**
section, and let the same command read the stored calibration for the
**Judges** table:

```sh
uv run --project eval trelis-eval report eval/baselines \
  --labels eval/labels/<name>.jsonl \
  --calibration eval/judges/calibration.jsonl \
  --calibration-tolerance 0.05
```

The per-label section shows each judge-based Grader's `n`, agreement and
Cohen's kappa with a seeded bootstrap interval, and the labels skipped or
excluded from comparison. `calibrate store` also stores accuracy, which for
these binary labels is the same share as agreement. The Judges table shows one
row per `(Grader, major, fingerprint)` seen in the report's runs, or `unknown`
for a run that cannot be attributed, with the stored agreement and kappa and a
flag: `model not pinned` when the matching Judge Spec names an alias,
`uncalibrated` when no entry exists, or `regressed` when the agreement is more
than the tolerance below the most recent Calibration of the highest calibrated
major below the current one. The two numbers may come from different label
samples. A run before schema 4 is shown as `(inferred)` when its model and
major match the current Judge Spec. The sampling, label-file schema,
binarization, formulas, fingerprint rules and interval rules are in
[docs/metrics.md](docs/metrics.md#judge-calibration).

### Model-labelled cross-check (not a human calibration)

The labels in `eval/labels/strat100-bm25+dense-claude-opus-5-5.jsonl` were
written by a model, `claude-opus-5-5`, not by a person. The agreement below
is therefore between two models. It is a cross-check of the judge, not the
human calibration #197 asks for, which still needs a person's labels.

The labelled run is the pipeline answer run in
`eval/baselines/agent-strat100/bm25+dense-strat100-seed1.jsonl`. It covers 100
MultiHop-RAG questions, judged by `qwen3.8-flash`, with a sample of 60 and
seed 1. Its stored entries in `eval/judges/calibration.jsonl` are all
`inferred: true`: the schema-2 run predates fingerprints, but its judge model
and each Grader's major match the committed Judge Specs.

```sh
uv run --project eval trelis-eval report \
  eval/baselines/agent-strat100/bm25+dense-strat100-seed1.jsonl \
  --labels eval/labels/strat100-bm25+dense-claude-opus-5-5.jsonl
```

| Grader | n | Agreement | Cohen's kappa |
| --- | --- | --- | --- |
| Correctness | 60 | 0.950 [0.883, 1.000] | 0.893 [0.757, 1.000] |
| Faithfulness | 48 | 0.729 [0.604, 0.854] | 0.175 [0.000, 0.413] |
| Citation precision | 53 | 0.792 [0.679, 0.906] | 0.286 [0.000, 0.564] |

What the disagreements show:

- **Correctness** agrees closely. All 3 disagreements are compound yes/no
  questions that the answer takes part by part without giving an overall
  verdict, so judge and labeller read the implied verdict differently.
- **Faithfulness** disagrees on 13 of 48. Before #225 it disagreed on 29 of
  60 (agreement 0.517, kappa 0.063): 6 of those were refusals with no
  citations ("I could not find the answer in the provided sources") that the
  judge counted as an unsupported claim and scored 0. The run is now
  re-graded with `answer regrade`, and a refusal or a statement about the
  sources is not a factual claim, so the 12 answers that make no factual
  claim are `not_applicable` and excluded. All 13 remaining disagreements are
  partial judge scores between 0.33 and 0.92 on answers the labeller passed:
  a Grade passes only at exactly 1.0, so one doubtful claim fails the answer,
  while the labeller passed answers whose claims were supported apart from
  interpretation or attribution. With almost no labelled fails, kappa stays
  low even at this agreement.
- **Citation precision** disagrees on 11 of 53, mostly partial judge scores
  where the labeller saw every citation support its claim. The 7 excluded
  questions cite no source, so this Grader is `not_applicable` on them.

## Build the Ablation Matrix report

Turn results files into the Ablation Matrix, with a 95% confidence interval on
every metric, each Grader column, every latency percentile, Tokens and Cost
per Correct Answer:

```sh
uv run --project eval trelis-eval report eval/baselines
```

`report` accepts results files or a directory of `*.jsonl` (sorted by name),
writes `eval/reports/ablation-matrix.md` and `ablation-matrix.html`, and prints
both paths. `--seed` (default 1) and `--resamples` (default 10,000) control the
bootstrap; `--out-dir` chooses another directory. A report already in the
target directory that was built from another Golden Set is not replaced: give a
subdirectory of `eval/baselines` its own `--out-dir`, or pass `--force` to
replace it. `--prices PATH` names the
price table (default `eval/prices.toml` when it exists; a missing file given
explicitly is an error). `--labels FILE` (repeatable) adds the Judge
calibration section described above. It needs no running Trelis. The report
also has one table per Slice and, for answer runs, a Failure Attribution
table. Latency is
shown only for `live` and `passthrough` runs: a `record` run mixes recorded
upstream calls with replayed ones, a `replay` run replays every call, and a
results file from before model modes shows `unknown`, with a note under the
matrix. Tokens and Cost per Correct Answer are `—` on a
retrieval row; a model the price table does not price also leaves that row's
cost `—`, with a note naming the model. `eval/reports/` is meant to be
published, not gitignored. The interval, comparability and determinism rules
are in [docs/metrics.md](docs/metrics.md#confidence-intervals); Tokens and Cost
per Correct Answer are defined in
[Tokens and Cost per Correct Answer](docs/metrics.md#tokens-and-cost-per-correct-answer),
and the two older sections in [Slices in the report](docs/metrics.md#slices-in-the-report)
and [Failure Attribution](docs/metrics.md#failure-attribution).

### Fill in the price table

`eval/prices.toml` is committed with a currency and the price of the chat
model this repo's eval stack uses (`deepseek-v4-flash-0731`, with its source
and date). An answer whose model is not in the table makes Cost per Correct
Answer `—` for that row. Add one table per model, keyed by the `model` of the
answer's `generate` (Pipeline Answer) or `agent_step` (Agent Answer) trace
step exactly as Trelis reports it:

```toml
currency = "USD"

[models."deepseek-v4-flash-0731"]
input_per_million = 0.27
output_per_million = 1.10
```

Those numbers are only the shape, not a quote; use what your provider charges.
Prices are per million tokens and must not be negative. Cost covers every chat
call the answer made, as Trelis's debug usage reports: a Pipeline Answer's
generate call and the query rewrite, decomposition and HyDE calls its retrieval
makes; an Agent Answer's `agent_step` calls and the retrieval calls its
`chunk_search` tool makes. Embedding, rerank and the judge are not included.

## Record and replay model calls

Trelis calls its providers inside the Go service, so a retrieval run pays for
an embedding on every question. Start the proxy and point the embedding role
at it to pay once:

```sh
uv run --project eval trelis-eval proxy --mode record \
  --upstream embedding=https://openrouter.ai/api/v1 \
  --fixtures eval/fixtures/models
```

The command prints the `TRELIS_MODELS_EMBEDDING_BASE_URL` line to start Trelis
with. Run the Ablation Run with `--model-mode record`; the replay pass uses
`--model-mode replay`. Run the same Ablation Run again with `--mode replay` (no
upstream and no provider key) and every recorded answer is served from
`eval/fixtures/models` byte for byte, including its original `usage`. A
missing fixture fails with a `404` and names the request, so a prompt or
Chunk change cannot silently score a stale answer. [docs/record-replay.md](docs/record-replay.md)
covers the routing, the key, the fixture schema, the modes, the miss workflow
and a worked dense-baseline example.

## Re-run a baseline

`scripts/eval-stack.sh` replaces `make dev` for an Ablation Run. It builds
Trelis from the checkout and starts it against the dev database, with the
embedding role routed through the proxy, and keeps both running in the
background. The script waits on `EVAL_TRELIS_URL` (default
`http://localhost:8080`) and keeps its pids, logs, built binary and
`usage.jsonl` under `EVAL_STATE_DIR` (default `.scratch/eval-stack`), so two
stacks do not collide. Add `--rerank` to route the rerank role too, so a
`bm25+dense+rerank` run records and replays its rerank calls as well:

For an answer run, add `--chat` to route Trelis's chat role (answers,
agent steps, query rewrite, decomposition and HyDE) and `--judge` to route the
harness's judge. Then every model call an answer run makes is paid once and
replays for free:

```sh
set -a; . .local/eval.env; set +a          # the judge's provider and key
scripts/eval-stack.sh up record --chat --judge
export TRELIS_EVAL_JUDGE_BASE_URL=http://127.0.0.1:4100/judge   # `up` prints this line
uv run --project eval trelis-eval answer run ... --model-mode record
# Later: the same run from fixtures, no provider calls.
scripts/eval-stack.sh down && scripts/eval-stack.sh up replay --chat --judge
```

With `--chat`, the chat provider is the one `TRELIS_MODELS_CHAT_BASE_URL`
names, or `EVAL_CHAT_UPSTREAM`. With `--judge`, it is
`TRELIS_EVAL_JUDGE_BASE_URL`'s provider, or `EVAL_JUDGE_UPSTREAM`, read before
`up` repoints it. Without `--chat`, `up` warns that chat calls reach the
provider unrecorded.

```sh
# First run of a new question set: pay each query embedding once. With
# --rerank, each rerank call is paid once too.
TRELIS_MODELS_EMBEDDING_API_KEY=... TRELIS_MODELS_RERANK_API_KEY=... \
  scripts/eval-stack.sh up record --rerank
# Every later run: fixtures only, no provider keys, no cost.
scripts/eval-stack.sh up replay --rerank

uv run --project eval trelis-eval retrieval run \
  --golden eval/data/multihop-rag/strat500-golden.jsonl \
  --manifest eval/data/multihop-rag/strat500-manifest.jsonl \
  --model-mode replay \
  --config bm25 --config dense --config bm25+dense --config bm25+dense+rerank \
  --concurrency 4

scripts/eval-stack.sh down
```

`up` prints the `export TRELIS_EVAL_MODEL_MODE=<mode>` line to use: `record`
with `up record`, `replay` with `up replay`, `passthrough` with
`up passthrough`. The run must record the mode it
actually used, because the report shows latency only for `live` and
`passthrough` runs. The command above uses the replay stack; pass
`--model-mode record` (or export it) for the recording run.

`up` takes `record`, `replay` or `passthrough`. `passthrough` forwards every
call to the provider and stores nothing, for a run whose latency or token
usage you want to measure directly; it needs the same provider keys as
`record`. `proxy-restart <mode> [--rerank] [--chat] [--judge]` stops only the
proxy and starts it again on the same address in another mode, leaving Trelis
up: the chunking ablation ingests with `passthrough`, then switches to
`record` or `replay` for its query embeddings.

The script exports `.local/models.env` when it exists, so the keys above can
live there instead. Unlike `make dev`, where the file overrides the
environment, a variable already in the environment wins here. Without
`--rerank`, it warns when the rerank role is configured (in
`config/trelis.yaml` or `TRELIS_MODELS_RERANK_BASE_URL`), because those calls
would reach the provider unrecorded.

Before it starts the proxy or Trelis, `up` prints one line per routed role
(embedding, and rerank, chat or judge when their flags are given) with the
model Trelis will send and how many fixtures already answer that role and
model. The model comes from `TRELIS_MODELS_<ROLE>_MODEL` when set, otherwise
the role's `model:` under `models:` in `config/trelis.yaml`, and
`model: unknown` when neither names one. In record and passthrough modes it
warns when a role has fixtures but none for that model, because every call for
the new model will then be paid; in replay mode it warns that every call will
instead miss as a missing fixture. The same summary is available on its own
with
`uv run --project eval trelis-eval proxy fixtures --fixtures eval/fixtures/models`.

The proxy appends one JSON line per answered call to
`$EVAL_STATE_DIR/usage.jsonl`, with the role, model, `prompt_tokens` and
`total_tokens`. Upstream, replayed and fake calls all count; a response
without usage writes nulls. `trelis-eval chunking-ablation` sums it per
variant to report the ingest's embedding tokens and cost.

The stratified-500 corpus in the dev database belongs to the Principal
`eval`, so the run needs one of its keys (`admin key create eval`, see
above). Stop `make dev` first: the script refuses to start while something
serves `EVAL_TRELIS_URL` (default `:8080`). A replay run reproduces a recorded
run's metrics exactly, and
its `dense/embed_query` step drops to a few milliseconds, so compare latency
only between runs that made, or replayed, the same model calls.
`eval/baselines/README.md` lists the kept reference rows and the command for
each.

## Run a chunking ablation

`trelis-eval chunking-ablation` varies the chunking configuration, which lives
in Trelis's config rather than in a request. For each variant it starts a
throwaway Trelis, ingests the whole MultiHop-RAG Benchmark Corpus, runs one
Retrieval Ablation Run per `--config` against it, and tears the instance down.
The corpus is uploaded by the instance's `eval` Principal with itself on each
Access List.

```sh
uv run --project eval trelis-eval chunking-ablation \
  --variants eval/chunking-variants.yaml \
  --golden-set eval/data/multihop-rag/strat500-golden.jsonl \
  --config bm25 --config dense --config bm25+dense \
  --model-mode record \
  --out eval/runs/chunking-20261202
```

The variants file is a YAML list; every `chunking` key becomes
`TRELIS_CHUNKING_<KEY_UPPER>`, and booleans are written as `true`/`false`:

```yaml
- name: tok512
  chunking:
    chunk_size: 512
    chunk_overlap: 80
- name: tok256
  chunking:
    chunk_size: 256
    chunk_overlap: 40
- name: parent
  chunking:
    chunk_size: 512
    parent_child: true
    parent_chunk_size: 2048
```

The whole file is validated before the first instance starts: a name must
match `^[a-z0-9_]+$` (it becomes the instance name `chunk_<name>`), names must
be unique, and `chunking` must be a non-empty mapping of scalar values. Every
size is in tokens of the embedding model's tokenizer (ADR-0021), which the
server reports in `GET /version`; a server built without the real tokenizer
reports `estimate`, and the command refuses before ingesting rather than
compare estimated sizes. Any other key is passed through; a key the server does not
know is ignored by the server, and the run header records what the server
actually loaded from `GET /version`, never what the variants file asked for.

The output has one directory per variant:

```
OUT/<variant>/manifest.jsonl     source_id -> document_id for every Corpus Document
OUT/<variant>/<config>.jsonl     one Ablation Run, with variant and server chunking in the header
```

Render the matrix from every variant's files; it groups rows by variant and
adds a Variant column whenever the variant names or chunking configs differ.
The config appears in the cell only when the configs differ, so two variants
that land on the same effective config are still told apart by name:

```sh
uv run --project eval trelis-eval report \
  eval/runs/chunking-20261202/*/{bm25,dense,bm25+dense}.jsonl \
  --out-dir eval/runs/chunking-20261202
```

A variant fails if any Document fails, errors or times out during ingest, or
if any config aborts; the command prints `variant: failed ... reason=...` and
still runs the next variant. The exit code is 1 if any variant failed. The
instance is torn down after each variant, success or failure; `--keep` (one
variant only) leaves it up and prints how to create another key and how to
tear it down, without printing the key it already made.

Ingest always uses the proxy in `passthrough` mode, because every Document
must be embedded: those calls are paid even with `--model-mode replay`.
`--model-mode` applies to the rest of the run, so query embeddings replay or
record as usual. Pass `--chat` to route the chat role through the proxy too:
a config using `query_rewrite`, `query_decomposition` or `hyde` needs it to
record or replay those calls, and `--rerank` adds the rerank role. The proxy
appends every
answered call's role, model,
`prompt_tokens` and `total_tokens` to the instance's `usage.jsonl`, and the
summary prices the ingest's embedding calls from `eval/prices.toml` with
`input_per_million`. Add the embedding model to that table with its input
price and `output_per_million = 0` (embeddings have no output tokens) to get
a cost; without an entry the line says `cost=unpriced` and still prints the
token count.

**Cost and time estimate.** The corpus is 609 Documents and about 17,000
Chunks per variant at the old 512-rune sizes, and one variant embeds about
1.6 million input tokens whatever the token-sized `chunk_size` (1.62M at 128
and 1.65M at 256 tokens, `baselines/chunk-tokens/`), since the whole text is
embedded once plus the overlap. At an illustrative $0.02 per million input
tokens that is about $0.03, but your provider's price is the one that counts. Ingesting the
Documents dominates wall-clock time: budget tens of minutes per variant.
These are estimates, not measurements; the command prints the actual
embedding token count for each variant.

The isolated-instance module (`eval/src/trelis_eval/instance.py`) keeps the
corpus out of the lifecycle, so the OHR-Bench harness (#221) can pass its own
Documents and reuse the same start, Principal, proxy-switch and teardown
steps. It starts from an empty database by default; #221 can pass
`fresh=False` to reuse an existing one. The
harness doc's boundary still holds: measurement goes only through the public
HTTP API; only this setup layer runs scripts and the admin CLI, as ADR-0001
allows for setup.

## Smoke eval and regression gate

`scripts/eval-smoke.sh replay` is the CI smoke eval: a stratified 50-question
MultiHop-RAG subset (seed 1) against a throwaway Trelis on `:8090`, with one
BM25 retrieval run and one Pipeline Answer run graded for faithfulness. It
needs `make dev-up`, Go and uv, but no provider key: the embedding role is the
proxy's fake embedding role and the chat and judge calls replay from the
committed fixtures in `eval/smoke/fixtures/`. `make eval-smoke` is the same
command. It writes `retrieval/bm25.jsonl` and `answer/bm25.jsonl` under
`--out` (default `.scratch/eval-smoke/results`) and tears the throwaway stack
down afterwards.

Compare a candidate with a baseline:

```sh
uv run --project eval trelis-eval gate \
  --baseline baseline --candidate smoke-results
```

`gate` prints each gated metric's baseline, candidate and delta, and exits 1
when Recall@10 or faithfulness dropped by more than `--max-drop` (default
0.02); it also fails on question errors, fewer scored questions, Grader errors
or fewer graded answers, and on a different Golden Set. When the baseline and
candidate record different versions of a gated Grader, that Grader's rows pass
with a `grader changed (v1 → v2): not comparable` note, because the two runs
measured different things; a candidate Grader error still fails. `--metrics`
names other metrics. A missing or empty baseline prints "no baseline yet" and
passes. [docs/metrics.md](docs/metrics.md#smoke-eval-and-regression-gate)
defines the rule, how runs are matched and the failure cases.

CI searches the last 20 successful push runs on `main` for a
`smoke-eval-baseline` artifact, gates the PR's results against the newest one,
and uploads a new baseline on every push to main. Re-record the fixtures after
a prompt, Chunk or model change:

```sh
scripts/eval-smoke.sh record
```

`record` is a human step: it needs the chat and judge keys and models in
`.local/models.env` and `.local/eval.env`; commit the changed files under
`eval/smoke/fixtures/` afterwards. A replay miss exits with these instructions.

## Tests

```sh
cd eval && uv run pytest
```

or `make eval-test` from the repository root. Tests use hand-written fixtures
in `tests/fixtures/` and `httpx.MockTransport`; they need no running Trelis and
never download the real dataset.

`tests/golden/` holds the committed Markdown and HTML reports (the baselines
and a calibration example), so any change to the report output shows up in the
PR diff. When a change is intended, rewrite them with
`TRELIS_EVAL_UPDATE_GOLDEN=1 make eval-test` and commit the result.
