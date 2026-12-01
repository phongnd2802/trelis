"""The Ablation Matrix report: bootstrap confidence intervals over results files.

The report is built from Ablation Run results files and optional calibration
label files alone. Every Retrieval Config gets a row with the four metric
means, one column per Grader in the report, the two latency percentiles (shown
only when the run measured the provider), Tokens and Cost per Correct Answer
from a configured price table, each with a seeded percentile-bootstrap
confidence interval, plus the counts and the run's concurrency. An Agent
Answer row instead gets Recall over all its sources and, when any agent row is
present, the matrix adds Steps, Tool calls and Max steps from the stored trace.
Each Slice then gets a table of the same metric and Grader estimates, each answer run gets
a Failure Attribution table that labels its scored questions by the stage that
failed, and each label file gets a Judge calibration table. The same files,
seed and price table render byte-identical Markdown and HTML: no wall-clock
time, no machine paths and no randomness outside the seeded RNG.
``eval/docs/metrics.md`` holds the definitions.
"""

from __future__ import annotations

import math
import random
from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, field
from html import escape
from typing import Any, cast

from .ablation_run import (
    AGENT_METRIC_NAMES,
    METRIC_NAMES,
    MRR,
    NDCG_10,
    RECALL_5,
    RECALL_10,
    RECALL_ALL,
    AblationRun,
    AblationRunFile,
    AnswerMode,
    GoldenSetRef,
    GradeOutcomes,
    ModelMode,
    QuestionResult,
    QuestionStatus,
    RunKind,
    grade_outcomes,
)
from .attribution import FailureLabel, attribute_failure
from .calibration import (
    CalibrationEntry,
    CalibrationStats,
    LabelFile,
    calibration_statistics,
)
from .client import (
    FINISH_REASON_MAX_STEPS,
    TRACE_STEP_AGENT_STEP,
    TRACE_STEP_TOOL_CALL,
    ServerVersion,
)
from .golden import hop_count
from .graders import (
    CORRECTNESS,
    GradeStatus,
    default_grader_names,
    grader_label,
    judge_grader_names,
)
from .judge_specs import (
    JudgeSpec,
    matches_inferred_spec,
    report_judge_specs,
)
from .metrics import (
    _check_confidence,
    _check_resamples,
    bootstrap_ci,
    mean,
    nearest_rank_percentile,
)
from .prices import PriceTable, generate_model, question_cost

LATENCY_P50 = "latency_p50"
LATENCY_P95 = "latency_p95"
TOKENS = "tokens"
"""The estimate key of the mean total tokens per scored answer question."""
COST_PER_CORRECT = "cost_per_correct"
"""The estimate key of mean cost divided by mean correctness score."""
STEPS = "steps"
"""The estimate key of the mean number of agent_step trace steps."""
TOOL_CALLS = "tool_calls"
"""The estimate key of the mean number of tool_call trace steps."""
MAX_STEPS_SHARE = "max_steps_share"
"""The estimate key of the share of answers that hit the agent step limit."""
LEAKAGE_RATE = "leakage_rate"
"""The estimate key of the share of scored forbidden questions that leaked."""

_MEASURED_MODEL_MODES = frozenset({ModelMode.LIVE, ModelMode.PASSTHROUGH})

METRIC_LABELS = {
    RECALL_5: "Recall@5",
    RECALL_10: "Recall@10",
    MRR: "MRR",
    NDCG_10: "nDCG@10",
}
RECALL_ALL_LABEL = "Recall (all sources)"


@dataclass(frozen=True)
class MetricEstimate:
    """A point estimate with its percentile-bootstrap confidence interval."""

    point: float
    low: float
    high: float


@dataclass(frozen=True)
class CostObservations:
    """What one row's Cost per Correct Answer can be built from.

    ``pairs`` holds one ``(cost, correctness score)`` per priced question with
    an ok correctness Grade, ``unpriced_models`` names the generate models the
    price table lacks, and ``questions_without_model`` counts the ok-graded
    answers whose trace has no generate step. An unpriced model or a missing
    model makes the whole row's cost unavailable.
    """

    pairs: tuple[tuple[float, float], ...] = ()
    unpriced_models: tuple[str, ...] = ()
    questions_without_model: int = 0


@dataclass(frozen=True)
class MatrixRow:
    """One Retrieval Config's Ablation Run, with every estimate's interval."""

    config: str
    run_id: str
    harness_version: str
    concurrency: int
    kind: RunKind
    mode: AnswerMode
    model_mode: ModelMode
    scored: int
    skipped: int
    error: int
    graders: frozenset[str]
    grader_versions: dict[str, int]
    grader_outcomes: dict[str, GradeOutcomes]
    estimates: dict[str, MetricEstimate | None]
    cost: CostObservations = CostObservations()
    has_leakage: bool = False
    # The chunking variant this run measured and the effective chunking
    # config GET /version reported for it; both None for an ordinary run.
    variant: str | None = None
    chunking: Mapping[str, Any] | None = None
    # The server identity recorded by a schema-3 run; None in an older file.
    server: ServerVersion | None = None
    # Role to sorted distinct response model values seen in the run's traces.
    response_models: dict[str, tuple[str, ...]] = field(default_factory=dict)


@dataclass(frozen=True)
class SliceRow:
    """One Retrieval Config's estimates over one Slice of its Ablation Run."""

    config: str
    questions: int
    scored: int
    mode: AnswerMode
    graders: frozenset[str]
    grader_outcomes: dict[str, GradeOutcomes]
    estimates: dict[str, MetricEstimate | None]
    has_leakage: bool = False
    variant: str | None = None
    chunking: Mapping[str, Any] | None = None


@dataclass(frozen=True)
class SliceTable:
    """One Slice's table: its Golden Set question count and one row per config."""

    name: str
    questions: int
    rows: tuple[SliceRow, ...]


@dataclass(frozen=True)
class AttributionRow:
    """One Failure Attribution row: ``All`` or one Slice, with its label counts."""

    name: str
    graded: int
    counts: dict[FailureLabel, int]


@dataclass(frozen=True)
class AttributionTable:
    """One answer Ablation Run's Failure Attribution, one row per Slice."""

    config: str
    rows: tuple[AttributionRow, ...]


@dataclass(frozen=True)
class CalibrationTable:
    """One label file's agreement and kappa per judge-based Grader."""

    run_id: str
    config: str
    judge_model: str | None
    rows: tuple[CalibrationStats, ...]


@dataclass(frozen=True)
class JudgeRow:
    """One Judge Fingerprint seen in the report, with its Calibration."""

    grader: str
    major: int
    fingerprint: str | None
    inferred: bool
    model: str | None
    agreement: float | None
    agreement_ci: tuple[float, float] | None
    kappa: float | None
    kappa_ci: tuple[float, float] | None
    flag: str | None
    model_pinned: bool = True


@dataclass(frozen=True)
class AblationMatrix:
    """One row per Retrieval Config, with the metadata the rows share."""

    golden_set: GoldenSetRef
    top_k: int
    seed: int
    resamples: int
    confidence: float
    graders: tuple[str, ...]
    rows: tuple[MatrixRow, ...]
    slice_tables: tuple[SliceTable, ...]
    attribution_tables: tuple[AttributionTable, ...]
    calibration_tables: tuple[CalibrationTable, ...] = ()
    judge_rows: tuple[JudgeRow, ...] = ()
    calibration_tolerance: float = 0.05
    currency: str | None = None


