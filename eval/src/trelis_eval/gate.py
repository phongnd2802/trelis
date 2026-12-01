"""A regression gate over a baseline and a candidate set of Ablation Runs (#53).

The smoke eval writes one retrieval and one answer run; CI compares them with
the baseline artifact from the latest successful push run on ``main``. A gated
metric may drop by at most ``--max-drop``; a missing candidate value fails,
while a missing or empty baseline passes with "no baseline yet". A matched pair
also fails on question or Grader errors, fewer scored questions, fewer graded
answers, or a different Golden Set. A gated Grader whose recorded version
changed between the runs passes its rows with a "not comparable" note, because
the two runs measured different things; a candidate Grader error still fails.
"""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import dataclass

from .ablation_run import (
    METRIC_NAMES,
    RECALL_ALL,
    AblationRun,
    AblationRunFile,
    RunKind,
    RunSummary,
)

DEFAULT_METRICS = ("recall@10", "faithfulness")
"""The metrics the smoke eval gates unless ``--metrics`` names others."""

DEFAULT_MAX_DROP = 0.02
"""The largest drop a gated metric may show and still pass."""

_TOLERANCE = 1e-9
"""Float slack for an exact-threshold drop such as 0.80 - 0.78."""


@dataclass(frozen=True)
class RunKey:
    """The config and kind a baseline run and a candidate run are matched on."""

    config: str
    kind: RunKind


@dataclass(frozen=True)
class GateRow:
    """One gated metric of one matched pair of Ablation Runs."""

    config: str
    kind: RunKind
    metric: str
    baseline: float | None
    candidate: float | None
    passed: bool
    note: str | None = None
    decimals: int = 4

    @property
    def delta(self) -> float | None:
        """The candidate value minus the baseline value, or None."""
        if self.baseline is None or self.candidate is None:
            return None
        return self.candidate - self.baseline


@dataclass(frozen=True)
class GateResult:
    """Every gated row, or the fact that there was no baseline to compare."""

    rows: tuple[GateRow, ...]
    no_baseline: bool = False

    @property
    def failed(self) -> bool:
        """Whether any gated row failed."""
        return any(not row.passed for row in self.rows)


def gate_metric(run: AblationRun, metric: str) -> float | None:
    """Read one metric from a run's summary.

    A ranked metric comes from the summary's metric means; ``recall@all`` from
    its own field; anything else names a Grader and comes from that Grader's
    mean. A value the summary does not carry is None.
    """
    if metric == RECALL_ALL:
        return run.summary.recall_all
    ranked = run.summary.metrics.get(metric)
    if ranked is not None:
        return ranked
    grade = run.summary.grades.get(metric)
    return None if grade is None else grade.mean


def evaluate_gate(
    baseline: Sequence[AblationRunFile],
    candidate: Sequence[AblationRunFile],
    *,
    metrics: Sequence[str] = DEFAULT_METRICS,
    max_drop: float = DEFAULT_MAX_DROP,
) -> GateResult:
    """Compare every candidate run with its baseline run, matched by config and kind.

    Besides the gated metrics, a matched pair fails when the candidate scored
    fewer questions, had a question error, or lost Grader answers or took
    Grader errors. A different Golden Set digest fails the pair: the two runs
    were not scored on the same questions. A metric is checked on the run kind
    it applies to; a candidate run that lacks a gated metric fails even when
    the baseline lacks it too, a metric only the baseline carries also fails,
    and a candidate run with no baseline run passes with a note. When both
    runs list a gated Grader under different versions, its rows pass with a
    not-comparable note instead; a candidate Grader error still fails. A run
    the harness marked invalid fails the gate with its reason and is not
    compared.
    """
    if not metrics:
        raise ValueError("the gate needs at least one metric")
    if max_drop < 0:
        raise ValueError(f"max_drop must not be negative, got {max_drop}")

    baseline_index = _index(baseline, "baseline")
    candidate_index = _index(candidate, "candidate")
    rows: list[GateRow] = []

    for key in sorted(set(baseline_index) | set(candidate_index), key=_sort_key):
        baseline_file = baseline_index.get(key)
        candidate_file = candidate_index.get(key)
        invalid_rows = []
        if baseline_file is not None and baseline_file.run.invalid_reason is not None:
            invalid_rows.append(_invalid_row(key, "baseline", baseline_file))
        if candidate_file is not None and candidate_file.run.invalid_reason is not None:
            invalid_rows.append(_invalid_row(key, "candidate", candidate_file))
        if invalid_rows:
            rows.extend(invalid_rows)
            continue
        if candidate_file is None:
            for metric in metrics:
                if not _applies(metric, key.kind):
                    continue
                baseline_value = gate_metric(baseline_file.run, metric)
                if baseline_value is not None:
                    rows.append(_missing_candidate_row(key, metric, baseline_value))
            continue
        if baseline_file is None:
            for metric in metrics:
                if not _applies(metric, key.kind):
                    continue
                candidate_value = gate_metric(candidate_file.run, metric)
                if candidate_value is not None:
                    rows.append(_no_baseline_row(key, metric, candidate_value))
            continue
        rows.extend(_pair_rows(key, baseline_file, candidate_file, metrics, max_drop))

    return GateResult(rows=tuple(rows), no_baseline=not baseline)


