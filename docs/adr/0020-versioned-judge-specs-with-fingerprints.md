# Judge Specs live as YAML, and a Judge Fingerprint names one exact judge

Before #267 each judge-based Grader's prompt was a Python string constant, its model came from `--judge-model` or `TRELIS_EVAL_JUDGE_MODEL`, and its version was a hand-bumped integer. Nothing tied a stored Grade to the prompt, model and request parameters that produced it, so a prompt edit and a model alias swap were both invisible in the results file. #267 moves the judge definition into a versioned Judge Spec and gives each exact spec a Judge Fingerprint. This ADR records the format, why there are two identities, why the judge is held to a stricter model rule than the service's model roles, and how Calibration follows the fingerprint.

## One YAML file per judge-based Grader

`eval/judges/<name>.yaml` holds one Judge Spec per judge-based Grader. The file name is the Grader name, and every field is data a non-Python change can touch.

```yaml
name: faithfulness
major: 2
model: qwen3.8-flash
params: {temperature: 0}
parser: claims-v1
prompt: |-
  You check whether an answer is faithful to the sources it cites.
  Question: {question}
  ...
```

- `name` must equal the file stem and name a registered judge-based Grader.
- `major` is a positive integer and is what a results file records in `grader_versions`.
- `model` must name one immutable release. The rule is below.
- `params` is a flat map of scalars and is merged into the judge request body after `model` and `messages`; a Judge Spec may not set those two fields.
- `parser` names the scoring code beside the Grader. The code declares the id, and a scoring change must bump it in both places.
- `prompt` is a `str.format` template; its placeholders must be exactly the fields that Grader fills.

`eval/src/trelis_eval/judge_specs.py` loads `eval/judges` relative to the package, validates every field, and refuses the whole set on the first pass with every problem named by file. Grading and Calibration load the strict set. The report loads the same files with `require_pinned=False`, because a report of an old run must still be readable after a provider alias starts moving; it flags that row `model not pinned` instead.

## Major vs Judge Fingerprint

A Grader's major answers "are these Grades comparable with earlier Grades?". It is bumped when the prompt, the parser's scoring rule or another field changes what the Grade means. A major is deliberately coarse: a typo fix in a rationale sentence and a new scoring rule both make Grades incomparable, but a reader does not need to know which prompt text produced a particular row.

A Judge Fingerprint answers "was this exactly the judge that produced this run?". It is the first 12 hex characters of the sha256 over a canonical JSON of the parsed `{name, major, model, params, parser, prompt}`, with sorted keys and compact separators. Comments, indentation and YAML folding do not change it; any field change does.

The two identities are both recorded. `grader_versions` is the comparable identity the gate and the report's Grader columns use. `grader_fingerprints` is the exact identity Calibration uses, and a schema-4 answer header records it for every judge-based Grader the run (re)graded; a regrade may keep an older fingerprint for a Grader it copied through. A committed test pins every `(name, major)` fingerprint: an editor either bumps the major because the Grades changed meaning, or updates the pin because they still mean the same thing.

A regrade writes schema 4 with the current fingerprints even when the run predates the server identity. Its questions were asked before the server was recorded, so `server` is null, but its Grades were produced now by known Judge Specs, and dropping the fingerprints would let a later inference attribute them to a different spec.

## The judge is held to an immutable model, stricter than a service model role

A service role's `base_url` and `model` are operator configuration; changing the chat model changes answers and the report banners it, but the service can still run. A judge is the measuring stick for every Grade and every Calibration number, so a moving judge silently changes the meaning of a score.

`is_pinned_model` therefore refuses an alias and accepts only provider snapshot formats, each a named regex:

| Provider | Format | Example |
| --- | --- | --- |
| OpenAI/Qwen | `-YYYY-MM-DD` | `gpt-4.1-2025-04-14` |
| Anthropic | `-YYYYMMDD` | `claude-3-7-sonnet-20250219` |
| Bedrock Anthropic | `anthropic.…-YYYYMMDD-vN:N` | `anthropic.claude-3-5-sonnet-20241022-v2:0` |
| Vertex Anthropic | `@YYYYMMDD` | `claude-3-5-haiku@20241022` |
| Gemini | `-NNN` | `gemini-2.0-flash-001` |
| Mistral | `-YYMM` | `mistral-large-2411` |
| DeepSeek | `-MMDD` | `deepseek-v4-flash-0731` |