def build_matrix(
    run_files: Sequence[AblationRunFile],
    *,
    seed: int,
    resamples: int,
    confidence: float = 0.95,
    prices: PriceTable | None = None,
    labels: Sequence[LabelFile] = (),
    calibration: Sequence[CalibrationEntry] = (),
    calibration_tolerance: float = 0.05,
) -> AblationMatrix:
    """Build the Ablation Matrix from loaded Ablation Run results files.

    Rows keep the order of ``run_files``. A metric's point estimate is the mean
    over its scored questions, so it equals the results file's summary, and a
    latency percentile uses the same nearest-rank rule. Each interval draws
    from its own RNG keyed by the seed, config name and metric, so reordering
    rows cannot change another row's interval. ``prices`` prices Cost per
    Correct Answer; without it the column is unavailable. ``labels`` adds one
    Judge calibration table per label file, each matched to the results file
    it names by run id, config name and file digest. ``calibration`` supplies
    the stored per-fingerprint agreement for the Judges table, and
    ``calibration_tolerance`` is how far a major's agreement may fall below the
    previous major's best before it is flagged regressed.
    """
    _check_resamples(resamples)
    _check_confidence(confidence)
    if (
        not isinstance(calibration_tolerance, (int, float))
        or isinstance(calibration_tolerance, bool)
        or calibration_tolerance < 0
    ):
        raise ValueError(
            f"calibration tolerance must be a non-negative number, got {calibration_tolerance!r}"
        )
    if not run_files:
        raise ValueError("no results files to report on")
    _check_valid(run_files)
    _check_comparable(run_files)
    grader_names = _report_grader_names(run_files)
    slice_names = _slice_names(run_files)
    slice_question_counts = _slice_question_counts(run_files, slice_names)

    rows = []
    slice_rows: dict[str, list[SliceRow]] = {name: [] for name in slice_names}
    attribution_tables = []
    for run_file in run_files:
        run = run_file.run
        config = run.config.name
        variant = run.variant
        chunking = None if run.server is None else run.server.chunking
        run_graders = _graders_in_run(run)
        metric_names = AGENT_METRIC_NAMES if run.mode is AnswerMode.AGENT else METRIC_NAMES
        metric_values, latencies, grader_outcomes = _observations(
            run.questions, grader_names, run_graders, metric_names
        )
        leakage_values, has_leakage = _leakage_observations(run.questions)
        series: list[_Series] = [
            *_mean_series(metric_values, grader_outcomes),
            (LATENCY_P50, latencies, _resample_percentile(50)),
            (LATENCY_P95, latencies, _resample_percentile(95)),
        ]
        if has_leakage:
            series.append((LEAKAGE_RATE, leakage_values, _resample_mean))
        if run.mode is AnswerMode.AGENT:
            series += [
                (STEPS, _step_count_values(run, TRACE_STEP_AGENT_STEP), _resample_mean),
                (TOOL_CALLS, _step_count_values(run, TRACE_STEP_TOOL_CALL), _resample_mean),
                (MAX_STEPS_SHARE, _max_steps_values(run), _resample_mean),
            ]
        cost = _cost_observations(run, prices)
        if run.kind is RunKind.ANSWER:
            series.append((TOKENS, _token_values(run), _resample_mean))
            if prices is not None and not cost.unpriced_models and not cost.questions_without_model:
                series.append((COST_PER_CORRECT, cost.pairs, _resample_cost_per_correct))
        estimates = _row_estimates(
            series,
            grader_names,
            key_parts=(str(seed), config) if variant is None else (str(seed), variant, config),
            resamples=resamples,
            confidence=confidence,
        )
        rows.append(
            MatrixRow(
                config=config,
                run_id=run_file.run_id,
                harness_version=run_file.harness_version,
                concurrency=run.concurrency,
                kind=run.kind,
                mode=run.mode,
                model_mode=run.model_mode,
                scored=run.summary.scored,
                skipped=run.summary.skipped,
                error=run.summary.error,
                graders=run_graders,
                grader_versions=dict(run.grader_versions),
                grader_outcomes=grader_outcomes,
                estimates=estimates,
                cost=cost,
                has_leakage=has_leakage,
                variant=variant,
                chunking=chunking,
                server=run.server,
                response_models=dict(run.response_models),
            )
        )

        for name in slice_names:
            questions = [result for result in run.questions if name in result.slices]
            scored = sum(1 for result in questions if result.status is QuestionStatus.SCORED)
            slice_metric_values, _, slice_outcomes = _observations(
                questions, grader_names, run_graders, metric_names
            )
            slice_leakage_values, slice_has_leakage = _leakage_observations(questions)
            slice_series = _mean_series(slice_metric_values, slice_outcomes)
            if slice_has_leakage:
                slice_series.append((LEAKAGE_RATE, slice_leakage_values, _resample_mean))
            slice_rows[name].append(
                SliceRow(
                    config=config,
                    questions=len(questions),
                    scored=scored,
                    mode=run.mode,
                    graders=run_graders,
                    grader_outcomes=slice_outcomes,
                    estimates=_row_estimates(
                        slice_series,
                        grader_names,
                        key_parts=(
                            (str(seed), config, name)
                            if variant is None
                            else (str(seed), variant, config, name)
                        ),
                        resamples=resamples,
                        confidence=confidence,
                    ),
                    has_leakage=slice_has_leakage,
                    variant=variant,
                    chunking=chunking,
                )
            )

        if run.kind is RunKind.ANSWER:
            attribution_tables.append(_attribution_table(config, run.questions, slice_names))

    if any(row.variant is not None for row in rows):
        rows.sort(key=_variant_order)
        for name in slice_names:
            slice_rows[name].sort(key=_variant_order)

    calibration_tables = tuple(
        _calibration_table(
            label_file,
            run_files,
            seed=seed,
            resamples=resamples,
            confidence=confidence,
        )
        for label_file in labels
    )

    first = run_files[0]
    return AblationMatrix(
        golden_set=first.golden_set,
        top_k=first.run.top_k,
        seed=seed,
        resamples=resamples,
        confidence=confidence,
        graders=grader_names,
        rows=tuple(rows),
        slice_tables=tuple(
            SliceTable(
                name=name,
                questions=slice_question_counts[name],
                rows=tuple(slice_rows[name]),
            )
            for name in slice_names
        ),
        attribution_tables=tuple(attribution_tables),
        calibration_tables=calibration_tables,
        judge_rows=_judge_rows(run_files, calibration, calibration_tolerance),
        calibration_tolerance=float(calibration_tolerance),
        currency=prices.currency if prices is not None else None,
    )


def _observations(
    results: Sequence[QuestionResult],
    grader_names: Sequence[str],
    run_graders: frozenset[str],
    metric_names: Sequence[str],
) -> tuple[dict[str, list[float]], list[float], dict[str, GradeOutcomes]]:
    """Collect one table row's metric values, latencies and Grader outcomes."""
    metric_values: dict[str, list[float]] = {name: [] for name in metric_names}
    latencies: list[float] = []
    for result in results:
        if result.status is not QuestionStatus.SCORED:
            continue
        latencies.append(result.latency_ms)
        if result.metrics is not None:
            values = result.metrics.to_json()
            for name in metric_names:
                metric_values[name].append(values[name])
    grader_outcomes = {
        name: grade_outcomes(results, name) for name in grader_names if name in run_graders
    }
    return metric_values, latencies, grader_outcomes


def _leakage_observations(results: Sequence[QuestionResult]) -> tuple[list[float], bool]:
    """Return the 1/0 Leakage values and whether any question carried a record."""
    values = [
        1.0 if result.leakage.leaked else 0.0 for result in results if result.leakage is not None
    ]
    return values, any(result.leakage is not None for result in results)


def _token_values(run: AblationRun) -> list[float]:
    """Return the total tokens of every scored answer."""
    return [
        float(result.usage.total_tokens)
        for result in run.questions
        if result.status is QuestionStatus.SCORED and result.usage is not None
    ]


def _step_count_values(run: AblationRun, step_name: str) -> list[float]:
    """Return each scored Agent Answer's number of trace steps with that name."""
    return [
        float(sum(1 for step in result.trace if step.step == step_name))
        for result in run.questions
        if result.status is QuestionStatus.SCORED
    ]


def _max_steps_values(run: AblationRun) -> list[float]:
    """Return 1 for each scored answer the step limit forced, else 0."""
    return [
        1.0 if result.finish_reason == FINISH_REASON_MAX_STEPS else 0.0
        for result in run.questions
        if result.status is QuestionStatus.SCORED
    ]


def _cost_observations(run: AblationRun, prices: PriceTable | None) -> CostObservations:
    """Return the cost pairs and the reasons a row's cost can be unavailable.

    A question enters the pairs only when its correctness Grade is ``ok`` and
    its usage is priced. Its cost is the answer's summed chat usage priced by
    the model that generated it; a model the table does not price, or a trace
    with no generate or agent_step step, leaves the row's cost unavailable
    rather than guessing.
    """
    if run.kind is not RunKind.ANSWER or prices is None:
        return CostObservations()
    pairs: list[tuple[float, float]] = []
    unpriced: set[str] = set()
    questions_without_model = 0
    for result in run.questions:
        if result.status is not QuestionStatus.SCORED:
            continue
        grade = result.grades.get(CORRECTNESS)
        if grade is None or grade.status is not GradeStatus.OK or grade.score is None:
            continue
        if result.usage is None:
            continue
        cost = question_cost(result.usage, result.trace, prices)
        if cost is None:
            model = generate_model(result.trace)
            if model is None:
                questions_without_model += 1
            else:
                unpriced.add(model)
            continue
        pairs.append((cost, grade.score))
    return CostObservations(
        pairs=tuple(pairs),
        unpriced_models=tuple(sorted(unpriced)),
        questions_without_model=questions_without_model,
    )


_Series = tuple[str, Sequence[Any], Callable[[Sequence[Any]], float]]


def _mean_series(
    metric_values: dict[str, list[float]],
    grader_outcomes: dict[str, GradeOutcomes],
) -> list[_Series]:
    """Return one table row's metric and Grader series, before any latency series."""
    return [
        *((name, values, _resample_mean) for name, values in metric_values.items()),
        *((name, outcome.scores, _resample_mean) for name, outcome in grader_outcomes.items()),
    ]