def _pair_rows(
    key: RunKey,
    baseline_file: AblationRunFile,
    candidate_file: AblationRunFile,
    metrics: Sequence[str],
    max_drop: float,
) -> list[GateRow]:
    """Build every row for one baseline/candidate run pair."""
    rows: list[GateRow] = []
    golden_row = _golden_set_row(key, baseline_file, candidate_file)
    if golden_row is not None:
        rows.append(golden_row)

    baseline_run = baseline_file.run
    candidate_run = candidate_file.run
    for metric in metrics:
        if not _applies(metric, key.kind):
            continue
        baseline_value = gate_metric(baseline_run, metric)
        candidate_value = gate_metric(candidate_run, metric)
        change = _grader_change(baseline_run, candidate_run, metric)
        if candidate_value is None:
            if change is not None:
                rows.append(
                    _row(
                        key,
                        metric,
                        baseline_value,
                        None,
                        True,
                        _grader_changed_note(*change),
                    )
                )
            else:
                rows.append(_missing_candidate_row(key, metric, baseline_value))
            continue
        if baseline_value is None:
            if change is not None:
                rows.append(
                    _row(
                        key,
                        metric,
                        None,
                        candidate_value,
                        True,
                        _grader_changed_note(*change),
                    )
                )
            else:
                rows.append(_no_baseline_row(key, metric, candidate_value))
            continue
        drop = baseline_value - candidate_value
        rows.append(
            _row(
                key,
                metric,
                baseline_value,
                candidate_value,
                True if change is not None else drop <= max_drop + _TOLERANCE,
                _grader_changed_note(*change) if change is not None else None,
            )
        )

    rows.extend(_stat_rows(key, baseline_run.summary, candidate_run.summary))
    for metric in metrics:
        if not _applies(metric, key.kind) or not _is_grader_metric(metric):
            continue
        grader_row = _grader_ok_row(key, metric, baseline_run, candidate_run)
        if grader_row is not None:
            rows.append(grader_row)
    return rows


def _invalid_row(key: RunKey, side: str, run_file: AblationRunFile) -> GateRow:
    """Fail one side of a pair that the harness marked invalid."""
    return _row(
        key,
        "server",
        None,
        None,
        False,
        f"{side} run is invalid: {run_file.run.invalid_reason}",
        decimals=0,
    )


def _golden_set_row(
    key: RunKey, baseline_file: AblationRunFile, candidate_file: AblationRunFile
) -> GateRow | None:
    """Fail a pair whose runs were scored on different Golden Sets."""
    baseline_sha = baseline_file.golden_set.sha256
    candidate_sha = candidate_file.golden_set.sha256
    if baseline_sha == candidate_sha:
        return None
    return _row(
        key,
        "golden set",
        None,
        None,
        False,
        f"different Golden Sets ({baseline_sha[:12]} != {candidate_sha[:12]}); "
        "the baseline must come from the same smoke selection",
        decimals=0,
    )


def _stat_rows(key: RunKey, baseline: RunSummary, candidate: RunSummary) -> list[GateRow]:
    """Build the scored and question-error rows every matched pair carries."""
    scored_passed = candidate.scored >= baseline.scored
    rows = [
        _count_row(
            key,
            "scored",
            baseline.scored,
            candidate.scored,
            scored_passed,
            None if scored_passed else "candidate scored fewer questions",
        )
    ]
    errors_passed = candidate.error == 0
    errors_note = None
    if not errors_passed:
        errors_note = f"candidate had {_plural(candidate.error, 'question error')}"
    rows.append(
        _count_row(key, "errors", baseline.error, candidate.error, errors_passed, errors_note)
    )
    return rows


def _grader_ok_row(
    key: RunKey, metric: str, baseline: AblationRun, candidate: AblationRun
) -> GateRow | None:
    """Fail when a gated Grader took errors or graded fewer answers.

    A changed Grader version passes the count row with a not-comparable note,
    because the two runs measured different things; a candidate Grader error
    still fails whatever the versions.
    """
    baseline_grade = baseline.summary.grades.get(metric)
    candidate_grade = candidate.summary.grades.get(metric)
    if baseline_grade is None or candidate_grade is None:
        return None
    change = _grader_change(baseline, candidate, metric)
    notes: list[str] = []
    if candidate_grade.grader_error > 0:
        passed = False
        notes.append(f"candidate had {_plural(candidate_grade.grader_error, 'Grader error')}")
        if candidate_grade.ok < baseline_grade.ok:
            notes.append("candidate graded fewer answers")
    elif change is not None:
        passed = True
        notes.append(_grader_changed_note(*change))
    else:
        passed = candidate_grade.ok >= baseline_grade.ok
        if not passed:
            notes.append("candidate graded fewer answers")
    return _count_row(
        key,
        f"{metric} ok",
        baseline_grade.ok,
        candidate_grade.ok,
        passed,
        "; ".join(notes) if notes else None,
    )


