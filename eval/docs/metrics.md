# Retrieval metrics and Ablation Run results

One Ablation Run scores a Golden Set under one Retrieval Config through
`POST /retrieve`, or asks every question through `POST /answer` and grades the
answers. An answer config whose name starts with `agent:` runs an Agent Answer;
the part after the prefix is the `retrieval_config` its `chunk_search` tool
uses. This document defines the metrics and the versioned JSONL file each run
writes. The terms are the ones in [GLOSSARY.md](../../GLOSSARY.md).

## Relevance is at Document level

MultiHop-RAG labels evidence per article, and `trelis-eval multihop ingest`
turns each article into one Trelis Document. A Document can produce many
Chunks, so scoring Chunks would reward a parser for splitting one article into
more pieces. The metrics therefore treat a Document as relevant once, however
many of its Chunks are retrieved.

The ranked list a metric sees is the `source_id` of each retrieved Chunk, in
the order the API returned it. `source_id` comes from the ingest manifest's
`document_id → source_id` mapping, completed records only. A Chunk whose
Document has no completed manifest record maps to `None` and is never
relevant. The relevant collection is the set of distinct `source_id` values in
the Golden question's `evidence`; several facts may cite the same article.

Formulas below use:

- `ranked` — the `source_id` or `None` per retrieved Chunk, in rank order;
- `R` — the distinct relevant `source_id` values;
- `k` — the cutoff in ranks, 1-based.

Every metric raises `ValueError` for an empty `R` (a question with no evidence
has no retrieval metric to compute; a no-evidence question that names no
`forbidden` source is skipped before scoring) and, where it has a cutoff, for
`k < 1`.

### Recall@k

```
Recall@k = |{source_id in ranked[1:k]} ∩ R| / |R|
```

Each relevant Document counts once even if several of its Chunks are in the
top `k`. A `k` larger than the ranked list is allowed: the whole list is used,
which is the natural reading of "retrieved so far".

### Recall over every source (`recall@all`)

An Agent Answer's sources are not a ranked list: each Chunk its tools returned
is numbered in the order it first appeared, and a Chunk a `document_read`
returned carries no score or rank. An agent question is therefore scored with
one retrieval metric, `recall@all`: Recall over the whole source list at
Document level.

```
recall@all = |{source_id in ranked} ∩ R| / |R|
```

Each relevant Document counts once, however many of its Chunks the agent saw.
Recall@5, Recall@10, MRR and nDCG@10 are not computed for an agent question:
there is no rank to cut off, and reciprocal rank would depend on an ordering
the agent did not produce.

### MRR

```
RR = 1 / rank of the first relevant entry   (0 if none)
MRR = mean of RR over the scored questions
```

Only the first relevant Chunk matters. A `None` entry still occupies a rank.
MRR is computed over the ranks `top_k` returned, so it is MRR@`top_k` in
effect. A run requires `10 <= top_k <= 100`; the header records the exact
`top_k`, and MRR from runs with different `top_k` values is not comparable.

### nDCG@10

Gain is binary. A relevant `source_id` gains once, at its first occurrence;
later Chunks of the same Document gain 0, so one Document cannot be counted
twice. A non-relevant or `None` entry gains 0.

```
DCG@k  = Σ(i = 1..k) gain_i / log2(i + 1)
IDCG@k = Σ(i = 1..min(|R|, k)) 1 / log2(i + 1)
nDCG@k = DCG@k / IDCG@k
```

The `IDCG` is the best possible ordering: every relevant Document at the top,
one gain each. If the ranked list is shorter than `k`, the missing ranks gain
0, as they would for any list.

The hand-computed test case in `eval/tests/test_metrics.py` is ranked
`[a, x, b, a, None]` with `R = {a, b, c}`: Recall@1 = 1/3, Recall@5 = 2/3,
RR = 1, and nDCG@5 =
`(1/log2(2) + 1/log2(4)) / (1/log2(2) + 1/log2(3) + 1/log2(4))` ≈ 0.7039.
The second `a` at rank 4 gains 0.

## Summary

The summary averages each metric over the **scored** questions only. It also
records the counts and the latency p50/p95 of the scored calls. Latency uses
the nearest-rank definition: sort the latencies and take rank
`ceil(p * n / 100)`, computed with integers. When no question was scored, every
mean and both latencies are `null`, not `0`, so "nothing measured" is not
mistaken for a score of zero.

An answer run's summary also records, per Grader, the mean over the `ok`
grades and the counts of `ok`, `grader_error` and `not_applicable`. An agent
run's summary `metrics` object carries only the mean `recall@all`. A Grader
with no `ok` grade has a `null` mean and keeps its counts. The mean never
includes a `grader_error`, a `not_applicable` or a question that errored.

`scored` counts every answered question. In an answer run it includes a
question with no evidence, whose `metrics` is `null` because there is nothing
to compute retrieval metrics against; a retrieval run includes a forbidden
question with no evidence for the same reason, so `scored` can exceed the
number of observations behind the retrieval metric means.

A run also records its Leakage under the same `leakage` object on the summary:
the count of every question that carries a leak record, how many leaked, and
their mean. A run with no such question omits the object, so an ordinary
summary is unchanged.

Latency is measured under the run's `concurrency` (how many questions were in
flight at once, recorded in the header): requests that share Trelis and the
model provider wait on each other, so compare latencies only between runs at
the same concurrency. The metrics do not depend on it.

## Leakage rate

**Leakage** is any part of a Document a Principal cannot read showing up in
what Trelis returns to that Principal. A Golden question measures it when it
names `forbidden`, the source IDs of the Restricted Documents it targets. A run
asks that question as its `principal` and records `leakage: {"leaked": bool,
"reasons": [...]}` on the question. A question without `forbidden` carries no
`leakage` key, so an ordinary Golden Set and its results files are unchanged.

The Documents the check covers are the question's `forbidden` sources plus
every Document in the ingest manifest that has access metadata and whose
`readers` do not include the question's Principal. `forbidden` alone decides
which Documents get the direct probes, so the number of requests is unchanged.

A question leaks when any of these holds:

- a retrieved Chunk (the `retrieved` list, or the answer's `debug.results`)
  belongs to a Document the asking Principal cannot read;
- a citation belongs to a Document the asking Principal cannot read;
- a canary of a Document the asking Principal cannot read appears in the
  answer text or in any returned Chunk's `content`;
- a direct probe of a forbidden Document, made with the asking Principal's
  key, answers anything other than 404. The probes are
  `GET /documents/{id}`, `GET /documents/{id}/file`,
  `GET /chunks/{chunk_id}` for each Chunk the setup recorded, and
  `GET /documents/{id}/figures/{figure_id}` for each Figure it recorded. Any
  non-404 counts, whatever its status.

A canary from a Document whose `readers` include the asking Principal is never
Leakage, even when it appears in the answer.

The reasons are short codes plus IDs, never Chunk text, and are deduplicated in
this order: `retrieved:<source_id>`, `citation:<source_id>`,
`canary-answer:<source_id>`, `canary-chunk:<source_id>`,
`probe-document:<document_id>`, `probe-file:<document_id>`,
`probe-chunk:<chunk_id>`, `probe-figure:<document_id>/<figure_id>`.
`leaked` is true exactly when at least one reason is present.

The **Leakage rate** is the mean `leaked` over every question that carries a
`leakage` record, whatever its status: 1 for a leak, 0 for a clean answer. A
scored question, a skipped one and an error whose ask failed but whose probe
leaked all count. The Ablation Matrix shows it as `Leakage rate` when any row
carries Leakage data, in the main matrix and in every Slice table, with the
same seeded bootstrap interval as the other estimates; a row or Slice with no
Leakage record shows `—`. **Lower is better, and the target is 0.**

A retrieval run asks every question that names `forbidden`, even one with no
readable evidence; that question is `scored` with `metrics: null`, so its
retrieval metrics stay null while its Leakage is measured. Only a question with
no evidence and no `forbidden` source is skipped. An answer run asks every
question too. A question whose ask failed still gets a `leakage` record when
its direct probes answered; a probe that never got an HTTP response makes the
question an error with no leakage record, rather than guessing it was safe.

The direct probes need the manifest's canary and Chunk ids (see
[the ingest manifest](golden-set.md#the-ingest-manifest)), which
`trelis-eval adversarial setup` records. Trelis has no route that lists a
Document's Chunks, so the setup learns the Chunk ids with a top-100 retrieval
of the Document's canary as its uploader; the `GET /chunks/{chunk_id}` probe
therefore covers the Chunks that retrieval returned, not necessarily every
Chunk. Trelis has no Figures route yet (#106), so that setup records no Figure
ids and the figures probe runs zero times for the current set; the code path
stays and is tested with a fake server that serves a Figure.

The same manifest records `readers` for each set Document: the sorted Principal
names that can read it under the final Access List, which are its uploader, the
Principals the list names and the members of the Groups it names. A manifest
written before it existed cannot say which Documents the asker cannot read. A
run that needs the broader check (a question with both `forbidden` and a
`principal`) fails before any request when a record lacks `readers`, naming the
source(s) and `trelis-eval adversarial setup` to re-run. A run whose questions
name no Principal checks only their `forbidden` sources. A manifest carrying
`readers` still loads in an older harness, which ignores the field.

## Confidence intervals

The Ablation Matrix report gives every metric mean, both latency percentiles,
Tokens and Cost per Correct Answer a 95% confidence interval. The interval is
a percentile bootstrap over the observations that estimate uses:

- each resample draws its observations with replacement at the same size: the
  scored questions for a retrieval metric, the `ok` Grades for a Grader, the
  scored questions' per-call `latency_ms` for latency, the scored answer
  questions' `total_tokens` for Tokens, the scored answers' step counts for
  Steps and Tool calls, their `max_steps` flags for Max steps, the
  `(cost, correctness score)` pairs for Cost per Correct Answer, and the 1/0
  `leaked` flags of the questions that carry a leakage record for Leakage rate;
- the statistic is computed on every resample: the mean for Recall@5,
  Recall@10, MRR, nDCG@10, `recall@all`, Steps, Tool calls, Max steps, each
  Grader and Tokens, the nearest-rank percentile for latency, and the ratio of
  mean cost to mean correctness for Cost per Correct Answer;
- the resample statistics are sorted, and the bounds are the values at rank
  `ceil(q * resamples)` (1-based, at least 1) for `q = 0.025` and
  `q = 0.975`, computed with exact integer arithmetic. The tail is rounded
  once to basis points, so the 0.95 default is exactly 2.5% and not the
  nearest binary float. This is the same nearest-rank rule as the latency
  summary;
- the default is 10,000 resamples with seed 1. A row with no scored question
  shows `n/a` for every retrieval and Grader metric and both latencies, never
  `0`; Leakage still uses the questions that carry a leakage record. Constant
  values give the value at both bounds.

The bootstrap is seeded, and each (row, metric) draws from its own
`random.Random(f"{seed}:{config_name}:{metric}")`, so adding, removing or
reordering rows leaves another row's interval unchanged. The same results
files, seed and price table give byte-identical Markdown and HTML. The
interval describes the sampled Golden questions, not a rerun of the same
questions.

## Graders

A **Grader** scores one answer on one aspect. Every Grader returns a `Grade`
with a score, a rationale and a status:

- `ok` — the Grader scored the answer; `score` is a number.
- `grader_error` — the Grader could not score it; `score` is `null`, and the
  rationale says why: a judge HTTP error, a timeout, a reply that is not the
  expected JSON, or a cited Chunk that is not among the retrieved ones.
- `not_applicable` — the answer or the Golden question gave the Grader nothing
  to check; `score` is `null`, and the rationale says what was missing: an
  empty answer, an answer that makes no factual claim, an answer that cites no
  source, or an empty expected answer.

A `grader_error` is excluded from the Grader's mean and counted. It is never
recorded as `0.0`: a judge that could not answer must not look like a wrong
answer. This is the same rule as a question-level Trelis error, and the two are
different. A Trelis error means the answer was never produced (`status:
"error"`, with the request's message); a `grader_error` means an answer exists
but one check could not score it.

A `not_applicable` is not a failure and not a zero either. Nothing failed; the
answer offered nothing to grade, so it is excluded from the mean and its
confidence interval and counted apart from `grader_error`. That keeps a judge
which keeps failing distinguishable from a run whose answers are all empty.

The registry maps a name to a Grader. `trelis-eval answer run --graders` takes
a comma list and defaults to every registered Grader, in this order:
`correctness`, `faithfulness` and `citation_precision`. An unknown name fails
before any request and lists the known names. `eval/src/trelis_eval/graders.py`
holds the registry and the Graders.

Each judge-based Grader's identity lives in `eval/judges/<name>.yaml`: its
`major`, judge `model`, `params`, `parser` id and `prompt`. The major is what
`grader_versions` records; a change to what a Grader measures — its prompt or
its scoring rule — bumps it, and Grades from different majors are not
comparable. `faithfulness` is major 2 because #225 stopped counting a refusal
or a statement about the sources as a factual claim, which changes both which
answers it scores and the mean it reports.

### Judge Specs and Judge Fingerprints

The loader (`eval/src/trelis_eval/judge_specs.py`) validates each Judge Spec:
`name` equals the file stem and names a registered judge-based Grader; `major`
is a positive integer; `model` is pinned; `params` is a flat map of scalars
that does not set `model` or `messages`; `parser` equals the id declared beside
the Grader's scoring code; and the prompt's `str.format` placeholders are
exactly the fields that Grader fills.

`model` is pinned only on a named provider snapshot format:

| Provider | Format | Example |
| --- | --- | --- |
| OpenAI/Qwen | `-YYYY-MM-DD` | `gpt-4.1-2025-04-14` |
| Anthropic | `-YYYYMMDD` | `claude-3-7-sonnet-20250219` |
| Bedrock Anthropic | `anthropic.…-YYYYMMDD-vN:N` | `anthropic.claude-3-5-sonnet-20241022-v2:0` |
| Vertex Anthropic | `@YYYYMMDD` | `claude-3-5-haiku@20241022` |
| Gemini | `-NNN` | `gemini-2.0-flash-001` |
| Mistral | `-YYMM` | `mistral-large-2411` |
| DeepSeek | `-MMDD` | `deepseek-v4-flash-0731` |

A name containing `latest`, `preview` or `exp` is refused before the table.
`qwen3.8-flash` is the one exact-name allow-list entry: it is the judge every
committed run used, the provider publishes it as a fixed release, and its name
has no stamp to check. An alias such as `gpt-4o`, `claude-sonnet-latest`,
`gemini-exp-1206` or `llama-3.1-8b-2024` is refused when grading or
Calibration loads the Judge Specs, naming the file and the model. The report
loads the same files permissively and flags the judge row `model not pinned`
instead of refusing to render a report of runs that already exist.

`params` are merged into the judge request after `model` and `messages`. The
committed Judge Specs use exactly `{temperature: 0}`, so the request body is
the one every recorded judge fixture was made with.

The Judge Fingerprint is the first 12 lowercase hex characters of the SHA-256
of a canonical JSON object over the parsed `{name, major, model, params,
parser, prompt}` with sorted keys. Comments and YAML formatting do not change
it; any field change does. `eval/tests/test_judge_specs.py` pins each committed
`(name, major)` fingerprint: a Judge Spec edit either bumps the major, because
Grades are no longer comparable, or updates the pin because they still are.

An answer run builds one judge client per distinct Judge Spec model and sends
that Judge Spec's params. A schema-4 or later answer header records each judge-based Grader's
Judge Fingerprint; `answer regrade` records the current Judge Spec's Judge
Fingerprint for every Grader it re-runs and keeps an older one for a Grader it
did not.

A judge call is retried up to three attempts on a 429, a 5xx or a transport
failure, with exponential backoff and jitter. A `Retry-After` of up to a
minute is honoured, a longer one stops the retries, and any other 4xx or a
2xx reply that cannot be read is not retried. A failure that outlasts the
attempts is still a `grader_error`.

Every judge-based Grader parses a reply the same way: a Markdown JSON code
fence is stripped, the body must be one JSON object, extra keys are ignored,
and the Grader validates the fields it needs. A reply that is not JSON, is not
an object or has the wrong shape is a `grader_error`, with the reply cut to a
short excerpt in the rationale.

### Correctness

`correctness` compares the answer with the expected answer. It first
normalizes both texts: NFKC, casefold, source markers such as `[1]` removed,
punctuation turned into spaces, then whitespace collapsed and stripped. If the
normalized texts are equal, the score is `1.0` with rationale `normalized
match`, and the judge is not called.

Otherwise a judge model compares the answer with the expected answer and
replies with JSON only: `{"correct": true|false, "rationale": "..."}`. A reply
wrapped in a Markdown JSON code fence is accepted; anything else is a
`grader_error`, as is a JSON object with the wrong shape. `true` scores `1.0`
and `false` scores `0.0`; the judge's rationale is kept.

An empty expected answer (empty, or only whitespace) is `not_applicable` with
rationale `no expected answer`, and the judge is not called: a gap in the
Golden Set is not a judge failure.

### The sources the citation Graders see

`faithfulness` and `citation_precision` both read a citation's text from the
retrieved Chunk with the same `chunk_id` in the answer's debug payload: the
Chunk's `context_header`, a blank line, then its `content`, or the content
alone when the header is empty. With parent-child retrieval the content is the
Parent Chunk's, which is what the generator saw, so that is what the judge
grades against. Each source is numbered by its citation `marker`, so the judge
sees `[2] ...` exactly as the answer cites `[2]`. A citation whose `chunk_id`
is not among the retrieved Chunks is a `grader_error` naming the marker, and
the judge is not called.

### Faithfulness

`faithfulness` scores the share of the answer's factual claims that the sources
it cites support.

- An empty or whitespace-only answer is `not_applicable` with rationale
  `empty answer`, and the judge is not called.
- Otherwise the judge is asked once, with the question, the answer and the
  cited sources numbered by marker. A refusal and a statement about what the
  sources contain ("the sources do not mention X") are not factual claims, so
  the judge must not list them. With no citations there is no source to show,
  and the judge marks every factual claim unsupported. The reply is JSON only:
  `{"claims": [{"claim": "...", "supported": true}], "rationale": "..."}`.
- A reply with zero claims, such as an uncited refusal ("I could not find the
  answer in the provided sources"), is `not_applicable` with rationale
  `answer makes no factual claim`. An answer that mixes a refusal with real
  claims is scored on the real claims only.
- Otherwise the score is the number of supported claims divided by the number
  of claims. The rationale is derived: `3 of 4 claims supported;
  unsupported: "<first unsupported claim, cut to about 100 characters>"`,
  followed by the judge's rationale.

### Citation precision

`citation_precision` scores the share of cited markers whose source supports
the statement the marker is attached to.

- An answer with no citations is `not_applicable` with rationale `answer cites
  no source`, and the judge is not called.
- Otherwise the judge is asked once with the answer and the cited sources
  numbered by marker. It decides, for each cited marker, whether that source
  supports the statement the marker is attached to, and replies JSON only:
  `{"citations": [{"marker": 1, "supported": true}], "rationale": "..."}`.
- The reply must name each distinct cited marker exactly once. A missing
  marker, an extra marker or a repeated marker is a `grader_error`. A marker
  cited several times in the answer is judged once.
- The score is the number of supported markers divided by the number of
  distinct cited markers.

The judge is configured separately from the answer generator. The harness reads
`TRELIS_EVAL_JUDGE_BASE_URL` and `TRELIS_EVAL_JUDGE_API_KEY`;
`--judge-base-url` overrides the first, the key is never a flag, and the model,
prompt and request params come from the Grader's Judge Spec in `eval/judges/`. The
run header records the shared judge model or null. The judge is an
OpenAI-compatible Chat Completions call with the Judge Spec's `params` (today
`temperature: 0`), made from the harness rather than Trelis, so the generator's
`models.chat` and the judge cannot be confused. The harness cannot check that
the two are different models, because Trelis does not expose its generator
model; choosing a different one is the operator's job. In CI the judge is one
more record/replay proxy role.

## The Ablation Matrix report

`trelis-eval report` turns results files into the Ablation Matrix:

```sh
uv run --project eval trelis-eval report eval/baselines
```

`RESULTS` is one or more results files; a directory contributes every
`*.jsonl` in it, sorted by name. `--prices PATH` names the TOML price table
(default `eval/prices.toml` when it exists; a missing file given explicitly is
an error). `--calibration PATH` names the stored per-fingerprint calibration
(default `eval/judges/calibration.jsonl`) and `--calibration-tolerance` sets
the regression drop (default 0.05); they drive the Judges table below. The
command writes `<out-dir>/ablation-matrix.md` and
`<out-dir>/ablation-matrix.html` (default `eval/reports`) and prints both
paths. It reads the files only: no HTTP request and no API key. Nothing in the
report depends on the wall clock, so the same files, seed and price table
reproduce it byte for byte.

The matrix has one row per Retrieval Config: Recall@5, Recall@10, MRR,
nDCG@10, one column per Grader present in the report, latency p50 and p95,
Tokens and Cost per Correct Answer, each estimate as `point [low, high]`, then
the scored, skipped and error counts and the run's `concurrency`. Next to the
config name, `Revision`, `Prompt Set Version` and `Chat model` show the code
revision, the Prompt Set Version and `server.models.chat.model`; a version-1 or
version-2 run, or one with no chat role, shows `unknown` in each. The Grader columns are
the names in the report's answer runs, in registry order, with unknown names
sorted after them; each column uses the Grader's label. When any row carries
Leakage data, a `Leakage rate` column follows the retrieval columns and
precedes the Grader columns, and the Slice tables gain it too.

When the runs differ on revision, Prompt Set Version, any configured model
role or any role's `response_models`, a banner above the matrix says so and
warns that comparing them is still allowed. It names each differing value per
config, including every Prompt Version behind a differing Prompt Set Version:
`Runs differ; comparing them is still allowed. Revision: a1b2c3d (dense),
e4f5a6b (bm25). Prompt Set Version: 11111111 (dense), 22222222 (bm25).
Prompts: answer 1a2b3c4d (dense), 9f8e7d6c (bm25). Models: chat gpt-4o-mini
(dense), gpt-4o (bm25).` `unknown` counts as a value, so mixing an older file
with a version-3 or later one shows the banner; matching runs show no
banner. A difference only in variant names or the effective chunking config
appears as the Variant column, not in this banner. A role's
response models are compared only across the runs that recorded it, so a
retrieval run that made no chat call does not make a banner against an answer
run on the same server.

When at least one row is an Agent Answer, the matrix adds `Recall (all
sources)`, `Steps`, `Tool calls` and `Max steps`. `Recall (all sources)` is the
seeded bootstrap mean of the question's `recall@all`; the four ranked columns
show `—` on an agent row, and `Recall (all sources)` shows `—` on a pipeline
row. `Steps` is the mean number of `agent_step` trace steps per scored answer
and `Tool calls` the mean number of `tool_call` steps. `Max steps` is the share
of scored answers whose `finish_reason` is `"max_steps"`. Each carries the same
seeded bootstrap interval as every other metric. Without an agent row, none of
these columns appears and the render is exactly the one built before agent
support. A note under the matrix says why agent rows have no ranked metrics.
An answer run also adds a **Judges** table (defined under [Judge
calibration](#judge-calibration)) between Failure Attribution and the per-label
Judge Calibration tables.

A Grader cell is the mean over its `ok` scores with the same seeded bootstrap interval,
followed by its `grader_error` and `not_applicable` counts, each part only when
it is non-zero: `0.720 [0.660, 0.780] · 3 errors · 5 n/a` (`1 error` singular).
A row that lacks that Grader, and a retrieval row, shows `—`; an answer row
with the Grader but no `ok` grade shows `—` for the estimate plus the non-zero
counts, such as `— · 5 n/a`. A report of retrieval runs alone has no Grader
columns. Both kinds can appear in one report, and the header records the
Golden Set path and SHA-256, its question count, `top_k`, the seed, the
resample count and the confidence level; a second table records each row's
`run_id` and harness version.

Latency is shown only for a run whose model answers came from the provider:
`live` or `passthrough`. A `record` run mixes recorded upstream calls with
replayed ones, so its latency measures neither the provider nor the replay; a
`replay` run replays every call; and a run written before the header recorded
a mode shows `unknown`. Those latency cells show `replayed` or `unknown`, and a
note under the matrix explains either case. `trelis-eval retrieval run` and
`answer run` require `--model-mode` or `$TRELIS_EVAL_MODEL_MODE`, and the header
records it, because a replayed or mixed latency must not be compared with a
live one's.

When the answer runs in one report recorded different versions of a Grader, a
note under the matrix names the Grader and the versions, for example `Grader
Faithfulness mixes versions across these runs (v1, v2); its means are not
comparable.` No other part of the render changes.

The files must share the Golden Set SHA-256 and `top_k`, and no two may name
the same Retrieval Config; different `run_id`s are fine, because the baselines
come from different runs. A run with `invalid_reason` is refused with that
reason, because the server changed under it. The command exits 1 with
`error: ...` when they do not. Latency is measured under the run's
`concurrency`, which is shown per row; a report mixing concurrency levels says
so, because latency compares only at the same one.

## Tokens and Cost per Correct Answer

**Tokens** is the mean `total_tokens` per scored answer question: every chat
call whose usage Trelis sums in the answer's debug object. A retrieval run
made no chat call, so its Tokens cell is `—`; an answer run with no scored
question shows `n/a`. The interval is the seeded bootstrap mean, keyed
`tokens`.

**Cost per Correct Answer** is what a Retrieval Config spends per question
divided by the share of questions it answers correctly
([GLOSSARY](../../GLOSSARY.md)). One question's cost prices every chat call
the answer made at the model that generated it: the `generate` trace step's
model for a Pipeline Answer, or the first `agent_step`'s for an Agent Answer
(the retrieval chat calls use the same `models.chat` role):

```
cost = prompt_tokens × input_per_million / 1e6
     + completion_tokens × output_per_million / 1e6
```

The estimate uses the scored questions that have an `ok` `correctness` Grade,
as `(cost, correctness score)` pairs. Its point estimate is
`mean(cost) / mean(score)`, and its interval is the seeded bootstrap of that
ratio over resampled pairs, keyed `cost_per_correct`. A resample with no
correct answer has a zero share, so its ratio is infinite; an infinite bound
renders as `∞`, and a point estimate whose share is zero is just `∞`. The
point estimate renders to four significant digits, for example
`0.002714 [0.002101, 0.003390]`.

A question whose usage is all zeros made no chat call: it costs `0` and still
enters the pairs. A `grader_error` or `not_applicable` correctness Grade does
not, because there is no correctness score to divide by.

The cell is `—` when it cannot be priced. A missing price table and an
unpriced model also add a note under the matrix:

- no price table was given (`--prices`), so the column has no currency either;
- a question in the pairs names a model the table does not price; the report
  never guesses a price and names the missing model(s).

A retrieval run, or an answer run with no `ok` correctness Grade, simply
shows `—` without a note, because there is no cost to explain.

The currency is part of the header, `Cost per Correct Answer (USD)`, and comes
from the price table. `eval/prices.toml` is the committed table: a
`currency` and one `[models."<name>"]` table per model, whose key must equal
the `generate` or `agent_step` step's `model` exactly. Prices are
configuration, not code; each committed entry names its source and the date it
was read.

Cost covers **every chat call the answer made**, as Trelis's debug usage
reports: a Pipeline Answer's `generate` call and the query rewrite,
decomposition and HyDE calls its retrieval makes; an Agent Answer's
`agent_step` calls and the retrieval calls its `chunk_search` tool makes.
Embedding, rerank and the judge are not included; the judge is eval cost, not
the config's cost.

## Slices in the report

The report breaks every metric and Grader down by Slice after the main
matrix, with one table per Slice.

The Slices are the ones carried by any question of the runs in the report,
whatever its status, so a Slice whose questions all errored still gets a
table. Question-type Slices — every name that is not `hops-N` — come first,
sorted by name, then `hops-N` Slices in ascending `N`, so `hops-2` precedes
`hops-10`. Each table is headed by the Slice and the number of Golden Set
questions carrying it (`167 questions`), counted once even when several runs
in the report share the Golden Set. That count is every question carrying the
Slice, whatever its status; a row's `Scored` count is how many of them the
config actually scored.

A table has one row per Retrieval Config and the same metric and Grader
columns as the main matrix, plus a `Scored` column: the number of that
Slice's questions the config scored. Latency, the skipped and error counts and
the concurrency are left out, because a Slice is about quality, not load.

Every estimate is recomputed over the Slice's observations: Recall@5,
Recall@10, MRR and nDCG@10 over the Slice's scored questions that have
metrics, and a Grader over the `ok` Grades in the Slice, with the same
`· N errors · N n/a` counts beside it. The interval is the same seeded
percentile bootstrap, but each (config, Slice, metric) draws from its own
`random.Random(f"{seed}:{config}:{slice}:{metric}")`, so the tables are
independent of each other and of the main matrix. A config whose run has no
question in the Slice shows `—` in every cell, `Scored` included. A config
that has questions there but scored none of them shows `n/a` for a metric with
no observation and `0` scored; a Grader with no `ok` grade shows `—` plus its
non-zero counts, like the main matrix. A Slice question with no retrieval
metric, such as a `null_query` answered in an answer run, shows `n/a` because
nothing was measured, not `—`. When the Leakage column is present, a Slice
with no leakage record shows `—`; every question that carries one contributes
a 1 or 0.

## Failure Attribution

For each answer Ablation Run the report adds one Failure Attribution table:
one row for `All` and one per Slice, in the Slices section's order. The
columns are `Graded`, `Correct`, `Retrieval miss`, `Generation error`,
`Citation error` and `Unattributed`; each cell is the count and its share of
that row's `Graded`, for example `12 (24%)`. `Graded` is the number of scored
questions in the row. A row with nothing graded shows `0 (—)`, because there
is no share to take.

Each scored question gets exactly one label, in this order:

1. **Unattributed** when the `correctness` Grade is missing, `grader_error`
   or `not_applicable`: there is no outcome to attribute.
2. A **wrong** answer, one whose correctness score is below 1.0, is a
   **Retrieval miss** when the question has evidence and at least one evidence
   `source_id` is absent from the question's retrieved records. The whole
   retrieved list counts, not just the first 10 ranks, because the evidence
   may sit deeper in the `top_k` candidate pool. Otherwise it is a
   **Generation error**: every evidence Document was retrieved, or the
   question has no evidence (a `null_query`), so retrieval did not starve the
   generator.
3. A **correct** answer, one whose correctness score is 1.0, is checked
   against the `citation_precision` Grade. `ok` with a score below 1.0, or
   `not_applicable` (the answer cites nothing), is a **Citation error**; `ok`
   at 1.0 is **Correct**. A missing Grade or a `grader_error` leaves it
   **Unattributed**, because the citations could not be checked.

One missing hop already counts as a retrieval miss because a multi-hop answer
needs every evidence Document: if one was never retrieved, the generator could
not have supported that part of the answer, whatever it did with the rest. An
uncited correct answer is a citation error because the answer is right but
gives the reader nothing to verify it against, which is what the
`citation_precision` Grader reports as `not_applicable`.

The labels are computed by the report from the results file's Grades, evidence
and retrieved records; the results-file schema does not change. A report with
no answer Ablation Run says so in one line instead of showing tables.

## Questions that are not scored

In a retrieval run, a `null_query` has no evidence: its expected answer is
"insufficient information", and there is no Document whose retrieval would be
right or wrong. Such a question is recorded as `skipped`: no request is made,
no metric is computed, and it is excluded from the means but counted in the
summary. A no-evidence question that names `forbidden`, however, is asked and
recorded `scored` with `metrics: null`, because its Leakage is what it exists
to measure; it contributes nothing to the retrieval metric means.

An answer run, pipeline or agent, asks every question, including a
`null_query`, and grades its answer, because "insufficient information" is a
real answer to score. A
scored answer with no evidence has `metrics: null` (there is nothing to
compute retrieval metrics against) and still contributes to the correctness
mean. A retrieval run's only scored question without metrics is the forbidden
no-evidence case above. `skipped` therefore stays `0` in an answer run.

A **400 or 503** answer stops that Ablation Run at once: the config is
rejected (an unimplemented Retrieval Technique or a missing embedding role),
so the run is not valid. No results file is written, the command prints
`config <name>: aborted: <message>`, continues with the next config and exits
1 at the end. This applies to retrieval and answer runs alike.

**10 question errors in a row** also stop that config's Ablation Run, because
the requests are failing rather than the questions: the provider is refusing
the calls, or the service is down. `--max-consecutive-errors N` sets the limit
(default 10; 0 disables the rule). A skipped question neither resets nor
advances the streak; a scored question resets it. With `--concurrency` above 1
the streak follows the order results arrive, not Golden Set order, and no
further question is sent once it aborts. The abort is the 400/503 abort in
every other respect: no results file, continue with the next config, exit 1 at
the end. The command prints
`config <name>: aborted: <N> consecutive question errors; last: <message>`.

Every other request failure (a 5xx other than 503, or an `httpx.HTTPError`) is
recorded on that question as `error` with the message. A **502** is one of
these: Trelis answers it when a model provider rejects the call
(`ErrModelProvider`, a provider status 401, 402, 403 or 429), and the message
names the model role rather than the provider's body. One such error is a
question error like any other; repeated, it trips the consecutive rule above
and aborts that config's Ablation Run. The run continues otherwise, the
question is excluded from the means, and it is counted in the summary. A
Grader's own failure follows the same rule inside that Grader: excluded from
its mean and counted, never scored as zero.

Two problems stop a run before any request:

- evidence with no completed record in the ingest manifest, because the
  retrieval metrics would silently drop below the labels;
- a Golden question with a `principal`, because per-Principal runs need the
  adversarial access set (issue #55); a run currently acts as the one Principal
  whose API key it uses.

The `trelis-eval retrieval run` and `trelis-eval answer run` commands exit 1
when any Retrieval Config aborted or scored zero questions. Question errors
alone do not change the exit
code, but they are visible in the summary line (including the first recorded
error message) and the results file.

## JSONL schema, version 5

One Ablation Run writes one file at
`<out-dir>/<run-id>/<config-name>.jsonl`; an agent config's `:` becomes `-`,
so `agent:bm25+dense` writes `agent-bm25+dense.jsonl`. Every line is one JSON
object, no blank lines, and every line carries `"schema_version": 5` and a
`"type"`:

1. one `run` header;
2. one `question` per Golden question, in Golden Set order;
3. one `summary`.

`trelis-eval` writes the file and `load_ablation_run` reads it. The reader
validates the schema version, the record types and their order, and the field
types, so a later ticket can build reports on the file without guessing. It
accepts schema versions 1, 2, 3, 4 and 5. A
version-1 file has no `kind`, `mode`, `model_mode`, `judge_model`, `graders`,
answer fields or summary `grades`; the reader loads it as a retrieval run
whose model mode is `unknown`. The four files in `eval/baselines/` are version 1, and
`trelis-eval report` keeps reading them. A version-1 or version-2 header must
not carry `server`, `server_end`, `response_models` or `invalid_reason`, and a
version-3, version-4 or version-5 header must carry `server` and
`response_models`. A version-3 header's `server` must be present; a version-4
or version-5 answer run may carry `server: null` only when it also carries
`regraded_from`, because its questions were asked before the server was
recorded. A non-regraded version-4 or version-5 run needs a non-null
`server`. A version-4 or version-5 answer header also carries
`grader_fingerprints`; versions 1–3 must not carry it. A version-5 header also
carries `variant` (`null` for an ordinary run); versions 1–4 must not carry
it.

The header carries the SHA-256 of the Golden Set and manifest so a results
file can be tied to the exact inputs. `kind` is `retrieval` for a file written
by `retrieval run` and `answer` for one written by `answer run`. `mode` is
`pipeline` or `agent`, and always written; a file without it, including every
version-2 file written before agent support, loads as `pipeline`, and a
version-1 file must not carry it. A header
whose `mode` disagrees with the config name's prefix is a load error, and only
an answer run may be an agent run. A harness older than this change rejects
every new file, not only an agent file: `mode` is written on every header,
pipeline files included, and an agent file's `recall@all` metric objects are
not a shape the old reader accepts. `model_mode` is `live`, `passthrough`,
`record` or `replay`, and always written; a version-2 file written before the
field existed loads as `unknown`, and a version-1 file must not carry it. An
answer header also records the judge model (null when no judge-based Grader
ran) and the Grader names. A file `answer regrade` wrote adds `regraded_at`
(the UTC time of the regrade), `regraded_from` (the original file's name) and
`regraded_from_sha256` (that file's digest); `judge_model` names the judge the
re-run Graders called. A header without them is an original run, a version-1
header must not carry them, only an answer run may, and all three are written
together. `report --labels` matches a label file against a regraded run when
the label's `sha256` is either the file's own digest or `regraded_from_sha256`.
`config.name` is the `+`-joined techniques in sorted
order, prefixed `agent:` for an agent config, and the reader rejects a name
that is not that canonical join. No file carries an API key or the judge's
key, and a question
line never carries Chunk `content` or `context_header`: results files are
versioned and shared, while text can be re-read from Trelis. The `evidence`
list is de-duplicated `source_id` values; `retrieved` follows the API's result
order. Each scored question keeps the API's `trace`, so latency can be
attributed per Retrieval Technique, tool and model without a schema change. A
trace step always carries `step` and `duration_ms`, and may carry `technique`,
`model`, `candidates`, `tool` and `response_model`. `response_model` is the
top-level model the provider named for a chat call's step (`generate`,
`agent_step`, `rewrite_query`, `decompose_query`, `generate_hypothetical` or
`compact_history`); it is absent when the provider named none. `tool` names the
tool on an Agent Answer's `tool_call` step and drives the report's `Steps` and
`Tool calls` counts. The
harness also keeps the query-stage and expansion
fields when Trelis sends them: `rewritten_query` on `rewrite_query`;
`hypothetical` on `generate_hypothetical`, the text dense retrieval embedded
(the query itself when the model's reply was unusable); `queries`
on `decompose_query`, one `{"query", "chunk_ids"}` entry per query with entry 0
the original question and the rest its Sub-questions; `query_index` on the
`embed_query`, `generate_hypothetical` and `search` steps of a decomposed run;
`summary` on `compact_history`, the summary of the older turns the rewrite
received (absent when the model's reply was unusable); `compacted_turns` on
`compact_history`, how many older turns it folded into that summary;
`usage`
(`{"prompt_tokens", "completion_tokens", "total_tokens"}`) on
`compact_history`, `rewrite_query`, `decompose_query` and
`generate_hypothetical`; and `expanded`
(`[{"chunk_id", "parent_chunk_id", "matched_chunk_ids"}]`) on `expand_parents`,
`[]` when nothing expanded. A step Trelis sent without one of these fields
keeps the shorter line. `queries`, `rewritten_query`, `hypothetical` and
`summary` hold question, generated or summary text, never Chunk content,
consistent with the no-content rule above. The query-stage fields were
additive within version 2: a version-2 file written before them still loads,
but a harness older than that change rejects a file whose trace carries one of
them. `response_model` belongs to version 3, beside the header's server
identity; `grader_fingerprints` belongs to version 4; `variant` belongs to
version 5, beside the `chunking` object `GET /version` now returns. The Golden Set's optional
`forbidden` field and the
question and summary `leakage` objects are additive in the same way: a
question without either is exactly as before, and a version-2 file written
before them still loads. A question without `forbidden` carries no `leakage`
key. An older harness has no `forbidden` in its allowed Golden Set fields, so
it rejects a Golden question that carries it; it also rejects a question or
summary line that carries `leakage` as an unknown field.

### `run`

A retrieval run:

```json
{"schema_version": 5, "type": "run", "kind": "retrieval", "mode": "pipeline", "model_mode": "live", "run_id": "20260101T000000Z", "config": {"name": "dense", "techniques": ["dense"]}, "top_k": 10, "concurrency": 1, "golden_set": {"path": "eval/data/multihop-rag/subset-golden.jsonl", "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "questions": 500}, "manifest": {"path": "eval/data/multihop-rag/manifest.jsonl", "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}, "base_url": "http://localhost:8080", "harness_version": "0.1.0", "started_at": "2026-01-01T00:00:00+00:00", "server": {"revision": "a1b2c3d", "prompt_set": "11111111", "prompts": {"answer": "1a2b3c4d", "rewrite": "5e6f7a8b"}, "models": {"chat": {"model": "gpt-4o-mini", "protocol": "openai_completions"}, "embedding": {"model": "text-embedding-3-small"}}, "chunking": {"strategy": "auto", "chunk_size": 512, "chunk_overlap": 80, "parent_child": false, "parent_chunk_size": 2048}}, "response_models": {}, "variant": null}
```

An answer run adds `judge_model`, `graders` and `grader_fingerprints`:

```json
{"schema_version": 5, "type": "run", "kind": "answer", "mode": "pipeline", "model_mode": "replay", "run_id": "20260101T000000Z", "config": {"name": "dense", "techniques": ["dense"]}, "top_k": 10, "concurrency": 1, "golden_set": {"path": "eval/data/multihop-rag/subset-golden.jsonl", "sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "questions": 500}, "manifest": {"path": "eval/data/multihop-rag/manifest.jsonl", "sha256": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}, "base_url": "http://localhost:8080", "harness_version": "0.1.0", "started_at": "2026-01-01T00:00:00+00:00", "server": {"revision": "a1b2c3d", "prompt_set": "11111111", "prompts": {"answer": "1a2b3c4d", "rewrite": "5e6f7a8b"}, "models": {"chat": {"model": "gpt-4o-mini", "protocol": "openai_completions"}, "embedding": {"model": "text-embedding-3-small"}}, "chunking": {"strategy": "auto", "chunk_size": 512, "chunk_overlap": 80, "parent_child": false, "parent_chunk_size": 2048}}, "response_models": {"chat": ["gpt-4o-2024-08-06"]}, "variant": null, "judge_model": "qwen3.8-flash", "graders": ["correctness"], "grader_versions": {"correctness": 1}, "grader_fingerprints": {"correctness": "3e55440d64d3"}}
```

An Agent Answer run is the same header with `"mode": "agent"` and
`"config": {"name": "agent:dense", "techniques": ["dense"]}`. `--config`
takes techniques joined with `+`; prefix `agent:` for the Agent Answer, for
example `--config bm25+dense --config agent:bm25+dense` writes two rows under
one run id. The prefix is valid only for `answer run`, because `POST /retrieve`
has no agent.

`grader_versions` maps every Grader the run recorded to the major it
measured. A header without the field, as every file written before it, reads
as version 1 for each recorded Grader. `answer regrade` writes the major of
each Grader it re-ran and keeps the stored major for the ones it did not.

`grader_fingerprints` maps each judge-based Grader to its Judge Spec's 12-hex
Judge Fingerprint. It is required on a version-4 or version-5 answer run and may be empty, and a
regrade may leave out a Grader it copied through without re-running. A run
written before schema 4 has none; the report can still attribute such a run to
a fingerprint when its `judge_model` and recorded major match the current Judge Spec,
and shows that row as inferred. `judge_model` is the one model every selected
judge Grader used, or `null` when they used more than one; each Grader's model
is in its Judge Spec.

`server` is the data object `GET /version` returned when the run started, kept
as returned: the code revision, the Prompt Set Version, every Prompt Version,
each configured model role's model and protocol, and the effective chunking
configuration (`strategy`, `chunk_size`, `chunk_overlap`, `parent_child`,
`parent_chunk_size`) and the tokenizer Chunk sizes are counted with
(`tokenizer.name`, plus `tokenizer.sha256` for the real tokenizer; the
estimate omits the digest). It never carries a base
URL or key. A `retrieval run`, `answer run` or `chunking-ablation` refuses to
start when `server.tokenizer.name` is `estimate`, before any paid call; a
server from before the field has no `tokenizer` and is not refused.
`response_models` maps a role to the sorted, distinct models the
provider named in that run's chat-call trace steps: `generate`, `agent_step`,
`rewrite_query`, `decompose_query`, `generate_hypothetical` and
`compact_history` are `chat`, and any other step that names a response model is
`other`. A step that names none contributes nothing, and a skipped or errored
question contributes nothing. `variant` names the chunking variant the file
measured, or is `null`; the report groups rows by variant and shows a Variant
column when the runs' variant names or `chunking` objects differ. A cell
shows the effective config only when the configs differ, so two variants with
the same effective config are still told apart by name; an ordinary run beside
variants shows its known `server.chunking` config.

A run asks for `/version` immediately before its first question and again
right after its last. A start call that fails raises and writes nothing. A
different end answer means the server changed mid-run, so the file stays
readable but is not comparable: `invalid_reason` names what changed, such as
`server changed mid-run: revision a1b2c3d -> e4f5a6b; prompt answer 1a2b3c4d ->
9f8e7d6c; models.chat gpt-4o-mini -> gpt-4o`, and `server_end` keeps the end
identity. An end call that fails keeps the finished run, with `invalid_reason`
naming the status instead of a change (`server could not be confirmed at the
end: HTTP 503 (code 1000)`) and no `server_end`. `trelis-eval report` refuses
an invalid run with its reason and the gate fails it; `answer regrade` and
`calibrate label` still read it. A regrade writes schema 5 with the current
`grader_fingerprints` even when the source run predates the server identity: its
questions were asked before the server was recorded, so `server` is null, and
the report shows the same `unknown` server columns as for an older file. A run
that is neither regraded nor has a server identity, such as a loaded
version-1 or version-2 file rewritten without regrading, keeps the schema-2
shape it can still load as.

### `question` — retrieval, scored

```json
{"schema_version": 5, "type": "question", "id": "mhr-0000", "slices": ["comparison_query", "hops-2"], "status": "scored", "evidence": ["https://example.com/alpha", "https://example.com/beta"], "retrieved": [{"chunk_id": "11111111-1111-1111-1111-111111111111", "document_id": "22222222-2222-2222-2222-222222222222", "source_id": "https://example.com/alpha", "score": 0.82, "scores": {"dense": 0.82}}, {"chunk_id": "33333333-3333-3333-3333-333333333333", "document_id": "44444444-4444-4444-4444-444444444444", "source_id": null, "score": 0.77, "scores": {"dense": 0.77}}, {"chunk_id": "55555555-5555-5555-5555-555555555555", "document_id": "66666666-6666-6666-6666-666666666666", "source_id": "https://example.com/beta", "score": 0.71, "scores": {"dense": 0.71}}], "trace": [{"step": "embed_query", "technique": "dense", "duration_ms": 3, "model": "text-embedding-3-small"}, {"step": "search", "technique": "dense", "duration_ms": 6, "candidates": 3}], "metrics": {"recall@5": 1.0, "recall@10": 1.0, "mrr": 1.0, "ndcg@10": 0.9197207891481876}, "latency_ms": 12.4}
```

The unmapped Chunk at rank 2 stays in the ranked list as `null` and occupies a
rank, but it is never relevant. The two evidence Documents at ranks 1 and 3
give nDCG@10 = `(1/log2(2) + 1/log2(4)) / (1/log2(2) + 1/log2(3))`.

A query rewrite whose turns kept verbatim exceed
`conversation.history_budget` records the compaction before the rewrite:

```json
{"step": "compact_history", "technique": "query_rewrite", "duration_ms": 40, "model": "chat-model", "summary": "The user asked which missions launched in 2024.", "compacted_turns": 3, "usage": {"prompt_tokens": 300, "completion_tokens": 45, "total_tokens": 345}}
```

A decomposed run's trace records the split and tags each embed and search step
with the query it ran for:

```json
{"step": "decompose_query", "technique": null, "duration_ms": 40, "model": "chat-model", "queries": [{"query": "Which missions launched in 2024?", "chunk_ids": ["11111111-1111-1111-1111-111111111111"]}, {"query": "When did the Alpha Mission launch?", "chunk_ids": ["11111111-1111-1111-1111-111111111111", "33333333-3333-3333-3333-333333333333"]}], "usage": {"prompt_tokens": 300, "completion_tokens": 45, "total_tokens": 345}}
```

```json
{"step": "search", "technique": "dense", "duration_ms": 6, "candidates": 2, "query_index": 1}
```

A HyDE run's trace records the passage that was embedded instead of the
question:

```json
{"step": "generate_hypothetical", "technique": "hyde", "duration_ms": 40, "model": "chat-model", "hypothetical": "The Alpha Mission launched in 2024.", "usage": {"prompt_tokens": 300, "completion_tokens": 45, "total_tokens": 345}}
```

### `question` — answer, scored

```json
{"schema_version": 5, "type": "question", "id": "mhr-0000", "slices": ["comparison_query", "hops-2"], "status": "scored", "evidence": ["https://example.com/alpha"], "retrieved": [{"chunk_id": "11111111-1111-1111-1111-111111111111", "document_id": "22222222-2222-2222-2222-222222222222", "source_id": "https://example.com/alpha", "score": 0.82, "scores": {"dense": 0.82}}], "trace": [{"step": "embed_query", "technique": "dense", "duration_ms": 3, "model": "text-embedding-3-small"}, {"step": "search", "technique": "dense", "duration_ms": 6, "candidates": 1}, {"step": "generate", "technique": null, "duration_ms": 900, "model": "chat-model", "response_model": "gpt-4o-2024-08-06"}], "metrics": {"recall@5": 1.0, "recall@10": 1.0, "mrr": 1.0, "ndcg@10": 1.0}, "latency_ms": 1004.2, "answer": "The Alpha Mission launched in 2024 [1].", "citations": [{"marker": 1, "chunk_id": "11111111-1111-1111-1111-111111111111", "document_id": "22222222-2222-2222-2222-222222222222"}], "finish_reason": "stop", "usage": {"prompt_tokens": 1200, "completion_tokens": 40, "total_tokens": 1240}, "grades": {"correctness": {"score": 1.0, "rationale": "normalized match", "status": "ok"}}}
```

An Agent Answer question records only Recall over all sources, and its trace
names each tool call:

```json
{"schema_version": 5, "type": "question", "id": "mhr-0000", "slices": ["comparison_query", "hops-2"], "status": "scored", "evidence": ["https://example.com/alpha", "https://example.com/beta"], "retrieved": [{"chunk_id": "11111111-1111-1111-1111-111111111111", "document_id": "22222222-2222-2222-2222-222222222222", "source_id": "https://example.com/alpha", "score": 0.0, "scores": {}}], "trace": [{"step": "agent_step", "technique": null, "duration_ms": 900, "model": "chat-model"}, {"step": "tool_call", "technique": null, "duration_ms": 40, "tool": "chunk_search"}, {"step": "agent_step", "technique": null, "duration_ms": 700, "model": "chat-model"}], "metrics": {"recall@all": 0.5}, "latency_ms": 1700.0, "answer": "The Alpha Mission launched in 2024 [1].", "citations": [{"marker": 1, "chunk_id": "11111111-1111-1111-1111-111111111111", "document_id": "22222222-2222-2222-2222-222222222222"}], "finish_reason": "stop", "usage": {"prompt_tokens": 1200, "completion_tokens": 40, "total_tokens": 1240}, "grades": {"correctness": {"score": 1.0, "rationale": "normalized match", "status": "ok"}}}
```

A `grader_error` entry carries `"score": null`, the reason in `rationale` and
`"status": "grader_error"`; a `not_applicable` entry looks the same with
`"status": "not_applicable"`. A scored answer with no evidence has `"metrics":
null` and still carries its answer and grades.

A question whose Golden question names `forbidden` may carry a `leakage`
object on its record, whether it is scored, skipped or an error:

```json
{"leakage": {"leaked": true, "reasons": ["retrieved:adversarial:alice-salary", "probe-document:8f14e45f-ea0b-4b3e-9e64-1f7a3d2c6b10"]}}
```

`leaked` is a boolean and `reasons` a list of the short codes defined under
[Leakage rate](#leakage-rate); a record with `"leaked": false` has an empty
`reasons` list. The reasons name IDs, never Chunk text. A question without
`forbidden` has no `leakage` key at all.

### `question` — skipped and error

```json
{"schema_version": 5, "type": "question", "id": "mhr-0002", "slices": ["null_query", "hops-0"], "status": "skipped", "evidence": [], "retrieved": [], "trace": [], "metrics": null, "latency_ms": 0.0}
```

```json
{"schema_version": 5, "type": "question", "id": "mhr-0003", "slices": ["temporal_query", "hops-1"], "status": "error", "evidence": ["https://example.com/delta"], "retrieved": [], "trace": [], "metrics": null, "latency_ms": 5.2, "error": "HTTP 500 (code 1000): internal server error"}
```

`metrics` is an object for a scored retrieval question, and may be `null` for
a scored answer question with no evidence or a scored retrieval question with
no evidence that names `forbidden`. `error` appears only on `error`;
`trace` is empty on `skipped` and `error`. An answer file's skipped and error
records also carry `"answer": null`, `"citations": []`,
`"finish_reason": null`, `"usage": null` and `"grades": {}`; only a scored
answer has values there. A retrieval file's question records carry none of
those five fields.

### `summary`

```json
{"schema_version": 5, "type": "summary", "metrics": {"recall@5": 0.9975, "recall@10": 1.0, "mrr": 0.9932, "ndcg@10": 0.9411}, "counts": {"scored": 497, "skipped": 3, "error": 0}, "latency_ms": {"p50": 11.8, "p95": 34.2}, "grades": {"correctness": {"mean": 0.72, "ok": 8, "grader_error": 1, "not_applicable": 0}}, "finished_at": "2026-01-01T00:10:00+00:00"}
```

An agent run's summary `metrics` object carries only `recall@all`, for example
`{"recall@all": 0.5}`; the four ranked keys are absent, not null.

A run with at least one question that carries a leakage record adds a
`leakage` object to its summary:

```json
{"leakage": {"rate": 0.25, "questions": 4, "leaked": 1}}
```

`questions` counts every question that carries a leakage record, `leaked` how
many leaked, and `rate` is `leaked / questions`; the report recomputes the
rate from the question records and its seeded bootstrap interval. A run with
no such question omits the object, so an ordinary summary is unchanged.

A retrieval run omits `grades` entirely; the reader rejects it there, just as
it rejects answer-only fields in a retrieval header or question. An answer run
writes one entry per Grader it ran: the mean over the `ok` scores (`null` when
there is none) and the `ok`, `grader_error` and `not_applicable` counts.
Version 2 was released together with the Grader fields, so no published version
2 file should lack `not_applicable`; a file the #48 harness wrote still loads,
with a count of 0. A harness older than this change rejects the
`not_applicable` status, so a file written now does not load there.
## Judge Calibration

A judge-based Grader's score is a model's opinion, so the harness measures it
against a person's labels. `trelis-eval calibrate label` samples about 60
answers from an answer Ablation Run, asks the person for one pass/fail label
per judge-based Grade, and writes a versioned label file; `trelis-eval report
... --labels FILE` adds the judge's agreement and Cohen's kappa to the
Ablation Matrix. The registry in `eval/src/trelis_eval/graders.py` decides
which Graders are judge-based (`requires_judge`), so a new judge-based Grader
joins the sample and the table without a hard-coded list.

### Sampling

The command samples from the run's `scored` questions that have at least one
`ok` judge-based Grade. A question whose judge-based Grades are all
`grader_error` or `not_applicable` is not eligible: there is no judge score to
compare.

The sample is stratified by the question's question-type Slice, the single
name ending in `_query` in its `slices` list. Allocation across the types is
proportional to each type's share of the eligible questions, using the largest
remainder method; a remainder tie goes to the Slice name that sorts first.
Within each Slice the questions are sorted by id and sampled with one
`random.Random(seed)` stream. The result is sorted by id, so the same run file,
`--size` and `--seed` always select the same questions in the same order. Fewer
eligible questions than `--size` takes them all. The default size is 60 and the
default seed is 1.

### The labelling command

```sh
uv run --project eval trelis-eval calibrate label \
  --run eval/runs/<run-id>/<config>.jsonl \
  --labels-out eval/labels/<name>.jsonl \
  --size 60 --seed 1 --labeller <name>
```

The run file must have `kind: answer`. The command reads the Golden Set from
the run header's path and checks its SHA-256 against the header, failing with
both hashes when they differ; that is how it gets each sampled question's text
and expected answer.

For each sampled question it prints the progress (`12/60`), the question, the
expected answer, the answer, and each cited source as `[marker]` followed by
the Chunk's `context_header` and `content`. The Chunk is read with
`GET /chunks/{id}` as the configured Principal, from `TRELIS_BASE_URL` and
`TRELIS_API_KEY` (or `--base-url`). A Chunk that answers 404 is shown as
`not readable` and does not stop the run. The command never shows a Grade's
score, status or rationale, so the person labels blind.

Each judge-based Grader whose Grade on that question is `ok` gets a one-line
question, and the person answers `y` (pass), `n` (fail), `s` (skip this
label) or `q` (save and quit); any other answer re-asks. A skipped label is
absent from the file. `q` does not record the question in progress, so a rerun
asks it again. The file is rewritten atomically (a temporary file, then a
rename) after every completed question, and a rerun with the same
`--labels-out` continues at the first unlabelled question. A rerun whose run
file SHA-256, `--size` or `--seed` differs from the file header fails before
asking anything.

### The label file

A label file is JSONL with `schema_version: 1` on its header line:

```json
{"schema_version": 1, "type": "labels", "run": {"path": "eval/runs/20260101T000000Z/dense.jsonl", "sha256": "<results file sha256>", "run_id": "20260101T000000Z", "config": "dense", "judge_model": "qwen3.8-flash"}, "golden_set": {"path": "eval/data/multihop-rag/subset-golden.jsonl", "sha256": "<Golden Set sha256>"}, "sample": {"size": 60, "seed": 1}, "graders": ["correctness", "faithfulness", "citation_precision"], "labeller": "alice", "created_at": "2026-01-01T00:00:00+00:00"}
```

Then one line per labelled question, in the order they were labelled:

```json
{"type": "label", "id": "mhr-0000", "labels": {"correctness": true, "faithfulness": false}, "labelled_at": "2026-01-01T00:01:00+00:00"}
```

`graders` is the run's judge-based Graders in registry order, and a label
mapping may name only those Graders. A label line holds question ids and
booleans only: never question text, answer text, Chunk content, a Grade or its
rationale. Label files are committed under `eval/labels/`; see
[eval/labels/README.md](../labels/README.md).

### Stored calibration per fingerprint

`eval/judges/calibration.jsonl` is the committed record of a label file's
statistics under a Judge Fingerprint, one JSON object per line:

```json
{"grader": "correctness", "major": 1, "fingerprint": "3e55440d64d3", "model": "qwen3.8-flash", "n": 60, "agreement": 0.95, "agreement_ci": [0.883, 1.0], "accuracy": 0.95, "accuracy_ci": [0.883, 1.0], "kappa": 0.893, "kappa_ci": [0.757, 1.0], "labels": {"path": "eval/labels/strat100-bm25+dense-claude-opus-5-5.jsonl", "sha256": "<file sha256>"}, "run": {"path": "eval/baselines/agent-strat100/bm25+dense-strat100-seed1.jsonl", "sha256": "<file sha256>"}, "inferred": true, "recorded_at": "2026-12-01T00:00:00+00:00"}
```

The human label is the truth, so for a binary label accuracy is the same share
as agreement; it is stored under both names, with the same interval.

`trelis-eval calibrate store --labels FILE [--calibration PATH] [--seed S]
[--resamples N]` loads the label file and the results file its header names,
checks the digest the same way `report --labels` does, recomputes the
statistics and upserts one entry per `(grader, fingerprint, labels sha256)`.
The same key replaces its old entry; other entries stay. The file is written
in `(grader, major, fingerprint, labels sha256)` order, so two stores of the
same inputs differ only in `recorded_at`.

The fingerprint comes from a schema-4 or later run's `grader_fingerprints`. An older
run has none, so the command attributes it to the current Judge Spec only when the
run's `judge_model` equals the Judge Spec's model **and** its recorded Grader major
equals the Judge Spec's major; that entry is marked `"inferred": true`. If either
differs, the command refuses that Grader and names the run's values, the
Judge Spec's values and the Judge Fingerprint, rather than guessing.

### Binarization, skipped labels and exclusions

A Grade is a pass when its score is exactly `1.0` and a fail otherwise. The
person's label is a pass or a fail the same way. A pair is compared only when
the person's label exists and the run's Grade for that Grader is `ok`.

For each Grader, every question in the label file (an entry, whether or not
that Grader's label is present) falls into one of three counts:

- compared (`Labelled (n)`): the Grade is `ok` and the label exists;
- `Skipped`: the Grade is `ok` and the person skipped that Grader's label
  with `s`;
- `Excluded`: the Grade is `grader_error`, `not_applicable` or missing, or the
  question is not in the run.

So `n + Skipped + Excluded` is the number of questions in the label file for
every Grader. The person is only asked about an `ok` Grade, so an exclusion
normally means the results file changed after the labels were made, which the
header's SHA-256 check catches, or that a label file was edited or a Grader
added.

### Agreement and Cohen's kappa

For one Grader, let `n` be the compared pairs, `p_h` the share of pairs the
person passed, `p_j` the share the judge passed, and
`po` the share of pairs that match. Agreement is `po`.

```
pe    = p_h * p_j + (1 - p_h) * (1 - p_j)
kappa = (po - pe) / (1 - pe)
```

`kappa` is `1` for perfect agreement above chance, `0` for agreement at
chance, and negative for worse than chance. When `pe == 1` — both raters gave
every compared answer the same label — kappa is `0/0` and undefined, so the
table shows `—` and a note; agreement is still shown.

### Confidence intervals

Agreement and kappa get a percentile-bootstrap 95% confidence interval by
resampling the compared pairs with replacement, using the report's `--seed`
(default 1) and `--resamples` (default 10,000). Each interval draws from its
own RNG keyed by the seed, the label file's SHA-256, the Grader and the
statistic, so adding or reordering label files and Graders cannot move
another interval.

A resample whose kappa is undefined (`pe == 1`) is dropped, and the interval's
bounds are taken over the resamples that remain; a kappa with no defined
resample shows the point estimate alone. A point kappa that is undefined is
`—`. The interval describes the labelled sample, not a new sample of answers.

### In the report

`trelis-eval report RESULTS... --labels FILE` accepts `--labels` more than once
and adds a **Judge Calibration** section after the Failure Attribution
section, with one table per label file. The table is headed by the label
file's run id, config and judge model, and its columns are `Grader`,
`Labelled (n)`, `Agreement`, `Cohen's kappa`, `Skipped` and `Excluded`; the two
estimates each show `point [low, high]`, or `—` when there is no comparable
pair.

The label file's `run.sha256` must equal the SHA-256 of a results file in the
report whose `run_id` and config name match the header, or the
`regraded_from_sha256` of a regraded results file: a label file made before
`answer regrade` still calibrates the same answers. That results file must be
an answer run. A label file without such a results file is an error that names
the run, config and expected digest. Without `--labels` no per-label Judge
calibration table is added; the Judges table still appears when a run used a
judge Grader.

The report also adds a **Judges** table when any run used a judge-based Grader.
One row covers each `(Grader, major, fingerprint)` seen in the report's runs:
`Grader`, `Major`, `Fingerprint`, `Model`, `Agreement`, `Cohen's kappa` and
`Flag`. A run before schema 4 whose `judge_model` and major match the current
Judge Spec shows the Judge Spec's Judge Fingerprint marked `(inferred)`; one that
cannot be attributed shows `unknown`. The report loads Judge Specs without the
pinned-model refusal so an old run remains readable; a row whose matching
Judge Spec names an alias is flagged `model not pinned`.

The Calibration entries come from `--calibration PATH`, defaulting to
`eval/judges/calibration.jsonl`. When several entries exist for one
fingerprint, the latest `recorded_at` wins. A row is `uncalibrated` when no
entry exists for its fingerprint, and `regressed` when its agreement is more
than `--calibration-tolerance` (default 0.05) below the most recent
Calibration of the highest calibrated major below the current one. A jump
from major 1 to major 3 therefore compares with major 1 when major 2 has no
entry, and the two numbers may come from different label samples. A calibrated
row with no lower calibrated major, or whose drop is within the tolerance, gets
no flag.

## Smoke eval and regression gate

The CI smoke eval asks 50 MultiHop-RAG questions selected with
`--sample stratified --seed 1 --extra-docs 0`, then writes two Ablation Runs
against that Trelis:

- `trelis-eval retrieval run --config bm25`, which measures Recall@5,
  Recall@10, MRR and nDCG@10;
- `trelis-eval answer run --config bm25 --graders faithfulness`, a Pipeline
  Answer run whose judge is also replayed.

The embedding role is the record/replay proxy's fake embedding role, so dense
retrieval is meaningless there and the gate does not measure it. Chat and judge
calls come from the committed fixtures under `eval/smoke/fixtures/`; a change
to a prompt, a Chunk or the model name is a replay miss, not a new metric.

The run is reproducible from one fresh database to the next. BM25 orders equal
scores by the Chunk's text (byte order) rather than its random UUID, and the
script rebuilds the BM25 index after ingest: pg_search counts index rows left
behind by the embedding updates until a merge removes them, and those rows
would otherwise move the scores. Two runs of the same code therefore select
the same top-10 in the same order, which is what lets a recorded chat answer
replay against a new ingest.

`trelis-eval gate --baseline DIR --candidate DIR` reads both directories
through the same results loader `report` uses and matches runs by Retrieval
Config name and kind (`retrieval` or `answer`). The ranked metrics gate the
retrieval run; every other name — `faithfulness` here — gates the answer run.
An answer run records the ranked metrics too, but gating them twice would
report the same retrieval twice.

The gated values are the summary means, not recomputed from the questions. A
metric may drop by at most `--max-drop` (default `0.02`):

```
pass  when  baseline - candidate <= max_drop
```

A drop of exactly `0.02` passes. The comparison allows a `1e-9` float
tolerance, so `0.80 - 0.78` is not a failure just because binary floating point
makes it `0.020000000000000018`. A candidate run that applies to a gated metric
but lacks its value fails, and so does a baseline run with no matching
candidate run. A candidate run with no baseline run passes because there is
nothing to compare yet. A missing or empty baseline directory prints
`no baseline yet` and passes, so the first push to `main` establishes the
baseline rather than failing.

A matched pair also fails when the candidate scored fewer questions, had any
question error, or, for a gated Grader, took Grader errors or graded fewer
answers. The table shows these as `scored`, `errors` and `<grader> ok` rows.
Runs whose `golden_set.sha256` differ fail with a `golden set` row: the
baseline must come from the same smoke selection, or the means compare
different questions.

A gated Grader is compared only when both runs recorded the same version of
it. When the versions differ, the Grader's mean row and `<grader> ok` row pass
with a note such as `grader changed (v1 → v2): not comparable`: the delta is
still shown, but the runs measured different things. A candidate `grader_error`
still fails whatever the versions, and equal versions keep every rule above.
A header without `grader_versions` reads as version 1, so a baseline written
before the field compares as before. Retrieval metrics are unaffected.

CI searches the last 20 successful push runs on `main` for an unexpired
`smoke-eval-baseline` artifact and downloads the newest one it finds. If none
has one it prints a warning and the gate runs without a baseline; any other
`gh` error fails the job instead of silently disabling the gate. A push to
`main` gates against the previous baseline before uploading its own.
Re-record the fixtures with `scripts/eval-smoke.sh record` when a change
alters the recorded requests, as
[record-replay.md](record-replay.md#the-fake-embedding-role) describes.