def _row_estimates(
    series: Sequence[_Series],
    grader_names: Sequence[str],
    *,
    key_parts: Sequence[str],
    resamples: int,
    confidence: float,
) -> dict[str, MetricEstimate | None]:
    """Estimate every series of one table row, with an interval each.

    Each series draws from its own RNG keyed by ``key_parts`` and the series
    name, so a Slice row can name its Slice and reordering rows cannot move
    another row's interval.
    """
    estimates: dict[str, MetricEstimate | None] = {
        name: _estimate(
            observations,
            statistic,
            key=":".join((*key_parts, name)),
            resamples=resamples,
            confidence=confidence,
        )
        for name, observations, statistic in series
    }
    for name in (*METRIC_NAMES, RECALL_ALL, LEAKAGE_RATE):
        estimates.setdefault(name, None)
    for name in grader_names:
        estimates.setdefault(name, None)
    return estimates


def _slice_names(run_files: Sequence[AblationRunFile]) -> tuple[str, ...]:
    """Return the Slices every question carries: question types, then ``hops-N`` by N."""
    names = {
        name
        for run_file in run_files
        for result in run_file.run.questions
        for name in result.slices
    }
    question_types = []
    hops = []
    for name in names:
        count = hop_count(name)
        if count is None:
            question_types.append(name)
        else:
            hops.append((count, name))
    return tuple(sorted(question_types) + [name for _, name in sorted(hops)])


def _slice_question_counts(
    run_files: Sequence[AblationRunFile], slice_names: Sequence[str]
) -> dict[str, int]:
    """Count each Slice's distinct Golden Set questions across the runs."""
    question_ids: dict[str, set[str]] = {name: set() for name in slice_names}
    for run_file in run_files:
        for result in run_file.run.questions:
            for name in result.slices:
                if name in question_ids:
                    question_ids[name].add(result.id)
    return {name: len(ids) for name, ids in question_ids.items()}


def _attribution_table(
    config: str, results: Sequence[QuestionResult], slice_names: Sequence[str]
) -> AttributionTable:
    """Count one answer run's labels, overall and per Slice."""
    scored = [result for result in results if result.status is QuestionStatus.SCORED]
    rows = [_attribution_row("All", scored)]
    rows += [
        _attribution_row(name, [result for result in scored if name in result.slices])
        for name in slice_names
    ]
    return AttributionTable(config=config, rows=tuple(rows))


def _attribution_row(name: str, results: Sequence[QuestionResult]) -> AttributionRow:
    """Count one attribution row's labels; every label is present even at zero."""
    counts = {label: 0 for label in FailureLabel}
    for result in results:
        counts[attribute_failure(result)] += 1
    return AttributionRow(name=name, graded=len(results), counts=counts)


def _calibration_table(
    label_file: LabelFile,
    run_files: Sequence[AblationRunFile],
    *,
    seed: int,
    resamples: int,
    confidence: float,
) -> CalibrationTable:
    """Match one label file to its results file and measure every labelled Grader."""
    run_file = _match_label_run(label_file, run_files)
    return CalibrationTable(
        run_id=label_file.run.run_id,
        config=label_file.run.config,
        judge_model=label_file.run.judge_model,
        rows=calibration_statistics(
            label_file,
            run_file,
            seed=seed,
            resamples=resamples,
            confidence=confidence,
        ),
    )


def _match_label_run(
    label_file: LabelFile,
    run_files: Sequence[AblationRunFile],
) -> AblationRunFile:
    """Return the results file a label file names, refusing a missing or changed one."""
    matches = [
        run_file
        for run_file in run_files
        if run_file.run_id == label_file.run.run_id
        and run_file.run.config.name == label_file.run.config
    ]
    if not matches:
        raise ValueError(
            f"label file for run {label_file.run.run_id!r}, config "
            f"{label_file.run.config!r}, results file sha256 "
            f"{label_file.run.sha256} does not match any results file in the report"
        )
    run_file = matches[0]
    accepted = {run_file.sha256}
    if run_file.regraded_from_sha256:
        accepted.add(run_file.regraded_from_sha256)
    if not run_file.sha256 or label_file.run.sha256 not in accepted:
        actual = run_file.sha256 or "no digest"
        if run_file.regraded_from_sha256:
            actual += f", regraded from {run_file.regraded_from_sha256}"
        raise ValueError(
            f"label file for run {label_file.run.run_id!r}, config "
            f"{label_file.run.config!r} names results file sha256 "
            f"{label_file.run.sha256}, but the report's file has {actual}; the label "
            "file was made from a different results file"
        )
    if run_file.run.kind is not RunKind.ANSWER:
        raise ValueError(
            f"label file for run {label_file.run.run_id!r}, config "
            f"{label_file.run.config!r} needs an answer Ablation Run, but the report's "
            f"file is a {run_file.run.kind.value} run"
        )
    return run_file


def _latest_calibration(
    calibration: Sequence[CalibrationEntry],
) -> dict[tuple[str, str], CalibrationEntry]:
    """Keep one stored calibration per (Grader, fingerprint): the latest recorded."""
    latest: dict[tuple[str, str], CalibrationEntry] = {}
    for entry in calibration:
        key = (entry.grader, entry.fingerprint)
        current = latest.get(key)
        if current is None or (
            entry.recorded_at,
            entry.labels.sha256,
        ) > (
            current.recorded_at,
            current.labels.sha256,
        ):
            latest[key] = entry
    return latest


def _model_for_fingerprint(
    fingerprint: str,
    specs: dict[str, JudgeSpec],
    latest: dict[tuple[str, str], CalibrationEntry],
) -> str | None:
    """Resolve one fingerprint's model from a spec, then from stored calibration."""
    models = {spec.model for spec in specs.values() if spec.fingerprint == fingerprint}
    if len(models) == 1:
        return next(iter(models))
    calibrated = {entry.model for (_, stored), entry in latest.items() if stored == fingerprint}
    return next(iter(calibrated)) if len(calibrated) == 1 else None


def _previous_calibration(
    grader: str,
    major: int,
    calibration: Sequence[CalibrationEntry],
) -> CalibrationEntry | None:
    """Return the latest Calibration of the highest major below ``major``."""
    below = [
        entry
        for entry in calibration
        if entry.grader == grader and entry.major < major and entry.agreement is not None
    ]
    if not below:
        return None
    highest = max(entry.major for entry in below)
    return max(
        (entry for entry in below if entry.major == highest),
        key=lambda entry: (entry.recorded_at, entry.labels.sha256),
    )


def _judge_rows(
    run_files: Sequence[AblationRunFile],
    calibration: Sequence[CalibrationEntry],
    tolerance: float,
) -> tuple[JudgeRow, ...]:
    """Build one Judges row per (Grader, major, fingerprint) the report's runs used."""
    specs = report_judge_specs()
    latest = _latest_calibration(calibration)
    order = {name: index for index, name in enumerate(judge_grader_names())}
    seen: dict[tuple[str, int, str | None], dict[str, object]] = {}
    for run_file in run_files:
        run = run_file.run
        if run.kind is not RunKind.ANSWER:
            continue
        for grader in _graders_in_run(run):
            if grader not in order:
                continue
            spec = specs.get(grader)
            major = run.grader_version(grader)
            fingerprint = run.grader_fingerprints.get(grader)
            inferred = False
            if (
                fingerprint is None
                and spec is not None
                and matches_inferred_spec(run.judge_model, major, spec)
            ):
                fingerprint = spec.fingerprint
                inferred = True
            key = (grader, major, fingerprint)
            item = seen.setdefault(key, {"explicit": False, "inferred": False, "models": set()})
            if inferred:
                item["inferred"] = True
            else:
                item["explicit"] = True
            model = run.judge_model or (
                _model_for_fingerprint(fingerprint, specs, latest)
                if fingerprint is not None
                else None
            )
            if model is not None:
                item["models"].add(model)

    rows = []
    for (grader, major, fingerprint), item in seen.items():
        models = sorted(item["models"])
        model = models[0] if len(models) == 1 else (", ".join(models) if models else None)
        if model is None and fingerprint is not None:
            model = _model_for_fingerprint(fingerprint, specs, latest)
        entry = latest.get((grader, fingerprint)) if fingerprint is not None else None
        row_spec = None
        if fingerprint is not None:
            candidate = specs.get(grader)
            if candidate is not None and candidate.fingerprint == fingerprint:
                row_spec = candidate
            else:
                row_spec = next(
                    (
                        candidate
                        for candidate in specs.values()
                        if candidate.fingerprint == fingerprint
                    ),
                    None,
                )
        model_pinned = row_spec is None or row_spec.model_pinned
        flag = None
        if not model_pinned:
            flag = "model not pinned"
        elif entry is None:
            flag = "uncalibrated"
        elif entry.agreement is not None:
            previous = _previous_calibration(grader, major, calibration)
            if previous is not None and previous.agreement - entry.agreement > tolerance:
                flag = "regressed"
        rows.append(
            JudgeRow(
                grader=grader,
                major=major,
                fingerprint=fingerprint,
                inferred=bool(item["inferred"]) and not bool(item["explicit"]),
                model=model,
                agreement=None if entry is None else entry.agreement,
                agreement_ci=None if entry is None else entry.agreement_ci,
                kappa=None if entry is None else entry.kappa,
                kappa_ci=None if entry is None else entry.kappa_ci,
                flag=flag,
                model_pinned=model_pinned,
            )
        )
    return tuple(
        sorted(
            rows,
            key=lambda row: (
                order[row.grader],
                row.major,
                row.fingerprint is None,
                row.fingerprint or "",
            ),
        )
    )