def _grader_change(
    baseline: AblationRun, candidate: AblationRun, metric: str
) -> tuple[int, int] | None:
    """Return both versions when a gated Grader changed between the two runs."""
    if not _is_grader_metric(metric):
        return None
    if metric not in baseline.graders or metric not in candidate.graders:
        return None
    baseline_version = baseline.grader_version(metric)
    candidate_version = candidate.grader_version(metric)
    if baseline_version == candidate_version:
        return None
    return baseline_version, candidate_version


def _grader_changed_note(baseline_version: int, candidate_version: int) -> str:
    """Explain why a gated Grader's rows pass without comparing."""
    return f"grader changed (v{baseline_version} → v{candidate_version}): not comparable"


def _count_row(
    key: RunKey,
    metric: str,
    baseline: int,
    candidate: int,
    passed: bool,
    note: str | None = None,
) -> GateRow:
    """Build a row whose values are counts, shown without decimals."""
    return _row(key, metric, float(baseline), float(candidate), passed, note, decimals=0)


def _no_baseline_row(key: RunKey, metric: str, candidate_value: float) -> GateRow:
    """The row for a candidate metric with no baseline value to compare."""
    return _row(key, metric, None, candidate_value, True, "no baseline")


def _missing_candidate_row(key: RunKey, metric: str, baseline_value: float | None) -> GateRow:
    """The row for a gated metric a candidate run does not carry."""
    return _row(key, metric, baseline_value, None, False, "missing from candidate")


def _plural(count: int, singular: str) -> str:
    """``count`` followed by the singular or plural noun."""
    return f"{count} {singular}" if count == 1 else f"{count} {singular}s"


def _is_grader_metric(metric: str) -> bool:
    """Whether a gated metric names a Grader rather than a ranked metric."""
    return metric not in METRIC_NAMES and metric != RECALL_ALL


def format_gate(result: GateResult) -> str:
    """Render the gate's rows as one small table per matching run pair."""
    if result.no_baseline and not result.failed:
        return "no baseline yet: no Ablation Run results to compare; the gate passes."
    if not result.rows:
        return "no gated metric in these results; the gate passes."

    lines: list[str] = []
    current: RunKey | None = None
    for row in result.rows:
        group = RunKey(row.config, row.kind)
        if group != current:
            if lines:
                lines.append("")
            lines.append(f"{row.config} ({row.kind.value})")
            lines.append(f"{'metric':<20} {'baseline':>9} {'candidate':>9} {'delta':>9}  result")
            current = group
        baseline = "n/a" if row.baseline is None else f"{row.baseline:.{row.decimals}f}"
        candidate = "n/a" if row.candidate is None else f"{row.candidate:.{row.decimals}f}"
        delta = "n/a" if row.delta is None else f"{row.delta:+.{row.decimals}f}"
        verdict = "PASS" if row.passed else "FAIL"
        if row.note is not None:
            verdict += f" ({row.note})"
        lines.append(f"{row.metric:<20} {baseline:>9} {candidate:>9} {delta:>9}  {verdict}")
    return "\n".join(lines)


def _applies(metric: str, kind: RunKind) -> bool:
    """Whether a gated metric belongs to a run of this kind.

    The four ranked metrics gate the retrieval run, which measures them on
    their own. Every other name gates the answer run: a Grader mean, or an
    Agent Answer's ``recall@all``. An answer run also records the ranked
    metrics, but gating them twice would report the same retrieval twice.
    """
    if metric in METRIC_NAMES:
        return kind is RunKind.RETRIEVAL
    return kind is RunKind.ANSWER


def _index(files: Sequence[AblationRunFile], side: str) -> dict[RunKey, AblationRunFile]:
    """Index runs by the config and kind the gate matches on."""
    index: dict[RunKey, AblationRunFile] = {}
    for run_file in files:
        key = RunKey(run_file.run.config.name, run_file.run.kind)
        if key in index:
            raise ValueError(
                f"the {side} holds two {run_file.run.kind.value} runs for config "
                f"{run_file.run.config.name!r}; the gate matches runs by config and kind"
            )
        index[key] = run_file
    return index


def _sort_key(key: RunKey) -> tuple[str, str]:
    """Sort runs by config, then kind, for a stable table."""
    return key.config, key.kind.value


def _row(
    key: RunKey,
    metric: str,
    baseline: float | None,
    candidate: float | None,
    passed: bool,
    note: str | None = None,
    *,
    decimals: int = 4,
) -> GateRow:
    """Build one row from the pair key and its two values."""
    return GateRow(
        config=key.config,
        kind=key.kind,
        metric=metric,
        baseline=baseline,
        candidate=candidate,
        passed=passed,
        note=note,
        decimals=decimals,
    )