Any name containing `latest`, `preview` or `exp` is refused before the table, so a preview that happens to end in a date is still an alias. `qwen3.8-flash` is the one exact-name allow-list entry: it is the judge every committed run used, the provider publishes it as a fixed release, and its name has no stamp to check. Adding another allow-list name needs the same evidence that the tag does not move.

Refusal happens when the Judge Specs load for grading or Calibration, naming the file and model. The report is the exception described above: it loads the Judge Spec and shows the flag, because refusing there would hide the runs that already exist.

## Why `--judge-model` is gone

With the model in the Judge Spec, a flag or environment variable that names another model is a second source of truth. It can disagree with the Judge Spec that also records the parser and prompt, and it makes the recorded judge model depend on the caller rather than on the file under review. Removing `--judge-model` and `TRELIS_EVAL_JUDGE_MODEL` leaves `--judge-base-url` and `TRELIS_EVAL_JUDGE_API_KEY` as the endpoint and credential, and the Judge Spec as the model, prompt, params and parser.

The record/replay proxy keys a judge call on the request body. A spec's model is therefore part of the fixture key, and a model change is a visible miss rather than a silently different Grade.

## Calibration follows the Judge Fingerprint

A label file measures a run against a person's labels. `trelis-eval calibrate store` attributes each measured Grader to a fingerprint and upserts `eval/judges/calibration.jsonl`, one entry per `(grader, fingerprint, labels sha256)`. A schema-4 run names the fingerprint directly.

An older run has no `grader_fingerprints`. It is attributed to the current Judge Spec only when its `judge_model` equals the Judge Spec's model and its recorded Grader major equals the Judge Spec's major; that entry is marked `inferred: true`. If either differs, the command refuses that Grader and names both sides. Inference is intentionally narrow: the two fields are the only evidence an older file carries, and a wrong attribution would make a calibration look like it belongs to a spec it never ran.

The report's Judges table shows the stored agreement and Cohen's kappa per fingerprint. A row is `uncalibrated` when no entry exists and `regressed` when its agreement is more than the tolerance below the most recent Calibration of the highest calibrated major below the current one. The baseline and the current row may come from different label samples; the table is a warning, not a significance test.

For binary labels with the human label as truth, accuracy is the same share as agreement. `calibrate store` keeps both fields and their intervals, as #267 asked, even though the report shows agreement and kappa.

## Why `params` stays `{temperature: 0}`

Every committed and smoke judge fixture was recorded with a request body containing exactly `model`, `messages` and `temperature: 0`. The fixture key is the request body, not the Judge Spec file, so adding a parameter or changing the temperature would turn every recorded judge call into a miss. The params field exists so a future Judge Spec can pin another sampling parameter deliberately; today it stays at the recorded body.

## Considered Options

- **Keep `--judge-model` as an override.** Rejected: two sources of the model, a recorded judge model that can disagree with the prompt spec, and fixtures that key on whichever one the caller used.
- **Use only a fingerprint, no major.** Rejected: the gate and the report's Grader columns need a short, human-readable "these Grades are comparable" value; a 12-hex digest does not say what changed.
- **Use only a major, no fingerprint.** Rejected: two prompt edits under one major would share a Calibration entry, so a change in agreement could not be attributed to an exact judge.
- **Accept a dated preview or `latest` alias.** Rejected: a date in a preview name does not make the provider tag immutable, and a `latest` tag can change under a fixed name.
- **Infer every older run to the current Judge Spec.** Rejected: it would attribute Grades produced by a different model or major to today's judge.
- **Hash the YAML file bytes.** Rejected: comments and formatting would create fingerprints that change nothing the model reads.
- **Refuse an unpinned model in the report too.** Rejected: a report of an existing run must still be readable and show the problem; the flag is the report's job.

## Consequences

- A Judge Spec edit is a YAML diff plus a decision: bump `major` (new meaning) or update the pinned fingerprint (same meaning).
- A schema-4 answer run names both its Grader majors and its exact Judge Fingerprints; a v1–v3 run names only the majors and may be inferred.
- The smoke eval's record/replay replay must still report zero misses; a prompt, model or params change that alters the body is a miss, not a new Grade.
- A provider alias or a preview model stops grading and Calibration before any paid call, while the report still shows the runs and flags the row.
- Calibration is per exact judge, so changing a judge means a new Calibration entry, not an overwritten one; the old entry remains for a report of an old run.