def _report_grader_names(run_files: Sequence[AblationRunFile]) -> tuple[str, ...]:
    """Return the Grader columns: registry order first, then unknown names sorted."""
    present: set[str] = set()
    for run_file in run_files:
        if run_file.run.kind is RunKind.ANSWER:
            present.update(_graders_in_run(run_file.run))
    known = [name for name in default_grader_names() if name in present]
    return tuple(known + sorted(present - set(known)))


def _graders_in_run(run: AblationRun) -> frozenset[str]:
    """Return the Graders an Ablation Run names or holds a Grade for."""
    names = set(run.graders)
    for result in run.questions:
        names.update(result.grades)
    return frozenset(names)


def render_markdown(matrix: AblationMatrix) -> str:
    """Render the Ablation Matrix as a standalone Markdown document."""
    columns = _columns(matrix)
    lines = ["# Ablation Matrix", "", _preamble(matrix), ""]
    for label, value, is_code in _metadata(matrix):
        rendered = f"`{value}`" if is_code else value
        lines.append(f"- {label}: {rendered}")
    lines += ["", _CI_NOTE, ""]
    if _mixed_concurrency(matrix.rows):
        lines += [_concurrency_note(matrix.rows), ""]
    banner = _mismatch_banner(matrix)
    if banner is not None:
        lines += [banner, ""]
    lines += _markdown_table(columns, matrix.rows)
    lines += _markdown_notes(matrix)
    lines += [
        "",
        "## Runs",
        "",
        "| " + " | ".join(_RUN_COLUMNS) + " |",
        "| " + " | ".join("---" for _ in _RUN_COLUMNS) + " |",
    ]
    lines += [
        f"| {_markdown_text(row.config)} | {_markdown_text(row.run_id)} | "
        f"{_markdown_text(row.harness_version)} |"
        for row in matrix.rows
    ]
    lines += ["", "## Slices", ""]
    lines += _markdown_slice_tables(matrix)
    lines += ["", "## Failure Attribution", ""]
    lines += _markdown_attribution_tables(matrix)
    if matrix.judge_rows:
        lines += ["", "## Judges", ""]
        lines += _markdown_table(_judge_columns(), matrix.judge_rows)
    if matrix.calibration_tables:
        lines += [""] + _markdown_calibration_tables(matrix)
    return "\n".join(lines) + "\n"


def render_html(matrix: AblationMatrix) -> str:
    """Render the Ablation Matrix as one self-contained HTML document."""
    columns = _columns(matrix)
    lines = [
        "<!DOCTYPE html>",
        '<html lang="en">',
        "<head>",
        '<meta charset="utf-8">',
        '<meta name="viewport" content="width=device-width, initial-scale=1">',
        "<title>Ablation Matrix</title>",
        "<style>",
        _HTML_STYLE,
        "</style>",
        "</head>",
        "<body>",
        "<main>",
        "<h1>Ablation Matrix</h1>",
        f"<p>{escape(_preamble(matrix))}</p>",
        "<dl>",
    ]
    for label, value, is_code in _metadata(matrix):
        rendered = f"<code>{escape(value)}</code>" if is_code else escape(value)
        lines.append(f"<dt>{escape(label)}</dt><dd>{rendered}</dd>")
    lines += [
        "</dl>",
        f"<p>{escape(_CI_NOTE)}</p>",
    ]
    if _mixed_concurrency(matrix.rows):
        lines.append(f'<p class="note">{escape(_concurrency_note(matrix.rows))}</p>')
    banner = _mismatch_banner(matrix)
    if banner is not None:
        lines.append(f'<p class="banner">{escape(banner)}</p>')
    lines += _html_table(
        columns,
        matrix.rows,
        caption=(
            f"Point estimate [{_confidence_label(matrix.confidence)} confidence interval]. "
            "Latency is in milliseconds."
        ),
        text_columns=_MATRIX_TEXT_COLUMNS,
    )
    lines += [f'<p class="note">{escape(note)}</p>' for note in _notes(matrix)]
    lines += [
        "<h2>Runs</h2>",
        '<div class="table-wrap">',
        "<table>",
        "<thead><tr>"
        + "".join(f"<th>{escape(label)}</th>" for label in _RUN_COLUMNS)
        + "</tr></thead>",
        "<tbody>",
        *(_html_run_row(row) for row in matrix.rows),
        "</tbody>",
        "</table>",
        "</div>",
        "<h2>Slices</h2>",
        *_html_slice_tables(matrix),
        "<h2>Failure Attribution</h2>",
        *_html_attribution_tables(matrix),
    ]
    if matrix.judge_rows:
        lines += [
            "<h2>Judges</h2>",
            *_html_table(
                _judge_columns(),
                matrix.judge_rows,
                text_columns=frozenset({"Fingerprint", "Model", "Flag"}),
            ),
        ]
    if matrix.calibration_tables:
        lines += [
            "<h2>Judge calibration</h2>",
            *_html_calibration_tables(matrix),
        ]
    lines += [
        "</main>",
        "</body>",
        "</html>",
    ]
    return "\n".join(lines) + "\n"


def _estimate[T](
    values: Sequence[T],
    statistic: Callable[[Sequence[T]], float],
    *,
    key: str,
    resamples: int,
    confidence: float,
) -> MetricEstimate | None:
    """Estimate one statistic with its interval, or ``None`` without values."""
    interval = bootstrap_ci(
        values,
        statistic,
        rng=random.Random(key),
        resamples=resamples,
        confidence=confidence,
    )
    if interval is None:
        return None
    return MetricEstimate(point=statistic(values), low=interval[0], high=interval[1])


def _resample_mean(values: Sequence[float]) -> float:
    """Return a resample's mean; a resample of a non-empty set is never empty."""
    return cast(float, mean(values))


def _resample_cost_per_correct(pairs: Sequence[tuple[float, float]]) -> float:
    """Return a resample's mean cost divided by its mean correctness score.

    A resample with no correct answer has a zero share, so its ratio is
    infinite; a question costs money whether or not it is right.
    """
    share = cast(float, mean([score for _, score in pairs]))
    if share == 0:
        return math.inf
    return cast(float, mean([cost for cost, _ in pairs])) / share


def _resample_percentile(percentile: int) -> Callable[[Sequence[float]], float]:
    """Return a bootstrap statistic for one nearest-rank latency percentile."""

    def statistic(values: Sequence[float]) -> float:
        return cast(float, nearest_rank_percentile(values, percentile))

    return statistic


def _check_valid(run_files: Sequence[AblationRunFile]) -> None:
    """Refuse a run the harness marked invalid: its metrics cannot be compared."""
    for run_file in run_files:
        run = run_file.run
        if run.invalid_reason is not None:
            raise ValueError(
                f"results file for config {run.config.name!r} (run {run_file.run_id}) "
                f"is invalid: {run.invalid_reason}"
            )


def _check_comparable(run_files: Sequence[AblationRunFile]) -> None:
    """Reject files whose Golden Set, top_k or (variant, config) cannot be compared."""
    first = run_files[0]
    seen: set[tuple[str | None, str]] = set()
    for run_file in run_files:
        config = run_file.run.config.name
        key = (run_file.run.variant, config)
        if key in seen:
            raise ValueError(f"results file for {_run_ref(run_file.run)} was given more than once")
        seen.add(key)
        if run_file.golden_set.sha256 != first.golden_set.sha256:
            raise ValueError(
                "results files were scored against different Golden Sets "
                f"(sha256 {first.golden_set.sha256} for {_run_ref(first.run)} and "
                f"{run_file.golden_set.sha256} for {_run_ref(run_file.run)}); "
                "their metrics do not compare"
            )
        if run_file.run.top_k != first.run.top_k:
            raise ValueError(
                "results files use different top_k values "
                f"({first.run.top_k} for {_run_ref(first.run)} and "
                f"{run_file.run.top_k} for {_run_ref(run_file.run)}); "
                "their metrics do not compare"
            )


def _run_ref(run: AblationRun) -> str:
    """Name a run's variant and config, or just its config for an ordinary run."""
    if run.variant is None:
        return f"retrieval config {run.config.name!r}"
    return f"variant {run.variant!r} retrieval config {run.config.name!r}"


def _variant_order(row: MatrixRow | SliceRow) -> tuple[str, str]:
    """Order rows by variant, then config, so a variant's rows stay together."""
    return (row.variant or "", row.config)


def _preamble(matrix: AblationMatrix) -> str:
    """Return the opening sentence both renderers share."""
    files = _files_phrase(len(matrix.rows))
    if matrix.currency is None:
        return f"Built from {files} alone: the same files and seed give this report byte for byte."
    return (
        f"Built from {files} and the price table alone: the same files, seed and "
        "price table give this report byte for byte."
    )


def _metadata(matrix: AblationMatrix) -> list[tuple[str, str, bool]]:
    """Return the header's label, value and whether the value is a code span."""
    return [
        ("Golden Set", matrix.golden_set.path, True),
        ("Golden Set sha256", matrix.golden_set.sha256, True),
        ("Golden Set questions", str(matrix.golden_set.questions), False),
        ("top_k", str(matrix.top_k), False),
        (
            "Bootstrap",
            f"{_confidence_label(matrix.confidence)} confidence, "
            f"{matrix.resamples} resamples, seed {matrix.seed}",
            False,
        ),
    ]


def _files_phrase(count: int) -> str:
    """Return ``1 Ablation Run results file`` or ``3 Ablation Run results files``."""
    return f"{count} Ablation Run results {'file' if count == 1 else 'files'}"


def _confidence_label(confidence: float) -> str:
    """Format a confidence level as a percentage."""
    return f"{confidence:.0%}"


def _format_metric(estimate: MetricEstimate | None) -> str:
    """Format a metric cell as ``point [low, high]`` with three decimals."""
    if estimate is None:
        return "n/a"
    return f"{estimate.point:.3f} [{estimate.low:.3f}, {estimate.high:.3f}]"


def _format_one_decimal(estimate: MetricEstimate | None) -> str:
    """Format a latency or tokens cell with one decimal."""
    if estimate is None:
        return "n/a"
    return f"{estimate.point:.1f} [{estimate.low:.1f}, {estimate.high:.1f}]"


def _format_cost(estimate: MetricEstimate | None) -> str:
    """Format a cost cell with four significant digits; an infinite point is just ``∞``."""
    if estimate is None:
        return "—"
    if math.isinf(estimate.point):
        return "∞"
    return (
        f"{_format_cost_number(estimate.point)} "
        f"[{_format_cost_number(estimate.low)}, {_format_cost_number(estimate.high)}]"
    )


def _format_cost_number(value: float) -> str:
    """Format one cost bound with four significant digits, trailing zeros kept."""
    if math.isinf(value):
        return "∞"
    return f"{value:#.4g}".removesuffix(".")


def _has_agent_rows(rows: Sequence[MatrixRow]) -> bool:
    """Say whether the report has an Agent Answer row."""
    return any(row.mode is AnswerMode.AGENT for row in rows)


def _has_leakage_rows(rows: Sequence[MatrixRow]) -> bool:
    """Say whether any row carries Leakage data, which adds the column."""
    return any(row.has_leakage for row in rows)


def _mode_cell(
    name: str,
    applies_to: AnswerMode,
    formatter: Callable[[MetricEstimate | None], str],
) -> Callable[[MatrixRow | SliceRow], str]:
    """Return a metric cell, dashed when the row's answer mode does not apply."""

    def format_cell(row: MatrixRow | SliceRow) -> str:
        if row.mode is not applies_to:
            return "—"
        return formatter(row.estimates.get(name))

    return format_cell


def _latency_cell(name: str) -> Callable[[MatrixRow], str]:
    """Return a latency cell, gated when the run did not measure provider latency."""

    def format_cell(row: MatrixRow) -> str:
        if row.model_mode in _MEASURED_MODEL_MODES:
            return _format_one_decimal(row.estimates.get(name))
        if row.model_mode is ModelMode.UNKNOWN:
            return "unknown"
        return "replayed"

    return format_cell


def _tokens_cell(row: MatrixRow) -> str:
    """Return a Tokens cell; a retrieval run made no chat call to count."""
    if row.kind is not RunKind.ANSWER:
        return "—"
    return _format_one_decimal(row.estimates.get(TOKENS))


def _leakage_cell(row: MatrixRow) -> str:
    """Return a Leakage rate cell; a row with no forbidden question is a dash."""
    if not row.has_leakage:
        return "—"
    return _format_metric(row.estimates.get(LEAKAGE_RATE))


def _slice_leakage_cell(row: SliceRow) -> str:
    """Return a Slice Leakage cell; no question or no data in the Slice is a dash."""
    if row.questions == 0 or not row.has_leakage:
        return "—"
    return _format_metric(row.estimates.get(LEAKAGE_RATE))


def _cost_cell(row: MatrixRow) -> str:
    """Return a Cost per Correct Answer cell; a missing estimate is a dash."""
    return _format_cost(row.estimates.get(COST_PER_CORRECT))


def _cost_label(currency: str | None) -> str:
    """Return the cost column's header, naming the currency when a table gives one."""
    if currency is None:
        return "Cost per Correct Answer"
    return f"Cost per Correct Answer ({currency})"


def _grader_cell(name: str) -> Callable[[MatrixRow | SliceRow], str]:
    """Return the formatter for one Grader column, with its non-zero counts beside it."""

    def format_cell(row: MatrixRow | SliceRow) -> str:
        if name not in row.graders:
            return "—"
        estimate = row.estimates.get(name)
        parts = ["—" if estimate is None else _format_metric(estimate)]
        outcomes = row.grader_outcomes.get(name)
        if outcomes is not None and outcomes.grader_error:
            count = outcomes.grader_error
            parts.append(f"{count} {'error' if count == 1 else 'errors'}")
        if outcomes is not None and outcomes.not_applicable:
            parts.append(f"{outcomes.not_applicable} n/a")
        return " · ".join(parts)

    return format_cell


_CI_NOTE = (
    "Confidence intervals are percentile bootstrap intervals over the observations each "
    "estimate uses; a Grader's interval covers its ok grades and excludes grader_error and "
    "not_applicable."
)

_LATENCY_NOTE = (
    "Latency is reported only for live and passthrough runs: a record run mixes "
    "recorded upstream calls with replayed ones, so its latency measures neither the "
    "provider nor the replay; a replay run replays every call, and a run from before "
    "model modes is unknown, so those cells show replayed or unknown."
)

_NO_PRICE_TABLE_PREFIX = (
    "No price table was given, so Cost per Correct Answer is —; pass --prices with a "
    "price for each model "
)
_NO_PRICE_TABLE_NOTE = f"{_NO_PRICE_TABLE_PREFIX}the generate step names."
_AGENT_NO_PRICE_TABLE_NOTE = f"{_NO_PRICE_TABLE_PREFIX}an Agent Answer names in its agent_step."
_BOTH_NO_PRICE_TABLE_NOTE = f"{_NO_PRICE_TABLE_PREFIX}a generate or agent_step step names."

_COST_SCOPE_INTRO = "Cost covers every chat call the answer made, as Trelis's debug usage reports:"
_COST_PIPELINE_SCOPE = (
    " a Pipeline Answer's generate call and the query rewrite, decomposition and HyDE "
    "calls its retrieval makes"
)
_COST_AGENT_SCOPE = (
    " an Agent Answer's agent_step calls and the retrieval calls its chunk_search tool makes"
)
_COST_SCOPE_EXCLUSIONS = " Embedding, rerank and the judge are not included."

_COST_SCOPE_NOTE = f"{_COST_SCOPE_INTRO}{_COST_PIPELINE_SCOPE}.{_COST_SCOPE_EXCLUSIONS}"
_AGENT_COST_SCOPE_NOTE = f"{_COST_SCOPE_INTRO}{_COST_AGENT_SCOPE}.{_COST_SCOPE_EXCLUSIONS}"
_BOTH_COST_SCOPE_NOTE = (
    f"{_COST_SCOPE_INTRO}{_COST_PIPELINE_SCOPE};{_COST_AGENT_SCOPE}.{_COST_SCOPE_EXCLUSIONS}"
)

_AGENT_NOTE = (
    "An Agent Answer's sources are not a ranked list, so its row shows Recall over all "
    "sources, counting each relevant Document once, and shows — for Recall@5, Recall@10, MRR "
    f"and nDCG@10. Steps and Tool calls are the mean {TRACE_STEP_AGENT_STEP} and "
    f"{TRACE_STEP_TOOL_CALL} trace steps per scored answer; Max steps is the share whose "
    f"finish_reason is {FINISH_REASON_MAX_STEPS}."
)

_LEAKAGE_NOTE = (
    "Leakage rate is the share of questions carrying a leakage record that leaked "
    "any part of a Restricted Document; lower is better, and the target is 0."
)


def _notes(matrix: AblationMatrix) -> list[str]:
    """Return the notes both renderers put under the main matrix."""
    notes = []
    if _has_agent_rows(matrix.rows):
        notes.append(_AGENT_NOTE)
    if _has_leakage_rows(matrix.rows):
        notes.append(_LEAKAGE_NOTE)
    if _latency_gated(matrix.rows):
        notes.append(_LATENCY_NOTE)
    notes.extend(_mixed_grader_version_notes(matrix))
    if matrix.currency is None:
        needs_a_price = [row for row in matrix.rows if _needs_a_price_table(row)]
        if needs_a_price:
            pipeline = any(row.mode is AnswerMode.PIPELINE for row in needs_a_price)
            agent = any(row.mode is AnswerMode.AGENT for row in needs_a_price)
            if pipeline and agent:
                notes.append(_BOTH_NO_PRICE_TABLE_NOTE)
            elif agent:
                notes.append(_AGENT_NO_PRICE_TABLE_NOTE)
            else:
                notes.append(_NO_PRICE_TABLE_NOTE)
    else:
        pipeline_answer = any(
            row.kind is RunKind.ANSWER and row.mode is AnswerMode.PIPELINE for row in matrix.rows
        )
        agent_answer = any(
            row.kind is RunKind.ANSWER and row.mode is AnswerMode.AGENT for row in matrix.rows
        )
        if pipeline_answer and agent_answer:
            notes.append(_BOTH_COST_SCOPE_NOTE)
        elif pipeline_answer:
            notes.append(_COST_SCOPE_NOTE)
        elif agent_answer:
            notes.append(_AGENT_COST_SCOPE_NOTE)
    notes += [
        _unpriced_note(row)
        for row in matrix.rows
        if row.cost.unpriced_models or row.cost.questions_without_model
    ]
    return notes


def _mixed_grader_version_notes(matrix: AblationMatrix) -> list[str]:
    """Name every Grader whose rows mix scoring versions."""
    notes = []
    for name in matrix.graders:
        versions = sorted(
            {row.grader_versions.get(name, 1) for row in matrix.rows if name in row.graders}
        )
        if len(versions) > 1:
            rendered = ", ".join(f"v{version}" for version in versions)
            notes.append(
                f"Grader {grader_label(name)} mixes versions across these runs "
                f"({rendered}); its means are not comparable."
            )
    return notes


def _needs_a_price_table(row: MatrixRow) -> bool:
    """Say whether a row has an ok correctness Grade that a price table would price."""
    if row.kind is not RunKind.ANSWER:
        return False
    outcomes = row.grader_outcomes.get(CORRECTNESS)
    return outcomes is not None and bool(outcomes.scores)


def _latency_gated(rows: Sequence[MatrixRow]) -> bool:
    """Say whether any row's latency did not measure the provider."""
    return any(row.model_mode not in _MEASURED_MODEL_MODES for row in rows)


def _unpriced_note(row: MatrixRow) -> str:
    """Explain one row whose Cost per Correct Answer cannot be priced."""
    reasons = []
    models = row.cost.unpriced_models
    if len(models) == 1:
        reasons.append(f"the price table has no entry for model {models[0]}")
    elif models:
        reasons.append("the price table has no entry for models " + ", ".join(models))
    missing = row.cost.questions_without_model
    if missing:
        noun = "answer has" if missing == 1 else "answers have"
        step = TRACE_STEP_AGENT_STEP if row.mode is AnswerMode.AGENT else "generate"
        reasons.append(f"{missing} {noun} no {step} step")
    return f"Cost per Correct Answer is — for {_row_label(row)}: " + "; ".join(reasons) + "."


_UNKNOWN = "unknown"
_MATRIX_TEXT_COLUMNS = frozenset({"Variant", "Revision", "Prompt Set Version", "Chat model"})

_CHUNKING_ORDER = (
    "strategy",
    "chunk_size",
    "chunk_overlap",
    "merge_peers",
    "min_chunk_size",
    "parent_child",
    "parent_chunk_size",
)


def _chunking_setting(value: Any) -> str:
    """Render one chunking setting: JSON booleans lowercase, numbers as written."""
    if isinstance(value, bool):
        return "true" if value else "false"
    return str(value)


def _format_chunking(chunking: Mapping[str, Any]) -> str:
    """Render a chunking config as ``key=value`` pairs in a stable order."""
    names = [name for name in _CHUNKING_ORDER if name in chunking]
    names += sorted(set(chunking) - set(names))
    return ", ".join(f"{name}={_chunking_setting(chunking[name])}" for name in names)


def _chunking_signature(chunking: Mapping[str, Any] | None) -> tuple[tuple[str, str], ...] | None:
    """Return a hashable form of a chunking config for comparison."""
    if chunking is None:
        return None
    return tuple(sorted((name, _chunking_setting(value)) for name, value in chunking.items()))


def _chunking_configs_differ(rows: Sequence[MatrixRow | SliceRow]) -> bool:
    """Say whether the rows report different effective chunking configs."""
    return len({_chunking_signature(row.chunking) for row in rows}) > 1


def _variant_column(rows: Sequence[MatrixRow | SliceRow]) -> bool:
    """Say whether the rows need a Variant column, by name or by chunking config."""
    return len({row.variant for row in rows}) > 1 or _chunking_configs_differ(rows)


def _variant_cell(row: MatrixRow | SliceRow, *, show_config: bool) -> str:
    """Render a row's variant, and its effective config only when configs differ."""
    if row.variant is None:
        if show_config and row.chunking is not None:
            return _format_chunking(row.chunking) or "—"
        return "—"
    if not show_config:
        return row.variant
    if row.chunking is None:
        return f"{row.variant} (chunking unknown)"
    config = _format_chunking(row.chunking)
    return f"{row.variant} ({config})" if config else row.variant


def _revision_cell(row: MatrixRow) -> str:
    """Return the run's code revision, or ``unknown`` for an older file."""
    return _UNKNOWN if row.server is None else row.server.revision


def _prompt_set_cell(row: MatrixRow) -> str:
    """Return the run's Prompt Set Version, or ``unknown`` for an older file."""
    return _UNKNOWN if row.server is None else row.server.prompt_set


def _chat_model_cell(row: MatrixRow) -> str:
    """Return the chat role's model, or ``unknown`` when the run records none."""
    if row.server is None:
        return _UNKNOWN
    chat = row.server.models.get("chat")
    return _UNKNOWN if chat is None else chat.model


def _columns(matrix: AblationMatrix) -> tuple[tuple[str, Callable[[MatrixRow], str]], ...]:
    """Return the matrix columns, with one Grader column per Grader in the report."""
    agent_rows = _has_agent_rows(matrix.rows)
    columns: list[tuple[str, Callable[[MatrixRow], str]]] = [
        ("Retrieval Config", lambda row: row.config),
    ]
    if _variant_column(matrix.rows):
        show_config = _chunking_configs_differ(matrix.rows)
        columns.append(("Variant", lambda row: _variant_cell(row, show_config=show_config)))
    columns += [
        ("Revision", _revision_cell),
        ("Prompt Set Version", _prompt_set_cell),
        ("Chat model", _chat_model_cell),
        *(
            (METRIC_LABELS[name], _mode_cell(name, AnswerMode.PIPELINE, _format_metric))
            for name in METRIC_NAMES
        ),
    ]
    if agent_rows:
        columns.append((RECALL_ALL_LABEL, _mode_cell(RECALL_ALL, AnswerMode.AGENT, _format_metric)))
    if _has_leakage_rows(matrix.rows):
        columns.append(("Leakage rate", _leakage_cell))
    columns += [(grader_label(name), _grader_cell(name)) for name in matrix.graders]
    if agent_rows:
        columns += [
            ("Steps", _mode_cell(STEPS, AnswerMode.AGENT, _format_one_decimal)),
            ("Tool calls", _mode_cell(TOOL_CALLS, AnswerMode.AGENT, _format_one_decimal)),
            ("Max steps", _mode_cell(MAX_STEPS_SHARE, AnswerMode.AGENT, _format_metric)),
        ]
    columns += [
        ("Latency p50 (ms)", _latency_cell(LATENCY_P50)),
        ("Latency p95 (ms)", _latency_cell(LATENCY_P95)),
        ("Tokens", _tokens_cell),
        (_cost_label(matrix.currency), _cost_cell),
        ("Scored", lambda row: str(row.scored)),
        ("Skipped", lambda row: str(row.skipped)),
        ("Error", lambda row: str(row.error)),
        ("Concurrency", lambda row: str(row.concurrency)),
    ]
    return tuple(columns)


_RUN_COLUMNS = ("Retrieval Config", "Run ID", "Harness version")

ATTRIBUTION_LABELS = {
    FailureLabel.CORRECT: "Correct",
    FailureLabel.RETRIEVAL_MISS: "Retrieval miss",
    FailureLabel.GENERATION_ERROR: "Generation error",
    FailureLabel.CITATION_ERROR: "Citation error",
    FailureLabel.UNATTRIBUTED: "Unattributed",
}

_NO_SLICES = "No Slice in this report, so there is nothing to break down."
_NO_ANSWER_RUN = "No answer Ablation Run in this report, so there is nothing to attribute."


def _slice_columns(matrix: AblationMatrix) -> tuple[tuple[str, Callable[[SliceRow], str]], ...]:
    """Return a Slice table's columns: metrics, Graders and the scored count."""
    columns: list[tuple[str, Callable[[SliceRow], str]]] = [
        ("Retrieval Config", lambda row: row.config),
    ]
    if _variant_column(matrix.rows):
        show_config = _chunking_configs_differ(matrix.rows)
        columns.append(("Variant", lambda row: _variant_cell(row, show_config=show_config)))
    columns += [
        *(
            (
                METRIC_LABELS[name],
                _dash_without_questions(_mode_cell(name, AnswerMode.PIPELINE, _format_metric)),
            )
            for name in METRIC_NAMES
        ),
    ]
    if _has_agent_rows(matrix.rows):
        columns.append(
            (
                RECALL_ALL_LABEL,
                _dash_without_questions(_mode_cell(RECALL_ALL, AnswerMode.AGENT, _format_metric)),
            )
        )
    if _has_leakage_rows(matrix.rows):
        columns.append(("Leakage rate", _slice_leakage_cell))
    columns += [(grader_label(name), _slice_grader_cell(name)) for name in matrix.graders]
    columns.append(("Scored", _dash_without_questions(lambda row: str(row.scored))))
    return tuple(columns)


def _dash_without_questions(
    format_cell: Callable[[SliceRow], str],
) -> Callable[[SliceRow], str]:
    """Return a Slice cell that is dashed when the config has no question in the Slice."""

    def format_with_dash(row: SliceRow) -> str:
        if row.questions == 0:
            return "—"
        return format_cell(row)

    return format_with_dash


def _slice_grader_cell(name: str) -> Callable[[SliceRow], str]:
    """Return a Slice Grader cell, dashed when the config has no question there."""
    return _dash_without_questions(_grader_cell(name))


def _attribution_columns() -> tuple[tuple[str, Callable[[AttributionRow], str]], ...]:
    """Return the Failure Attribution columns, each count with its share of Graded."""
    return (
        ("Slice", lambda row: row.name),
        ("Graded", lambda row: str(row.graded)),
        *((ATTRIBUTION_LABELS[label], _share_cell(label)) for label in ATTRIBUTION_LABELS),
    )


def _share_cell(label: FailureLabel) -> Callable[[AttributionRow], str]:
    """Return one Failure Attribution cell: the label's count and its share."""

    def format_cell(row: AttributionRow) -> str:
        return _format_share(row.counts[label], row.graded)

    return format_cell


def _format_share(count: int, graded: int) -> str:
    """Format a count with its share of the row's graded questions."""
    if graded == 0:
        return f"{count} (—)"
    return f"{count} ({count / graded:.0%})"


def _questions_phrase(count: int) -> str:
    """Return ``1 question`` or ``3 questions``."""
    return f"{count} {'question' if count == 1 else 'questions'}"


def _markdown_slice_tables(matrix: AblationMatrix) -> list[str]:
    """Render one Markdown table per Slice, separated by a blank line."""
    if not matrix.slice_tables:
        return [_NO_SLICES]
    columns = _slice_columns(matrix)
    lines: list[str] = []
    for index, table in enumerate(matrix.slice_tables):
        if index:
            lines.append("")
        lines += [f"### {_markdown_text(table.name)}", "", _questions_phrase(table.questions), ""]
        lines += _markdown_table(columns, table.rows)
    return lines


def _markdown_attribution_tables(matrix: AblationMatrix) -> list[str]:
    """Render one Markdown Failure Attribution table per answer run."""
    if not matrix.attribution_tables:
        return [_NO_ANSWER_RUN]
    columns = _attribution_columns()
    lines: list[str] = []
    for index, table in enumerate(matrix.attribution_tables):
        if index:
            lines.append("")
        lines += [f"### {_markdown_text(table.config)}", ""]
        lines += _markdown_table(columns, table.rows)
    return lines


def _html_slice_tables(matrix: AblationMatrix) -> list[str]:
    """Render one HTML table per Slice, headed by the Slice and its question count."""
    if not matrix.slice_tables:
        return [f"<p>{escape(_NO_SLICES)}</p>"]
    columns = _slice_columns(matrix)
    lines: list[str] = []
    for table in matrix.slice_tables:
        lines += [
            f"<h3>{escape(table.name)}</h3>",
            f'<p class="note">{_questions_phrase(table.questions)}</p>',
            *_html_table(columns, table.rows, text_columns=_MATRIX_TEXT_COLUMNS),
        ]
    return lines


def _html_attribution_tables(matrix: AblationMatrix) -> list[str]:
    """Render one HTML Failure Attribution table per answer run."""
    if not matrix.attribution_tables:
        return [f"<p>{escape(_NO_ANSWER_RUN)}</p>"]
    columns = _attribution_columns()
    lines: list[str] = []
    for table in matrix.attribution_tables:
        lines += [
            f"<h3>{escape(table.config)}</h3>",
            *_html_table(columns, table.rows),
        ]
    return lines


def _judge_columns() -> tuple[tuple[str, Callable[[JudgeRow], str]], ...]:
    """Return the Judges columns, shared by both renderers."""
    return (
        ("Grader", lambda row: grader_label(row.grader)),
        ("Major", lambda row: str(row.major)),
        ("Fingerprint", lambda row: _judge_fingerprint(row)),
        ("Model", lambda row: row.model or _UNKNOWN),
        (
            "Agreement",
            lambda row: _format_calibration_estimate(row.agreement, row.agreement_ci),
        ),
        (
            "Cohen's kappa",
            lambda row: _format_calibration_estimate(row.kappa, row.kappa_ci),
        ),
        ("Flag", lambda row: row.flag or "—"),
    )


def _judge_fingerprint(row: JudgeRow) -> str:
    """Render a row's fingerprint, marking one attributed by the model-and-major rule."""
    if row.fingerprint is None:
        return _UNKNOWN
    return f"{row.fingerprint} (inferred)" if row.inferred else row.fingerprint


def _calibration_columns() -> tuple[tuple[str, Callable[[CalibrationStats], str]], ...]:
    """Return the Judge calibration columns, shared by both renderers."""
    return (
        ("Grader", lambda row: grader_label(row.grader)),
        ("Labelled (n)", lambda row: str(row.n)),
        ("Agreement", lambda row: _format_calibration_estimate(row.agreement, row.agreement_ci)),
        (
            "Cohen's kappa",
            lambda row: _format_calibration_estimate(row.kappa, row.kappa_ci),
        ),
        ("Skipped", lambda row: str(row.skipped)),
        ("Excluded", lambda row: str(row.excluded)),
    )


def _format_calibration_estimate(
    point: float | None,
    interval: tuple[float, float] | None,
) -> str:
    """Format an agreement or kappa cell with its interval, or a dash."""
    if point is None:
        return "—"
    if interval is None:
        return f"{point:.3f}"
    return f"{point:.3f} [{interval[0]:.3f}, {interval[1]:.3f}]"


def _markdown_calibration_tables(matrix: AblationMatrix) -> list[str]:
    """Render one Markdown Judge calibration table per label file."""
    columns = _calibration_columns()
    lines = ["## Judge calibration", ""]
    for index, table in enumerate(matrix.calibration_tables):
        if index:
            lines.append("")
        lines += [
            f"### {_markdown_text(table.run_id)} · {_markdown_text(table.config)}",
            "",
            f"Judge model: {_markdown_judge_model(table.judge_model)}",
            "",
        ]
        lines += _markdown_table(columns, table.rows)
    for note in _calibration_notes(matrix):
        lines += ["", note]
    return lines


def _html_calibration_tables(matrix: AblationMatrix) -> list[str]:
    """Render one HTML Judge calibration table per label file."""
    columns = _calibration_columns()
    lines: list[str] = []
    for table in matrix.calibration_tables:
        lines += [
            f"<h3>{escape(table.run_id)} · {escape(table.config)}</h3>",
            f'<p class="note">Judge model: {_html_judge_model(table.judge_model)}</p>',
            *_html_table(columns, table.rows),
        ]
    lines += [f'<p class="note">{escape(note)}</p>' for note in _calibration_notes(matrix)]
    return lines


def _markdown_judge_model(judge_model: str | None) -> str:
    """Render the judge model as a code span, or ``none``."""
    return "none" if judge_model is None else f"`{judge_model}`"


def _html_judge_model(judge_model: str | None) -> str:
    """Render the judge model as a code span, or ``none``."""
    return "none" if judge_model is None else f"<code>{escape(judge_model)}</code>"


_KAPPA_UNDEFINED_NOTE = (
    "Cohen's kappa is — when both raters gave every compared answer the same label: "
    "expected agreement is 1, so kappa is undefined. Agreement is still shown, and a "
    "bootstrap resample with undefined kappa is dropped from the interval."
)


def _calibration_notes(matrix: AblationMatrix) -> list[str]:
    """Explain the only undefined calibration estimate the tables can show."""
    if any(
        row.n > 0 and row.kappa is None for table in matrix.calibration_tables for row in table.rows
    ):
        return [_KAPPA_UNDEFINED_NOTE]
    return []


def _markdown_notes(matrix: AblationMatrix) -> list[str]:
    """Return the notes under the Markdown matrix, each as its own paragraph."""
    return [line for note in _notes(matrix) for line in ("", note)]


def _markdown_table[RowT](
    columns: Sequence[tuple[str, Callable[[RowT], str]]],
    rows: Sequence[RowT],
) -> list[str]:
    """Format one Markdown table: its header, separator and one line per row."""
    lines = [
        "| " + " | ".join(label for label, _ in columns) + " |",
        "| " + " | ".join("---" for _ in columns) + " |",
    ]
    return lines + [_markdown_row(row, columns) for row in rows]


def _markdown_row[RowT](row: RowT, columns: Sequence[tuple[str, Callable[[RowT], str]]]) -> str:
    """Format one Markdown table row."""
    cells = (_markdown_text(format_cell(row)) for _, format_cell in columns)
    return "| " + " | ".join(cells) + " |"


def _markdown_text(value: str) -> str:
    """Keep a value from ending a Markdown table cell early."""
    return value.replace("|", "\\|")


def _html_table[RowT](
    columns: Sequence[tuple[str, Callable[[RowT], str]]],
    rows: Sequence[RowT],
    *,
    caption: str | None = None,
    text_columns: frozenset[str] = frozenset(),
) -> list[str]:
    """Format one HTML table, with an optional caption, as a scrollable block."""
    lines = ['<div class="table-wrap">', "<table>"]
    if caption is not None:
        lines.append(f"<caption>{escape(caption)}</caption>")
    lines += [
        "<thead><tr>",
        *(
            f"<th>{escape(label)}</th>"
            if index == 0 or label in text_columns
            else f'<th class="num">{escape(label)}</th>'
            for index, (label, _) in enumerate(columns)
        ),
        "</tr></thead>",
        "<tbody>",
        *(_html_row(row, columns, text_columns) for row in rows),
        "</tbody>",
        "</table>",
        "</div>",
    ]
    return lines


def _html_row[RowT](
    row: RowT,
    columns: Sequence[tuple[str, Callable[[RowT], str]]],
    text_columns: frozenset[str] = frozenset(),
) -> str:
    """Format one HTML table row."""
    cells = [
        f"<td>{escape(format_cell(row))}</td>"
        if index == 0 or label in text_columns
        else f'<td class="num">{escape(format_cell(row))}</td>'
        for index, (label, format_cell) in enumerate(columns)
    ]
    return "<tr>" + "".join(cells) + "</tr>"


def _html_run_row(row: MatrixRow) -> str:
    """Format one Runs table row."""
    return (
        "<tr>"
        f"<td>{escape(row.config)}</td>"
        f"<td><code>{escape(row.run_id)}</code></td>"
        f"<td>{escape(row.harness_version)}</td>"
        "</tr>"
    )


def _mixed_concurrency(rows: Sequence[MatrixRow]) -> bool:
    """Say whether the rows' latencies were measured under different load."""
    return len({row.concurrency for row in rows}) > 1


def _concurrency_note(rows: Sequence[MatrixRow]) -> str:
    """Explain that latency compares only at one concurrency."""
    levels = ", ".join(str(value) for value in sorted({row.concurrency for row in rows}))
    return (
        f"These runs used different concurrency ({levels}); compare latency only "
        "within one concurrency."
    )


_BANNER_INTRO = "Runs differ; comparing them is still allowed."


def _mismatch_banner(matrix: AblationMatrix) -> str | None:
    """Name what differs between the rows, or None when every row matches."""
    rows = matrix.rows
    if len(rows) < 2:
        return None
    sections = []
    revisions = [_revision_cell(row) for row in rows]
    if _differs(revisions):
        sections.append("Revision: " + _per_config(rows, revisions) + ".")
    prompt_sets = [_prompt_set_cell(row) for row in rows]
    if _differs(prompt_sets):
        sections.append("Prompt Set Version: " + _per_config(rows, prompt_sets) + ".")
    prompt_lines = _prompt_differences(rows)
    if prompt_lines:
        sections.append("Prompts: " + "; ".join(prompt_lines) + ".")
    model_lines = _model_differences(rows)
    if model_lines:
        sections.append("Models: " + "; ".join(model_lines) + ".")
    response_lines = _response_model_differences(rows)
    if response_lines:
        sections.append("Response models: " + "; ".join(response_lines) + ".")
    if not sections:
        return None
    return _BANNER_INTRO + " " + " ".join(sections)


def _differs(values: Sequence[str]) -> bool:
    """Say whether the rows carry more than one value."""
    return len(set(values)) > 1


def _per_config(rows: Sequence[MatrixRow], values: Sequence[str]) -> str:
    """Render one value per row, in row order, named by variant when it has one."""
    return ", ".join(
        f"{value} ({_row_label(row)})" for row, value in zip(rows, values, strict=True)
    )


def _row_label(row: MatrixRow) -> str:
    """Name a row's config, prefixing its variant when the run measured one."""
    if row.variant is None:
        return row.config
    return f"{row.variant}/{row.config}"


def _prompt_differences(rows: Sequence[MatrixRow]) -> list[str]:
    """Name each Prompt whose version differs, with its per-config versions."""
    names = sorted({name for row in rows if row.server is not None for name in row.server.prompts})
    lines = []
    for name in names:
        values = [
            _UNKNOWN if row.server is None else row.server.prompts.get(name, _UNKNOWN)
            for row in rows
        ]
        if _differs(values):
            lines.append(f"{name} {_per_config(rows, values)}")
    return lines


def _model_differences(rows: Sequence[MatrixRow]) -> list[str]:
    """Name each configured role whose model differs, with its per-config values."""
    roles = sorted({role for row in rows if row.server is not None for role in row.server.models})
    lines = []
    for role in roles:
        values = [
            (
                _UNKNOWN
                if row.server is None or role not in row.server.models
                else row.server.models[role].model
            )
            for row in rows
        ]
        if _differs(values):
            lines.append(f"{role} {_per_config(rows, values)}")
    return lines


def _response_model_differences(rows: Sequence[MatrixRow]) -> list[str]:
    """Name each role whose response models differ across the rows recording it."""
    roles = sorted({role for row in rows for role in row.response_models})
    lines = []
    for role in roles:
        recorded = [
            (row, " + ".join(row.response_models[role]))
            for row in rows
            if row.response_models.get(role)
        ]
        values = [value for _, value in recorded]
        if _differs(values):
            lines.append(f"{role} " + _per_config([row for row, _ in recorded], values))
    return lines


_HTML_STYLE = """\
:root {
  color-scheme: light dark;
  --page: #ffffff;
  --ink: #1d1d1f;
  --muted: #5f6368;
  --line: #d8d8dd;
  --head: #f4f4f6;
}
@media (prefers-color-scheme: dark) {
  :root {
    --page: #17171b;
    --ink: #ececf1;
    --muted: #a0a0aa;
    --line: #3a3a42;
    --head: #232329;
  }
}
body {
  margin: 0;
  padding: 2rem 1rem;
  background: var(--page);
  color: var(--ink);
  font: 16px/1.5 system-ui, -apple-system, "Segoe UI", sans-serif;
}
main { max-width: 72rem; margin: 0 auto; }
h1 { margin: 0 0 0.5rem; font-size: 1.75rem; }
h2 { margin-top: 2rem; font-size: 1.25rem; }
h3 { margin-top: 1.5rem; font-size: 1.05rem; }
p { color: var(--muted); }
code { font-size: 0.9em; }
dl {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: 0.15rem 1rem;
  margin: 1.5rem 0;
}
dt { color: var(--muted); }
dd { margin: 0; }
.table-wrap { overflow-x: auto; }
table {
  border-collapse: collapse;
  width: 100%;
  margin: 1rem 0 1.5rem;
  font-size: 0.95rem;
}
caption { text-align: left; color: var(--muted); padding-bottom: 0.4rem; }
th, td {
  border-bottom: 1px solid var(--line);
  padding: 0.45rem 0.6rem;
  text-align: left;
  vertical-align: top;
}
thead th { background: var(--head); font-weight: 600; white-space: nowrap; }
td.num, th.num { text-align: right; white-space: nowrap; }
.note { font-size: 0.9rem; }
.banner {
  border-left: 4px solid #b26a00;
  background: var(--head);
  color: var(--ink);
  padding: 0.6rem 0.8rem;
  margin: 0 0 1rem;
}
"""
