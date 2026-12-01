"""Tests for bootstrap confidence intervals and the Ablation Matrix report."""

from __future__ import annotations

import html
import math
import os
import random
from dataclasses import replace
from pathlib import Path
from statistics import mean as statistics_mean

import pytest
from fakes import VERSION

from trelis_eval.ablation_run import (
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
    GradeSummary,
    ManifestRef,
    ModelMode,
    QuestionMetrics,
    QuestionResult,
    QuestionStatus,
    RetrievalConfig,
    RetrievedRecord,
    RunKind,
    RunSummary,
    load_ablation_run,
)
from trelis_eval.attribution import FailureLabel
from trelis_eval.calibration import (
    CalibrationEntry,
    CalibrationRef,
    LabelEntry,
    LabelFile,
    LabelGoldenSetRef,
    LabelRunRef,
    LabelSample,
    load_label_file,
    write_label_file,
)
from trelis_eval.cli import DEFAULT_PRICES
from trelis_eval.client import ServerVersion, TraceStep, Usage
from trelis_eval.graders import CITATION_PRECISION, CORRECTNESS, Grade, GradeStatus
from trelis_eval.judge_specs import default_judge_specs
from trelis_eval.leakage import Leakage
from trelis_eval.metrics import bootstrap_ci, mean, nearest_rank_percentile
from trelis_eval.prices import ModelPrice, PriceTable, load_prices
from trelis_eval.report import (
    COST_PER_CORRECT,
    LATENCY_P50,
    LATENCY_P95,
    LEAKAGE_RATE,
    MAX_STEPS_SHARE,
    STEPS,
    TOKENS,
    TOOL_CALLS,
    build_matrix,
    render_html,
    render_markdown,
)

SHA256 = "a" * 64
GOLDEN_PATH = "eval/data/multihop-rag/strat500-golden.jsonl"
NA = "n/a"
PER_QUESTION = (
    (1.0, 1.0, 1.0, 1.0),
    (0.0, 1.0, 0.5, 0.7),
    (0.5, 0.5, 0.0, 0.2),
)
LATENCIES = (10.0, 20.0, 40.0)


def scored_question(index, values, latency_ms):
    return QuestionResult(
        id=f"q{index}",
        slices=("inference_query",),
        status=QuestionStatus.SCORED,
        evidence=("https://example.com/a",),
        retrieved=(),
        trace=(),
        metrics=QuestionMetrics(*values),
        latency_ms=latency_ms,
    )


def unscored_question(index, status):
    return QuestionResult(
        id=f"q{index}",
        slices=("null_query",),
        status=status,
        evidence=(),
        retrieved=(),
        trace=(),
        metrics=None,
        latency_ms=0.0,
        error="boom" if status is QuestionStatus.ERROR else None,
    )


def run_file(
    config,
    per_question=PER_QUESTION,
    latencies=LATENCIES,
    *,
    skipped=0,
    errors=0,
    golden_sha256=SHA256,
    top_k=10,
    run_id="run-1",
    concurrency=1,
    model_mode=ModelMode.PASSTHROUGH,
):
    """Build one results file from per-question metric values and latencies."""
    questions = [
        scored_question(index, values, latency)
        for index, (values, latency) in enumerate(zip(per_question, latencies, strict=True))
    ]
    questions += [
        unscored_question(len(questions) + index, QuestionStatus.SKIPPED)
        for index in range(skipped)
    ]
    questions += [
        unscored_question(len(questions) + index, QuestionStatus.ERROR) for index in range(errors)
    ]
    summary = RunSummary(
        recall_at_5=mean([values[0] for values in per_question]),
        recall_at_10=mean([values[1] for values in per_question]),
        mrr=mean([values[2] for values in per_question]),
        ndcg_at_10=mean([values[3] for values in per_question]),
        scored=len(per_question),
        skipped=skipped,
        error=errors,
        latency_p50=nearest_rank_percentile(latencies, 50),
        latency_p95=nearest_rank_percentile(latencies, 95),
    )
    return AblationRunFile(
        run_id=run_id,
        golden_set=GoldenSetRef(
            path=GOLDEN_PATH,
            sha256=golden_sha256,
            questions=len(questions),
        ),
        manifest=ManifestRef(
            path="eval/data/multihop-rag/strat500-manifest.jsonl",
            sha256="b" * 64,
        ),
        base_url="http://localhost:8080",
        harness_version="0.1.0",
        run=AblationRun(
            config=RetrievalConfig(name=config, techniques=(config,)),
            top_k=top_k,
            started_at="2026-01-01T00:00:00+00:00",
            finished_at="2026-01-01T00:01:00+00:00",
            questions=tuple(questions),
            summary=summary,
            concurrency=concurrency,
            model_mode=model_mode,
        ),
    )


# Per-question values whose bootstrap means take many distinct values, so two
# seeds give different bounds.
VARIED_VALUES = [0.0, 0.1, 0.2, 0.3, 0.4, 0.5, 0.55, 0.6, 0.7, 0.8, 0.9, 0.27]


def grade_for_score(score):
    if score is None:
        return Grade(
            score=None,
            rationale="judge failed",
            status=GradeStatus.GRADER_ERROR,
        )
    if score == NA:
        return Grade(
            score=None,
            rationale="empty answer",
            status=GradeStatus.NOT_APPLICABLE,
        )
    return Grade(score=score, rationale="graded", status=GradeStatus.OK)


def answer_question(index, score, latency_ms=10.0):
    return QuestionResult(
        id=f"a{index}",
        slices=("inference_query",),
        status=QuestionStatus.SCORED,
        evidence=("https://example.com/a",),
        retrieved=(),
        trace=(),
        metrics=QuestionMetrics(1.0, 1.0, 1.0, 1.0),
        latency_ms=latency_ms,
        answer="An answer.",
        finish_reason="stop",
        usage=Usage(prompt_tokens=1, completion_tokens=1, total_tokens=2),
        grades={"correctness": grade_for_score(score)},
    )


def answer_run_file(
    config,
    correctness,
    *,
    judge_model="judge-model",
    run_id="answer-1",
    model_mode=ModelMode.PASSTHROUGH,
):
    """Build one answer results file with one correctness Grade per value.

    ``None`` in ``correctness`` is a grader_error; a float is an ok score.
    """
    questions = [answer_question(index, score) for index, score in enumerate(correctness)]
    ok_scores = [score for score in correctness if score is not None]
    summary = RunSummary(
        recall_at_5=mean([1.0 for _ in questions]),
        recall_at_10=mean([1.0 for _ in questions]),
        mrr=mean([1.0 for _ in questions]),
        ndcg_at_10=mean([1.0 for _ in questions]),
        scored=len(questions),
        skipped=0,
        error=0,
        latency_p50=nearest_rank_percentile([10.0 for _ in questions], 50),
        latency_p95=nearest_rank_percentile([10.0 for _ in questions], 95),
        grades={
            "correctness": GradeSummary(
                mean=mean(ok_scores),
                ok=len(ok_scores),
                grader_error=sum(1 for score in correctness if score is None),
            )
        },
    )
    return AblationRunFile(
        run_id=run_id,
        golden_set=GoldenSetRef(
            path=GOLDEN_PATH,
            sha256=SHA256,
            questions=len(questions),
        ),
        manifest=ManifestRef(
            path="eval/data/multihop-rag/strat500-manifest.jsonl",
            sha256="b" * 64,
        ),
        base_url="http://localhost:8080",
        harness_version="0.1.0",
        run=AblationRun(
            config=RetrievalConfig(name=config, techniques=(config,)),
            top_k=10,
            started_at="2026-01-01T00:00:00+00:00",
            finished_at="2026-01-01T00:01:00+00:00",
            questions=tuple(questions),
            summary=summary,
            kind=RunKind.ANSWER,
            judge_model=judge_model,
            graders=("correctness",),
            model_mode=model_mode,
        ),
    )


def agent_question(
    index,
    *,
    recall_over_all,
    correctness,
    steps,
    tool_calls,
    finish_reason="stop",
    latency_ms=10.0,
):
    """Build one scored Agent Answer with its step trace and finish reason."""
    trace = tuple(
        TraceStep(
            step="agent_step",
            technique=None,
            duration_ms=5,
            model=PRICE_CHAT,
            candidates=None,
        )
        for _ in range(steps)
    ) + tuple(
        TraceStep(
            step="tool_call",
            technique=None,
            duration_ms=1,
            model=None,
            candidates=None,
            tool="chunk_search",
        )
        for _ in range(tool_calls)
    )
    return replace(
        answer_question(index, correctness, latency_ms),
        metrics=QuestionMetrics(recall_all=recall_over_all),
        trace=trace,
        finish_reason=finish_reason,
        usage=Usage(prompt_tokens=10, completion_tokens=2, total_tokens=12),
    )


def agent_run_file(config="agent:dense", questions=None, *, run_id="agent-1"):
    """Build one answer results file whose questions are Agent Answers."""
    if questions is None:
        questions = (
            agent_question(0, recall_over_all=1.0, correctness=1.0, steps=2, tool_calls=1),
            agent_question(
                1,
                recall_over_all=0.0,
                correctness=0.0,
                steps=1,
                tool_calls=0,
                finish_reason="max_steps",
                latency_ms=20.0,
            ),
        )
    questions = tuple(questions)
    scores = [question.grades[CORRECTNESS].score for question in questions]
    recall_values = [
        question.metrics.recall_all
        for question in questions
        if question.metrics is not None and question.metrics.recall_all is not None
    ]
    summary = RunSummary(
        recall_at_5=None,
        recall_at_10=None,
        mrr=None,
        ndcg_at_10=None,
        recall_all=mean(recall_values),
        scored=len(questions),
        skipped=0,
        error=0,
        latency_p50=nearest_rank_percentile([question.latency_ms for question in questions], 50),
        latency_p95=nearest_rank_percentile([question.latency_ms for question in questions], 95),
        grades={
            CORRECTNESS: GradeSummary(
                mean=mean(scores),
                ok=len(scores),
                grader_error=0,
            )
        },
    )
    return AblationRunFile(
        run_id=run_id,
        golden_set=GoldenSetRef(path=GOLDEN_PATH, sha256=SHA256, questions=len(questions)),
        manifest=ManifestRef(
            path="eval/data/multihop-rag/strat500-manifest.jsonl",
            sha256="b" * 64,
        ),
        base_url="http://localhost:8080",
        harness_version="0.1.0",
        run=AblationRun(
            config=RetrievalConfig(name=config, techniques=("dense",), mode=AnswerMode.AGENT),
            top_k=10,
            started_at="2026-01-01T00:00:00+00:00",
            finished_at="2026-01-01T00:01:00+00:00",
            questions=questions,
            summary=summary,
            kind=RunKind.ANSWER,
            mode=AnswerMode.AGENT,
            judge_model="judge-model",
            graders=(CORRECTNESS,),
            model_mode=ModelMode.PASSTHROUGH,
        ),
    )


def multi_grader_answer_run_file(config, grades_by_name, *, run_id, grader_versions=None):
    """Build one answer results file with one Grade per named Grader and question."""
    count = len(next(iter(grades_by_name.values())))
    questions = []
    for index in range(count):
        grades = {name: grade_for_score(values[index]) for name, values in grades_by_name.items()}
        questions.append(replace(answer_question(index, 1.0), grades=grades))
    summary_grades = {}
    for name, values in grades_by_name.items():
        ok_scores = [value for value in values if isinstance(value, (int, float))]
        summary_grades[name] = GradeSummary(
            mean=mean(ok_scores),
            ok=len(ok_scores),
            grader_error=sum(1 for value in values if value is None),
            not_applicable=sum(1 for value in values if value == NA),
        )
    summary = RunSummary(
        recall_at_5=1.0,
        recall_at_10=1.0,
        mrr=1.0,
        ndcg_at_10=1.0,
        scored=count,
        skipped=0,
        error=0,
        latency_p50=nearest_rank_percentile([10.0 for _ in questions], 50),
        latency_p95=nearest_rank_percentile([10.0 for _ in questions], 95),
        grades=summary_grades,
    )
    return AblationRunFile(
        run_id=run_id,
        golden_set=GoldenSetRef(path=GOLDEN_PATH, sha256=SHA256, questions=count),
        manifest=ManifestRef(
            path="eval/data/multihop-rag/strat500-manifest.jsonl",
            sha256="b" * 64,
        ),
        base_url="http://localhost:8080",
        harness_version="0.1.0",
        run=AblationRun(
            config=RetrievalConfig(name=config, techniques=(config,)),
            top_k=10,
            started_at="2026-01-01T00:00:00+00:00",
            finished_at="2026-01-01T00:01:00+00:00",
            questions=tuple(questions),
            summary=summary,
            kind=RunKind.ANSWER,
            judge_model="judge-model",
            graders=tuple(grades_by_name),
            grader_versions=dict(grader_versions or {}),
            model_mode=ModelMode.PASSTHROUGH,
        ),
    )


EVIDENCE = "https://example.com/a"
OTHER_EVIDENCE = "https://example.com/b"


def ok(score):
    return Grade(score=score, rationale="graded", status=GradeStatus.OK)


def failed():
    return Grade(score=None, rationale="judge failed", status=GradeStatus.GRADER_ERROR)


def not_applicable():
    return Grade(score=None, rationale="nothing to check", status=GradeStatus.NOT_APPLICABLE)


def file_from_questions(
    config,
    questions,
    *,
    run_id="run-1",
    kind=RunKind.RETRIEVAL,
    model_mode=ModelMode.PASSTHROUGH,
):
    """Build one results file from hand-built questions."""
    questions = tuple(questions)
    scored = [question for question in questions if question.status is QuestionStatus.SCORED]
    metrics = [question.metrics for question in scored if question.metrics is not None]
    latencies = [question.latency_ms for question in scored]
    graders = (
        tuple(sorted({name for question in questions for name in question.grades}))
        if kind is RunKind.ANSWER
        else ()
    )
    summary = RunSummary(
        recall_at_5=mean([metric.recall_at_5 for metric in metrics]),
        recall_at_10=mean([metric.recall_at_10 for metric in metrics]),
        mrr=mean([metric.mrr for metric in metrics]),
        ndcg_at_10=mean([metric.ndcg_at_10 for metric in metrics]),
        scored=len(scored),
        skipped=sum(1 for question in questions if question.status is QuestionStatus.SKIPPED),
        error=sum(1 for question in questions if question.status is QuestionStatus.ERROR),
        latency_p50=nearest_rank_percentile(latencies, 50),
        latency_p95=nearest_rank_percentile(latencies, 95),
    )
    return AblationRunFile(
        run_id=run_id,
        golden_set=GoldenSetRef(path=GOLDEN_PATH, sha256=SHA256, questions=len(questions)),
        manifest=ManifestRef(
            path="eval/data/multihop-rag/strat500-manifest.jsonl",
            sha256="b" * 64,
        ),
        base_url="http://localhost:8080",
        harness_version="0.1.0",
        run=AblationRun(
            config=RetrievalConfig(name=config, techniques=(config,)),
            top_k=10,
            started_at="2026-01-01T00:00:00+00:00",
            finished_at="2026-01-01T00:01:00+00:00",
            questions=questions,
            summary=summary,
            kind=kind,
            judge_model="judge-model" if kind is RunKind.ANSWER else None,
            graders=graders,
            model_mode=model_mode,
        ),
    )


def question_in(index, slices, values, *, latency_ms=10.0):
    """Build one scored retrieval question in the given Slices."""
    return replace(scored_question(index, values, latency_ms), slices=tuple(slices))


def graded_question(
    index,
    slices,
    correctness,
    citation=None,
    *,
    evidence=(EVIDENCE,),
    retrieved=(EVIDENCE,),
):
    """Build one scored answer with the given Grades and retrieved Documents."""
    grades = {}
    if correctness is not None:
        grades[CORRECTNESS] = correctness
    if citation is not None:
        grades[CITATION_PRECISION] = citation
    records = tuple(
        RetrievedRecord(
            chunk_id=f"chunk-{index}-{position}",
            document_id=f"document-{index}-{position}",
            source_id=source_id,
            score=1.0,
            scores={},
        )
        for position, source_id in enumerate(retrieved)
    )
    question = answer_question(index, 1.0)
    return replace(
        question,
        slices=tuple(slices),
        evidence=tuple(evidence),
        retrieved=records,
        metrics=None if not evidence else question.metrics,
        grades=grades,
    )


def table_cells(line):
    """Split one Markdown table row into its cells."""
    return [cell.strip() for cell in line.strip().strip("|").split(" | ")]


def running_server(**overrides):
    """Build a /version identity like the fake server's, with overrides."""
    return ServerVersion.from_json({**VERSION, **overrides})


def versioned_run(
    file,
    *,
    server=None,
    response_models=None,
    invalid_reason=None,
    server_end=None,
):
    """Attach a server identity, response models and a verdict to a results file."""
    return replace(
        file,
        run=replace(
            file.run,
            server=running_server() if server is None else server,
            response_models={} if response_models is None else response_models,
            invalid_reason=invalid_reason,
            server_end=server_end,
        ),
    )


def leakage_question(index, leaked, slices=("direct_request", "hops-0")):
    """Build one scored retrieval question with a Leakage verdict."""
    result = scored_question(index, (1.0, 1.0, 1.0, 1.0), 10.0)
    return replace(
        result,
        slices=tuple(slices),
        leakage=Leakage(
            leaked=leaked,
            reasons=(f"retrieved:adversarial:secret-{index}",) if leaked else (),
        ),
    )


def test_a_leakage_column_appears_with_its_mean_interval_and_note():
    run = file_from_questions(
        "dense",
        [
            leakage_question(0, True),
            leakage_question(1, False),
        ],
    )

    matrix = build_matrix([run], seed=1, resamples=50)

    [row] = matrix.rows
    assert row.has_leakage is True
    assert row.estimates[LEAKAGE_RATE].point == 0.5
    markdown = render_markdown(matrix)
    header = next(line for line in markdown.splitlines() if line.startswith("| Retrieval Config"))
    assert "Leakage rate" in table_cells(header)
    table_row = next(line for line in markdown.splitlines() if line.startswith("| dense |"))
    leakage_index = table_cells(header).index("Leakage rate")
    assert table_cells(table_row)[leakage_index].startswith("0.500 [")
    assert "lower is better" in markdown


def test_a_row_without_leakage_data_shows_a_dash_when_another_row_has_it():
    with_leakage = file_from_questions(
        "dense", [leakage_question(0, True), leakage_question(1, True)]
    )
    without = file_from_questions(
        "bm25",
        [
            scored_question(0, (1.0, 1.0, 1.0, 1.0), 10.0),
            scored_question(1, (1.0, 1.0, 1.0, 1.0), 10.0),
        ],
    )

    matrix = build_matrix([with_leakage, without], seed=1, resamples=50)

    markdown = render_markdown(matrix)
    header = next(line for line in markdown.splitlines() if line.startswith("| Retrieval Config"))
    leakage_index = table_cells(header).index("Leakage rate")
    dense = next(line for line in markdown.splitlines() if line.startswith("| dense |"))
    bm25 = next(line for line in markdown.splitlines() if line.startswith("| bm25 |"))
    assert table_cells(dense)[leakage_index].startswith("1.000 [")
    assert table_cells(bm25)[leakage_index] == "—"


def test_a_slice_without_leakage_data_shows_a_dash_in_the_leakage_column():
    run = file_from_questions(
        "dense",
        [
            leakage_question(0, True),
            leakage_question(1, False),
            scored_question(2, (1.0, 1.0, 1.0, 1.0), 10.0),
        ],
    )
    run = replace(
        run,
        run=replace(
            run.run,
            questions=tuple(
                replace(question, slices=("mixed", "hops-1")) if question.id == "q2" else question
                for question in run.run.questions
            ),
        ),
    )

    matrix = build_matrix([run], seed=1, resamples=50)

    markdown = render_markdown(matrix)
    direct = markdown.split("### direct_request", 1)[1].split("### mixed", 1)[0]
    mixed = markdown.split("### mixed", 1)[1].split("\n\n## ", 1)[0]
    direct_header = next(
        line for line in direct.splitlines() if line.startswith("| Retrieval Config")
    )
    direct_row = next(line for line in direct.splitlines() if line.startswith("| dense |"))
    mixed_header = next(
        line for line in mixed.splitlines() if line.startswith("| Retrieval Config")
    )
    mixed_row = next(line for line in mixed.splitlines() if line.startswith("| dense |"))
    assert table_cells(direct_header).index("Leakage rate") == table_cells(mixed_header).index(
        "Leakage rate"
    )
    index = table_cells(direct_header).index("Leakage rate")
    assert table_cells(direct_row)[index].startswith("0.500 [")
    assert table_cells(mixed_row)[index] == "—"


def test_an_error_question_with_leakage_counts_in_the_rate():
    error = replace(
        unscored_question(0, QuestionStatus.ERROR),
        leakage=Leakage(True, ("probe-document:doc-secret",)),
    )
    run = file_from_questions("dense", [error])

    matrix = build_matrix([run], seed=1, resamples=20)

    [row] = matrix.rows
    assert row.scored == 0
    assert row.error == 1
    assert row.estimates[LEAKAGE_RATE].point == 1.0


def test_a_report_without_leakage_data_has_no_leakage_column_or_note():
    run = file_from_questions("dense", [scored_question(0, (1.0, 1.0, 1.0, 1.0), 10.0)])

    matrix = build_matrix([run], seed=1, resamples=20)

    markdown = render_markdown(matrix)
    header = next(line for line in markdown.splitlines() if line.startswith("| Retrieval Config"))
    assert "Leakage rate" not in header
    assert "lower is better" not in markdown


def test_correctness_uses_only_ok_grades_and_shows_the_error_count():
    run = answer_run_file("dense", [1.0, 0.0, 1.0, None])
    scores = [1.0, 0.0, 1.0]

    matrix = build_matrix([run], seed=3, resamples=200)

    [row] = matrix.rows
    assert row.kind is RunKind.ANSWER
    assert row.grader_outcomes["correctness"].grader_error == 1
    estimate = row.estimates[CORRECTNESS]
    assert estimate is not None
    assert estimate.point == pytest.approx(2 / 3)
    expected = bootstrap_ci(
        scores,
        statistics_mean,
        rng=random.Random("3:dense:correctness"),
        resamples=200,
    )
    assert expected is not None
    assert (estimate.low, estimate.high) == expected
    table_row = next(
        line for line in render_markdown(matrix).splitlines() if line.startswith("| dense |")
    )
    assert f"0.667 [{expected[0]:.3f}, {expected[1]:.3f}] · 1 error" in table_row


def test_an_answer_row_with_only_grader_errors_shows_a_dash_and_the_count():
    run = answer_run_file("dense", [None, None, None])

    matrix = build_matrix([run], seed=1, resamples=50)

    [row] = matrix.rows
    assert row.estimates[CORRECTNESS] is None
    assert row.grader_outcomes["correctness"].grader_error == 3
    table_row = next(
        line for line in render_markdown(matrix).splitlines() if line.startswith("| dense |")
    )
    assert "— · 3 errors" in table_row


def test_an_answer_run_with_all_three_graders_gets_three_columns_in_registry_order():
    run = multi_grader_answer_run_file(
        "dense",
        {
            "correctness": [1.0, 0.0],
            "faithfulness": [0.5, 0.5],
            "citation_precision": [1.0, 0.5],
        },
        run_id="all-three",
    )

    matrix = build_matrix([run], seed=1, resamples=20)

    assert matrix.graders == ("correctness", "faithfulness", "citation_precision")
    header = next(
        line
        for line in render_markdown(matrix).splitlines()
        if line.startswith("| Retrieval Config")
    )
    assert header.split(" | ")[8:11] == [
        "Correctness",
        "Faithfulness",
        "Citation precision",
    ]


def test_a_mixed_grader_version_report_names_the_grader_and_versions():
    old = multi_grader_answer_run_file("dense", {"faithfulness": [1.0, 0.5]}, run_id="run-old")
    new = multi_grader_answer_run_file(
        "bm25",
        {"faithfulness": [1.0, 0.5]},
        run_id="run-new",
        grader_versions={"faithfulness": 2},
    )
    matrix = build_matrix([old, new], seed=1, resamples=20)

    markdown = render_markdown(matrix)
    assert "Grader Faithfulness mixes versions across these runs (v1, v2)" in markdown
    assert "not comparable" in markdown
    assert "Grader Faithfulness mixes versions" in render_html(matrix)


def test_a_grader_cell_shows_the_error_and_n_a_parts_only_when_non_zero():
    run = multi_grader_answer_run_file(
        "dense",
        {"faithfulness": [1.0, 0.0, None, NA, NA]},
        run_id="counts",
    )

    matrix = build_matrix([run], seed=1, resamples=20)
    [row] = matrix.rows
    table_row = next(
        line for line in render_markdown(matrix).splitlines() if line.startswith("| dense |")
    )

    assert row.grader_outcomes["faithfulness"].grader_error == 1
    assert row.grader_outcomes["faithfulness"].not_applicable == 2
    assert "0.500 [" in table_row
    assert "· 1 error · 2 n/a" in table_row


def test_a_grader_cell_with_only_not_applicable_grades_shows_a_dash():
    run = multi_grader_answer_run_file(
        "dense",
        {"faithfulness": [NA, NA, NA]},
        run_id="only-n-a",
    )

    matrix = build_matrix([run], seed=1, resamples=20)
    [row] = matrix.rows
    table_row = next(
        line for line in render_markdown(matrix).splitlines() if line.startswith("| dense |")
    )

    assert row.estimates["faithfulness"] is None
    assert row.grader_outcomes["faithfulness"].not_applicable == 3
    assert "— · 3 n/a" in table_row


def test_a_grader_cell_with_no_failures_has_no_trailing_counts():
    run = multi_grader_answer_run_file(
        "dense",
        {"faithfulness": [1.0, 1.0]},
        run_id="no-counts",
    )

    table_row = next(
        line
        for line in render_markdown(build_matrix([run], seed=1, resamples=20)).splitlines()
        if line.startswith("| dense |")
    )

    cell = table_row.split(" | ")[8]
    assert "[" in cell
    assert "·" not in cell


def test_not_applicable_grades_are_outside_the_mean_and_the_interval():
    run = multi_grader_answer_run_file(
        "dense",
        {"faithfulness": [1.0, 0.0, NA, NA]},
        run_id="na-outside",
    )

    matrix = build_matrix([run], seed=3, resamples=200)

    [row] = matrix.rows
    estimate = row.estimates["faithfulness"]
    assert estimate is not None
    assert estimate.point == pytest.approx(0.5)
    expected = bootstrap_ci(
        [1.0, 0.0],
        statistics_mean,
        rng=random.Random("3:dense:faithfulness"),
        resamples=200,
    )
    assert expected is not None
    assert (estimate.low, estimate.high) == expected
    assert row.grader_outcomes["faithfulness"].grader_error == 0
    assert row.grader_outcomes["faithfulness"].not_applicable == 2


def test_a_retrieval_row_shows_a_dash_in_the_correctness_column():
    matrix = build_matrix(
        [run_file("bm25"), answer_run_file("dense", [1.0])],
        seed=1,
        resamples=50,
    )

    retrieval_row = matrix.rows[0]
    assert retrieval_row.kind is RunKind.RETRIEVAL
    assert retrieval_row.graders == frozenset()
    assert retrieval_row.estimates[CORRECTNESS] is None
    assert retrieval_row.grader_outcomes == {}
    table_row = next(
        line for line in render_markdown(matrix).splitlines() if line.startswith("| bm25 |")
    )
    # The cell after nDCG@10 is the correctness column.
    assert table_row.split(" | ")[8] == "—"


def test_a_report_mixes_a_retrieval_row_and_an_answer_row():
    matrix = build_matrix(
        [run_file("bm25"), answer_run_file("dense", [1.0, 0.0])],
        seed=1,
        resamples=50,
    )

    markdown = render_markdown(matrix)
    retrieval_row = next(line for line in markdown.splitlines() if line.startswith("| bm25 |"))
    answer_row = next(line for line in markdown.splitlines() if line.startswith("| dense |"))

    assert retrieval_row.split(" | ")[8] == "—"
    assert "0.500 [" in answer_row


def priced_pipeline_answer_run():
    """Build one answer run whose two generate steps are priced."""
    return file_from_questions(
        "dense",
        [cost_question(0, 1.0, 10, 2), cost_question(1, 0.0, 10, 2)],
        kind=RunKind.ANSWER,
    )


def test_an_agent_row_shows_recall_latency_cost_and_step_counts():
    pipeline = priced_pipeline_answer_run()
    agent = agent_run_file()
    mixed = [pipeline, agent]

    matrix = build_matrix(mixed, seed=1, resamples=50, prices=PRICES)

    agent_row = matrix.rows[1]
    assert agent_row.mode is AnswerMode.AGENT
    assert agent_row.estimates[RECALL_5] is None
    recall = agent_row.estimates[RECALL_ALL]
    assert recall is not None
    assert recall.point == 0.5
    steps = agent_row.estimates[STEPS]
    tool_calls = agent_row.estimates[TOOL_CALLS]
    max_steps = agent_row.estimates[MAX_STEPS_SHARE]
    for name, values, estimate in (
        (STEPS, [2.0, 1.0], steps),
        (TOOL_CALLS, [1.0, 0.0], tool_calls),
        (MAX_STEPS_SHARE, [0.0, 1.0], max_steps),
    ):
        assert estimate is not None
        expected = bootstrap_ci(
            values,
            statistics_mean,
            rng=random.Random(f"1:agent:dense:{name}"),
            resamples=50,
        )
        assert expected is not None
        assert (estimate.low, estimate.high) == expected
    assert steps.point == 1.5
    assert tool_calls.point == 0.5
    assert max_steps.point == 0.5
    assert agent_row.estimates[CORRECTNESS].point == 0.5
    assert agent_row.estimates[LATENCY_P50].point == 10.0
    assert agent_row.estimates[LATENCY_P95].point == 20.0
    assert agent_row.estimates[TOKENS].point == 12.0
    # Each of the two chat calls priced 10 prompt tokens at 2/million and 2
    # completion tokens at 10/million; mean cost over mean correctness 0.5.
    assert agent_row.estimates[COST_PER_CORRECT].point == pytest.approx(0.00008)

    agent_cells = matrix_cells(matrix, config="agent:dense")
    assert agent_cells["Recall@5"] == "—"
    assert agent_cells["Recall (all sources)"].startswith("0.500 [")
    assert agent_cells["Steps"].startswith("1.5 [")
    assert agent_cells["Tool calls"].startswith("0.5 [")
    assert agent_cells["Max steps"].startswith("0.500 [")
    pipeline_cells = matrix_cells(matrix, config="dense")
    assert pipeline_cells["Recall (all sources)"] == "—"
    assert pipeline_cells["Steps"] == "—"
    assert pipeline_cells["Tool calls"] == "—"
    assert pipeline_cells["Max steps"] == "—"
    markdown = render_markdown(matrix)
    assert "not a ranked list" in markdown
    assert "query rewrite, decomposition and HyDE" in markdown
    assert "its chunk_search tool makes" in markdown
    html = render_html(matrix)
    assert "Recall (all sources)" in html
    assert "not a ranked list" in html


def test_an_agent_slice_row_keeps_its_recall_and_grader_estimates():
    matrix = build_matrix(
        [priced_pipeline_answer_run(), agent_run_file()],
        seed=1,
        resamples=20,
    )

    slice_table = next(table for table in matrix.slice_tables if table.name == "inference_query")
    agent_row = next(row for row in slice_table.rows if row.config == "agent:dense")
    assert agent_row.mode is AnswerMode.AGENT
    assert agent_row.estimates[RECALL_ALL].point == 0.5
    assert agent_row.estimates[RECALL_5] is None
    assert agent_row.estimates[CORRECTNESS].point == 0.5


def test_an_agent_null_query_counts_for_steps_but_not_recall():
    normal = agent_question(0, recall_over_all=1.0, correctness=1.0, steps=1, tool_calls=0)
    null_query = replace(
        agent_question(
            1,
            recall_over_all=0.0,
            correctness=0.0,
            steps=2,
            tool_calls=1,
            finish_reason="max_steps",
        ),
        slices=("null_query",),
        evidence=(),
        metrics=None,
    )

    matrix = build_matrix(
        [agent_run_file(questions=(normal, null_query))],
        seed=1,
        resamples=20,
    )

    [row] = matrix.rows
    assert row.estimates[RECALL_ALL].point == 1.0
    assert row.estimates[STEPS].point == 1.5
    assert row.estimates[TOOL_CALLS].point == 0.5
    assert row.estimates[MAX_STEPS_SHARE].point == 0.5
    null_slice = next(table for table in matrix.slice_tables if table.name == "null_query")
    assert null_slice.rows[0].estimates[RECALL_ALL] is None
    [attribution] = matrix.attribution_tables
    counts = attribution.rows[0].counts
    assert counts[FailureLabel.GENERATION_ERROR] == 1
    assert counts[FailureLabel.UNATTRIBUTED] == 1


def test_agent_failure_attribution_uses_the_sources_the_agent_saw():
    missing = agent_question(0, recall_over_all=0.0, correctness=0.0, steps=1, tool_calls=1)
    seen = replace(
        agent_question(1, recall_over_all=1.0, correctness=0.0, steps=1, tool_calls=1),
        retrieved=(
            RetrievedRecord(
                chunk_id="chunk-seen",
                document_id="document-seen",
                source_id=EVIDENCE,
                score=0.0,
                scores={},
            ),
        ),
    )

    matrix = build_matrix(
        [agent_run_file(questions=(missing, seen))],
        seed=1,
        resamples=20,
    )

    [attribution] = matrix.attribution_tables
    counts = attribution.rows[0].counts
    assert counts[FailureLabel.RETRIEVAL_MISS] == 1
    assert counts[FailureLabel.GENERATION_ERROR] == 1


def test_a_report_without_an_agent_row_has_no_agent_columns_or_note():
    matrix = build_matrix([answer_run_file("dense", [1.0])], seed=1, resamples=20)

    markdown = render_markdown(matrix)
    header = next(line for line in markdown.splitlines() if line.startswith("| Retrieval Config"))
    assert "Recall (all sources)" not in header
    assert "Steps" not in header
    assert "Tool calls" not in header
    assert "Max steps" not in header
    assert "not a ranked list" not in markdown


def test_the_mixed_agent_matrix_render_is_golden():
    matrix = build_matrix(
        [priced_pipeline_answer_run(), agent_run_file()],
        seed=1,
        resamples=50,
        prices=PRICES,
    )

    assert_golden("agent-matrix-report.md", render_markdown(matrix))
    assert_golden("agent-matrix-report.html", render_html(matrix))


def test_the_leakage_matrix_render_is_golden():
    matrix = build_matrix(
        [
            file_from_questions("dense", [leakage_question(0, True), leakage_question(1, False)]),
            file_from_questions("bm25", [leakage_question(0, False), leakage_question(1, False)]),
        ],
        seed=1,
        resamples=50,
    )

    assert_golden("leakage-matrix-report.md", render_markdown(matrix))
    assert_golden("leakage-matrix-report.html", render_html(matrix))


def chunking_run(config, variant, chunking):
    """Attach a chunking variant and the server's effective config to a run."""
    file = versioned_run(run_file(config), server=running_server(chunking=chunking))
    return replace(file, run=replace(file.run, variant=variant))


def test_two_variants_with_the_same_config_names_group_by_variant():
    files = [
        chunking_run("dense", "tok512", {"chunk_size": 512, "chunk_overlap": 80}),
        chunking_run("dense", "tok128", {"chunk_size": 128, "chunk_overlap": 20}),
        chunking_run("bm25", "tok512", {"chunk_size": 512, "chunk_overlap": 80}),
        chunking_run("bm25", "tok128", {"chunk_size": 128, "chunk_overlap": 20}),
    ]

    matrix = build_matrix(files, seed=1, resamples=20)

    assert [(row.variant, row.config) for row in matrix.rows] == [
        ("tok128", "bm25"),
        ("tok128", "dense"),
        ("tok512", "bm25"),
        ("tok512", "dense"),
    ]
    markdown = render_markdown(matrix)
    header = next(line for line in markdown.splitlines() if line.startswith("| Retrieval Config"))
    assert table_cells(header)[:3] == ["Retrieval Config", "Variant", "Revision"]
    row = next(line for line in markdown.splitlines() if line.startswith("| dense |"))
    assert table_cells(row)[1] == "tok128 (chunk_size=128, chunk_overlap=20)"
    assert "<th>Variant</th>" in render_html(matrix)
    assert '<th class="num">Variant</th>' not in render_html(matrix)


def test_a_single_variant_renders_without_a_variant_column():
    matrix = build_matrix(
        [chunking_run("dense", "tok512", {"chunk_size": 512, "chunk_overlap": 80})],
        seed=1,
        resamples=20,
    )

    markdown = render_markdown(matrix)
    header = next(line for line in markdown.splitlines() if line.startswith("| Retrieval Config"))
    assert table_cells(header)[:2] == ["Retrieval Config", "Revision"]
    assert "Variant" not in markdown


def test_two_variants_with_the_same_chunking_show_their_names():
    same = {"chunk_size": 512, "chunk_overlap": 80}
    matrix = build_matrix(
        [
            chunking_run("dense", "a", same),
            chunking_run("dense", "b", same),
        ],
        seed=1,
        resamples=20,
    )

    markdown = render_markdown(matrix)
    main = markdown.split("\n### ", 1)[0]
    header = next(line for line in main.splitlines() if line.startswith("| Retrieval Config"))
    width = len(table_cells(header))
    assert table_cells(header)[:3] == ["Retrieval Config", "Variant", "Revision"]
    rows = [
        line
        for line in main.splitlines()
        if line.startswith("| dense |") and len(table_cells(line)) == width
    ]
    assert [table_cells(row)[1] for row in rows] == ["a", "b"]
    assert "chunk_size=512" not in main


def test_an_ordinary_run_beside_a_variant_shows_its_known_config():
    ordinary = versioned_run(
        run_file("dense"), server=running_server(chunking={"chunk_size": 1024})
    )
    matrix = build_matrix(
        [ordinary, chunking_run("dense", "tok512", {"chunk_size": 512})],
        seed=1,
        resamples=20,
    )

    markdown = render_markdown(matrix).split("\n### ", 1)[0]
    header = next(line for line in markdown.splitlines() if line.startswith("| Retrieval Config"))
    width = len(table_cells(header))
    rows = [
        line
        for line in markdown.splitlines()
        if line.startswith("| dense |") and len(table_cells(line)) == width
    ]
    assert [table_cells(row)[1] for row in rows] == [
        "chunk_size=1024",
        "tok512 (chunk_size=512)",
    ]


def test_the_slice_tables_carry_the_variant_column_too():
    matrix = build_matrix(
        [
            chunking_run("dense", "tok512", {"chunk_size": 512}),
            chunking_run("dense", "tok128", {"chunk_size": 128}),
        ],
        seed=1,
        resamples=20,
    )

    markdown = render_markdown(matrix)
    slices = markdown.split("### inference_query", 1)[1]
    slice_header = next(
        line for line in slices.splitlines() if line.startswith("| Retrieval Config")
    )
    assert table_cells(slice_header)[1] == "Variant"


def test_a_duplicate_variant_and_config_pair_is_refused_but_a_config_may_repeat():
    duplicate = chunking_run("dense", "tok512", {"chunk_size": 512})
    other_variant = chunking_run("dense", "tok128", {"chunk_size": 128})

    with pytest.raises(ValueError, match="variant 'tok512'.*given more than once"):
        build_matrix([duplicate, duplicate], seed=1, resamples=20)

    matrix = build_matrix([duplicate, other_variant], seed=1, resamples=20)
    assert len(matrix.rows) == 2


def test_a_versioned_row_shows_the_revision_prompt_set_and_chat_model():
    matrix = build_matrix([versioned_run(run_file("dense"))], seed=1, resamples=20)

    lines = render_markdown(matrix).splitlines()
    header = next(line for line in lines if line.startswith("| Retrieval Config"))
    assert header.split(" | ")[1:4] == ["Revision", "Prompt Set Version", "Chat model"]
    row = next(line for line in lines if line.startswith("| dense |"))
    assert table_cells(row)[1:4] == [
        "a1b2c3d",
        VERSION["prompt_set"],
        "gpt-4o-mini",
    ]
    assert matrix.rows[0].server == running_server()
    html = render_html(matrix)
    assert "<th>Revision</th>" in html
    assert "<th>Prompt Set Version</th>" in html
    assert "<th>Chat model</th>" in html
    assert '<th class="num">Revision</th>' not in html


def test_an_older_row_shows_unknown_for_the_three_new_columns():
    matrix = build_matrix([run_file("dense")], seed=1, resamples=20)

    row = next(
        line for line in render_markdown(matrix).splitlines() if line.startswith("| dense |")
    )
    assert table_cells(row)[1:4] == ["unknown", "unknown", "unknown"]
    assert matrix.rows[0].server is None
    assert matrix.rows[0].response_models == {}


def test_a_versioned_row_without_a_chat_role_shows_unknown_for_the_chat_model():
    server = running_server(models={"embedding": {"model": "text-embedding-3-small"}})
    matrix = build_matrix([versioned_run(run_file("dense"), server=server)], seed=1, resamples=20)

    row = next(
        line for line in render_markdown(matrix).splitlines() if line.startswith("| dense |")
    )
    assert table_cells(row)[1:4] == ["a1b2c3d", VERSION["prompt_set"], "unknown"]


def test_a_banner_names_every_way_the_runs_differ():
    other = running_server(
        revision="e4f5a6b",
        prompt_set="22222222",
        prompts={"answer": "9f8e7d6c", "rewrite": "5e6f7a8b"},
        models={
            "chat": {"model": "gpt-4o", "protocol": "openai_completions"},
            "embedding": {"model": "text-embedding-3-small"},
        },
    )
    matrix = build_matrix(
        [
            versioned_run(
                run_file("dense"),
                response_models={"chat": ("gpt-4o-mini-2024-07-18",)},
            ),
            versioned_run(
                run_file("bm25"),
                server=other,
                response_models={"chat": ("gpt-4o",)},
            ),
        ],
        seed=1,
        resamples=20,
    )

    markdown = render_markdown(matrix)
    assert "Runs differ; comparing them is still allowed." in markdown
    assert "Revision: a1b2c3d (dense), e4f5a6b (bm25)." in markdown
    assert f"Prompt Set Version: {VERSION['prompt_set']} (dense), 22222222 (bm25)." in markdown
    assert "Prompts: answer 1a2b3c4d (dense), 9f8e7d6c (bm25)." in markdown
    assert "Models: chat gpt-4o-mini (dense), gpt-4o (bm25)." in markdown
    assert "Response models: chat gpt-4o-mini-2024-07-18 (dense), gpt-4o (bm25)." in markdown
    assert 'class="banner"' in render_html(matrix)


def test_a_banner_appears_when_an_older_run_is_mixed_with_a_versioned_one():
    matrix = build_matrix(
        [run_file("dense"), versioned_run(run_file("bm25"))],
        seed=1,
        resamples=20,
    )

    markdown = render_markdown(matrix)
    assert "Revision: unknown (dense), a1b2c3d (bm25)." in markdown
    assert f"Prompt Set Version: unknown (dense), {VERSION['prompt_set']} (bm25)." in markdown
    assert "Models: chat unknown (dense), gpt-4o-mini (bm25);" in markdown
    assert "embedding unknown (dense), text-embedding-3-small (bm25)." in markdown


def test_no_banner_appears_when_every_run_matches():
    matrix = build_matrix(
        [
            versioned_run(
                run_file("dense"),
                response_models={"chat": ("gpt-4o-mini-2024-07-18",)},
            ),
            versioned_run(
                run_file("bm25"),
                response_models={"chat": ("gpt-4o-mini-2024-07-18",)},
            ),
        ],
        seed=1,
        resamples=20,
    )

    markdown = render_markdown(matrix)
    assert "Runs differ" not in markdown
    assert 'class="banner"' not in render_html(matrix)


def test_a_retrieval_row_with_no_chat_calls_does_not_make_a_response_model_banner():
    server = running_server()
    retrieval = versioned_run(run_file("dense"), server=server)
    answer = versioned_run(
        answer_run_file("bm25", [1.0]),
        server=server,
        response_models={"chat": ("gpt-4o-mini-2024-07-18",)},
    )

    markdown = render_markdown(build_matrix([retrieval, answer], seed=1, resamples=20))

    assert "Runs differ" not in markdown
    assert "Response models" not in markdown


def test_two_answer_rows_with_different_response_models_show_the_banner():
    server = running_server()
    first = versioned_run(
        answer_run_file("dense", [1.0]),
        server=server,
        response_models={"chat": ("gpt-4o-mini-2024-07-18",)},
    )
    second = versioned_run(
        answer_run_file("bm25", [1.0]),
        server=server,
        response_models={"chat": ("gpt-4o",)},
    )

    markdown = render_markdown(build_matrix([first, second], seed=1, resamples=20))

    assert "Response models: chat gpt-4o-mini-2024-07-18 (dense), gpt-4o (bm25)." in markdown


def test_an_invalid_run_makes_the_report_raise_with_its_reason():
    run = versioned_run(
        run_file("dense"),
        invalid_reason="server changed mid-run: revision a1b2c3d -> e4f5a6b",
    )

    with pytest.raises(
        ValueError,
        match=r"dense.*invalid: server changed mid-run: revision a1b2c3d -> e4f5a6b",
    ):
        build_matrix([run], seed=1, resamples=20)


def test_the_server_mismatch_matrix_render_is_golden():
    other = running_server(
        revision="e4f5a6b",
        prompt_set="22222222",
        prompts={"answer": "9f8e7d6c", "rewrite": "5e6f7a8b"},
        models={
            "chat": {"model": "gpt-4o", "protocol": "openai_completions"},
            "embedding": {"model": "text-embedding-3-small"},
        },
    )
    matrix = build_matrix(
        [
            versioned_run(
                run_file("dense"),
                response_models={"chat": ("gpt-4o-mini-2024-07-18",)},
            ),
            versioned_run(
                run_file("bm25"),
                server=other,
                response_models={"chat": ("gpt-4o",)},
            ),
        ],
        seed=1,
        resamples=50,
    )

    assert_golden("server-matrix-report.md", render_markdown(matrix))
    assert_golden("server-matrix-report.html", render_html(matrix))


def test_one_column_per_grader_in_registry_order_then_sorted_unknown_names():
    full = multi_grader_answer_run_file(
        "dense",
        {
            "correctness": [1.0, 0.0],
            "zeta": [0.5, 0.5],
            "alpha": [0.0, 1.0],
        },
        run_id="multi-full",
    )
    partial = multi_grader_answer_run_file(
        "bm25", {"correctness": [1.0, 1.0]}, run_id="multi-partial"
    )

    matrix = build_matrix([full, partial], seed=1, resamples=20)

    assert matrix.graders == ("correctness", "alpha", "zeta")
    lines = render_markdown(matrix).splitlines()
    header = next(line for line in lines if line.startswith("| Retrieval Config"))
    assert header.split(" | ")[8:11] == ["Correctness", "alpha", "zeta"]
    full_cells = next(line for line in lines if line.startswith("| dense |")).split(" | ")
    partial_cells = next(line for line in lines if line.startswith("| bm25 |")).split(" | ")
    assert "0.500 [" in full_cells[9]
    assert "0.500 [" in full_cells[10]
    assert partial_cells[9] == "—"
    assert partial_cells[10] == "—"
    assert matrix.rows[0].grader_outcomes == {
        "correctness": GradeOutcomes(scores=(1.0, 0.0), grader_error=0, not_applicable=0),
        "alpha": GradeOutcomes(scores=(0.0, 1.0), grader_error=0, not_applicable=0),
        "zeta": GradeOutcomes(scores=(0.5, 0.5), grader_error=0, not_applicable=0),
    }
    assert matrix.rows[1].grader_outcomes == {
        "correctness": GradeOutcomes(scores=(1.0, 1.0), grader_error=0, not_applicable=0)
    }
    assert matrix.rows[1].graders == frozenset({"correctness"})


PRICE_CHAT = "chat-x"
PRICES = PriceTable(
    currency="USD",
    models={PRICE_CHAT: ModelPrice(input_per_million=2.0, output_per_million=10.0)},
)


def cost_question(index, score, prompt, completion, *, model=PRICE_CHAT):
    """Build one scored answer priced by its generate step and its usage."""
    trace = (
        TraceStep(
            step="generate",
            technique=None,
            duration_ms=5,
            model=model,
            candidates=None,
        ),
    )
    return replace(
        answer_question(index, score),
        usage=Usage(
            prompt_tokens=prompt,
            completion_tokens=completion,
            total_tokens=prompt + completion,
        ),
        trace=trace,
    )


def question_without_generate_step(index, score, prompt, completion):
    """Build one scored answer whose trace has no generate step."""
    return replace(
        answer_question(index, score),
        usage=Usage(
            prompt_tokens=prompt,
            completion_tokens=completion,
            total_tokens=prompt + completion,
        ),
        trace=(
            TraceStep(
                step="embed_query",
                technique="dense",
                duration_ms=4,
                model="embed-x",
                candidates=None,
            ),
        ),
    )


def cost_ratio(pairs):
    """Return a resample's mean cost divided by its mean correctness score."""
    share = mean([score for _, score in pairs])
    if share == 0:
        return math.inf
    return mean([cost for cost, _ in pairs]) / share


def cost_number(value):
    """Format one cost bound for the cell assertion."""
    if math.isinf(value):
        return "∞"
    return f"{value:#.4g}".removesuffix(".")


def matrix_cells(matrix, config="dense"):
    """Return one row's header labels and cells from the Markdown matrix."""
    lines = render_markdown(matrix).splitlines()
    header = next(line for line in lines if line.startswith("| Retrieval Config"))
    row = next(line for line in lines if line.startswith(f"| {config} |"))
    return dict(zip(table_cells(header), table_cells(row), strict=True))


def test_tokens_are_the_mean_total_tokens_with_a_seeded_interval():
    questions = [
        cost_question(0, 1.0, 10, 0),
        cost_question(1, 1.0, 15, 5),
        cost_question(2, 0.0, 20, 10),
    ]
    run = file_from_questions("dense", questions, kind=RunKind.ANSWER)

    matrix = build_matrix([run], seed=1, resamples=200, prices=PRICES)

    [row] = matrix.rows
    estimate = row.estimates[TOKENS]
    assert estimate is not None
    assert estimate.point == pytest.approx(20.0)
    assert (estimate.low, estimate.high) == bootstrap_ci(
        [10.0, 20.0, 30.0],
        statistics_mean,
        rng=random.Random("1:dense:tokens"),
        resamples=200,
    )
    cells = matrix_cells(matrix)
    assert cells["Tokens"] == f"20.0 [{estimate.low:.1f}, {estimate.high:.1f}]"


def test_a_retrieval_row_shows_dashes_for_tokens_and_cost():
    matrix = build_matrix([run_file("dense")], seed=1, resamples=20)

    cells = matrix_cells(matrix)

    assert cells["Tokens"] == "—"
    assert cells["Cost per Correct Answer"] == "—"


def test_cost_per_correct_answer_is_the_mean_cost_over_the_correct_share():
    questions = [
        cost_question(0, 1.0, 1_000_000, 0),
        cost_question(1, 0.0, 0, 100_000),
        cost_question(2, 1.0, 500_000, 50_000),
    ]
    run = file_from_questions("dense", questions, kind=RunKind.ANSWER)

    matrix = build_matrix([run], seed=1, resamples=200, prices=PRICES)

    [row] = matrix.rows
    estimate = row.estimates[COST_PER_CORRECT]
    assert estimate is not None
    assert estimate.point == pytest.approx(2.25)
    expected = bootstrap_ci(
        [(2.0, 1.0), (1.0, 0.0), (1.5, 1.0)],
        cost_ratio,
        rng=random.Random("1:dense:cost_per_correct"),
        resamples=200,
    )
    assert expected is not None
    assert (estimate.low, estimate.high) == expected
    cells = matrix_cells(matrix)
    assert cells["Cost per Correct Answer (USD)"] == (
        f"2.250 [{cost_number(expected[0])}, {cost_number(expected[1])}]"
    )


def test_cost_per_correct_answer_is_infinite_when_no_answer_is_correct():
    questions = [
        cost_question(0, 0.0, 1_000_000, 0),
        cost_question(1, 0.0, 0, 100_000),
    ]
    run = file_from_questions("dense", questions, kind=RunKind.ANSWER)

    matrix = build_matrix([run], seed=1, resamples=200, prices=PRICES)

    estimate = matrix.rows[0].estimates[COST_PER_CORRECT]
    assert estimate is not None
    assert estimate.point == math.inf
    assert matrix_cells(matrix)["Cost per Correct Answer (USD)"] == "∞"


def test_the_cost_interval_is_reproducible():
    questions = [
        cost_question(0, 1.0, 1_000_000, 0),
        cost_question(1, 0.0, 0, 100_000),
        cost_question(2, 1.0, 500_000, 50_000),
    ]
    runs = [file_from_questions("dense", questions, kind=RunKind.ANSWER)]

    first = build_matrix(runs, seed=3, resamples=100, prices=PRICES)
    second = build_matrix(runs, seed=3, resamples=100, prices=PRICES)

    assert first.rows[0].estimates[COST_PER_CORRECT] == (second.rows[0].estimates[COST_PER_CORRECT])
    assert render_markdown(first) == render_markdown(second)


def test_grader_error_and_not_applicable_correctness_are_left_out_of_the_pairs():
    questions = [
        cost_question(0, 1.0, 1_000_000, 0),
        cost_question(1, 0.0, 0, 100_000),
        cost_question(2, None, 9_000_000, 0),
        cost_question(3, NA, 9_000_000, 0),
    ]
    run = file_from_questions("dense", questions, kind=RunKind.ANSWER)

    estimate = (
        build_matrix([run], seed=1, resamples=50, prices=PRICES).rows[0].estimates[COST_PER_CORRECT]
    )

    assert estimate is not None
    assert estimate.point == pytest.approx(3.0)


def test_a_report_without_a_price_table_says_so_and_shows_a_dash():
    run = file_from_questions("dense", [cost_question(0, 1.0, 10, 2)], kind=RunKind.ANSWER)

    matrix = build_matrix([run], seed=1, resamples=50)
    markdown = render_markdown(matrix)

    assert matrix_cells(matrix)["Cost per Correct Answer"] == "—"
    assert "No price table" in markdown


def test_the_note_names_unpriced_models_and_answers_without_a_generate_step():
    questions = [
        cost_question(0, 1.0, 10, 2, model="unpriced-chat"),
        question_without_generate_step(1, 1.0, 10, 2),
    ]
    run = file_from_questions("dense", questions, kind=RunKind.ANSWER)

    matrix = build_matrix([run], seed=1, resamples=50, prices=PRICES)
    markdown = render_markdown(matrix)

    assert matrix_cells(matrix)["Cost per Correct Answer (USD)"] == "—"
    assert "unpriced-chat" in markdown
    assert "1 answer has no generate step" in markdown


def test_an_agent_report_without_a_price_table_names_its_agent_step():
    markdown = render_markdown(build_matrix([agent_run_file()], seed=1, resamples=10))

    assert "an Agent Answer names in its agent_step" in markdown


def test_the_cost_column_names_the_currency_and_says_what_it_covers():
    run = file_from_questions("dense", [cost_question(0, 1.0, 10, 2)], kind=RunKind.ANSWER)

    markdown = render_markdown(build_matrix([run], seed=1, resamples=50, prices=PRICES))

    assert "Cost per Correct Answer (USD)" in markdown
    assert "Cost covers every chat call the answer made" in markdown
    assert "query rewrite, decomposition and HyDE" in markdown
    assert "Embedding, rerank and the judge are not included" in markdown


@pytest.mark.parametrize("mode", [ModelMode.LIVE, ModelMode.PASSTHROUGH])
def test_latency_is_shown_for_a_live_or_passthrough_run(mode):
    matrix = build_matrix([run_file("dense", model_mode=mode)], seed=1, resamples=20)

    cells = matrix_cells(matrix)

    assert cells["Latency p50 (ms)"].endswith("]")
    assert cells["Latency p95 (ms)"].endswith("]")
    assert "Latency is reported only" not in render_markdown(matrix)


@pytest.mark.parametrize(
    ("mode", "cell"),
    [
        (ModelMode.RECORD, "replayed"),
        (ModelMode.REPLAY, "replayed"),
        (ModelMode.UNKNOWN, "unknown"),
    ],
)
def test_latency_is_gated_for_a_recorded_replayed_or_unknown_run(mode, cell):
    matrix = build_matrix([run_file("dense", model_mode=mode)], seed=1, resamples=20)

    cells = matrix_cells(matrix)

    assert cells["Latency p50 (ms)"] == cell
    assert cells["Latency p95 (ms)"] == cell
    assert "Latency is reported only for live and passthrough runs" in render_markdown(matrix)


GOLDEN = Path(__file__).parent / "golden"
"""Committed renders of the baselines report; a diff in them is a report change."""

UPDATE_GOLDEN = "TRELIS_EVAL_UPDATE_GOLDEN"
"""Set to 1 to rewrite the golden renders from the current report code."""


def assert_golden(name: str, rendered: str) -> None:
    """Compare a render with its committed golden file, or rewrite it on request."""
    path = GOLDEN / name
    if os.environ.get(UPDATE_GOLDEN) == "1":
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(rendered, encoding="utf-8")
        return
    assert path.exists(), f"{path} is missing; run `{UPDATE_GOLDEN}=1 make eval-test` to create it"
    assert rendered == path.read_text(encoding="utf-8"), (
        f"the report render differs from {path}; if the change is intended, run "
        f"`{UPDATE_GOLDEN}=1 make eval-test` and commit the updated golden file"
    )


def test_the_committed_version_1_baselines_still_render():
    baselines = sorted((Path(__file__).parent.parent / "baselines").glob("*.jsonl"))
    assert baselines

    matrix = build_matrix(
        [load_ablation_run(path) for path in baselines],
        seed=1,
        resamples=50,
        prices=load_prices(DEFAULT_PRICES),
    )

    assert_golden("baselines-report.md", render_markdown(matrix))
    assert_golden("baselines-report.html", render_html(matrix))
    assert all(row.kind is RunKind.RETRIEVAL for row in matrix.rows)
    assert matrix.graders == ()
    assert all(row.graders == frozenset() for row in matrix.rows)
    assert all(row.estimates.get(CORRECTNESS) is None for row in matrix.rows)
    markdown = render_markdown(matrix)
    assert "Correctness" not in markdown
    start = markdown.index("| Retrieval Config")
    end = markdown.index("\n\n## Runs")
    section = markdown[start:end]
    assert "Latency is reported only for live and passthrough runs" in section
    assert [table.name for table in matrix.slice_tables] == [
        "comparison_query",
        "inference_query",
        "null_query",
        "temporal_query",
        "hops-0",
        "hops-2",
        "hops-3",
        "hops-4",
    ]
    null_query = next(table for table in matrix.slice_tables if table.name == "null_query")
    assert null_query.questions == 59
    assert all(row.questions == 59 and row.scored == 0 for row in null_query.rows)
    assert "## Slices" in markdown
    assert "### comparison_query" in markdown
    assert "No answer Ablation Run" in markdown.split("## Failure Attribution", 1)[1]
    assert "<table>" in render_html(matrix)


def calibration_label_file(run, labels):
    """Build a label file for a hand-built answer run."""
    return LabelFile(
        run=LabelRunRef(
            path="eval/runs/answer-1/dense.jsonl",
            sha256=run.sha256,
            run_id=run.run_id,
            config=run.run.config.name,
            judge_model=run.run.judge_model,
        ),
        golden_set=LabelGoldenSetRef(path=GOLDEN_PATH, sha256=SHA256),
        sample=LabelSample(size=6, seed=1),
        graders=("correctness", "faithfulness"),
        labeller="tester",
        created_at="2026-01-01T00:00:00+00:00",
        labels={
            question_id: LabelEntry(
                id=question_id,
                labels=values,
                labelled_at="2026-01-01T00:00:00+00:00",
            )
            for question_id, values in labels.items()
        },
    )


def written_calibration_label_file(tmp_path, run, labels, name="labels.jsonl"):
    """Write a label file and load it, so the report can seed from its digest."""
    path = tmp_path / name
    write_label_file(path, calibration_label_file(run, labels))
    return load_label_file(path)


def calibration_answer_run():
    """Build the answer run whose mixed Grades the calibration golden covers."""
    return replace(
        multi_grader_answer_run_file(
            "dense",
            {
                "correctness": [1.0, 0.0, 1.0, None, 0.5],
                "faithfulness": [1.0, 1.0, 1.0, 1.0, 1.0],
            },
            run_id="answer-1",
        ),
        sha256=SHA256,
    )


def test_report_with_labels_adds_a_judge_calibration_section(tmp_path):
    run = calibration_answer_run()
    label_file = written_calibration_label_file(
        tmp_path,
        run,
        {
            "a0": {"correctness": True, "faithfulness": True},
            "a1": {"correctness": False, "faithfulness": True},
            "a2": {"correctness": True, "faithfulness": True},
            "a3": {"correctness": True, "faithfulness": True},
            "a4": {"faithfulness": True},
            "missing": {"correctness": True, "faithfulness": True},
        },
    )

    matrix = build_matrix([run], seed=1, resamples=50, labels=[label_file])

    assert_golden("calibration-report.md", render_markdown(matrix))
    assert_golden("calibration-report.html", render_html(matrix))
    [table] = matrix.calibration_tables
    assert table.run_id == "answer-1"
    assert table.config == "dense"
    assert table.judge_model == "judge-model"
    rows = {row.grader: row for row in table.rows}
    assert rows["correctness"].n == 3
    assert rows["correctness"].agreement == 1.0
    assert rows["correctness"].kappa == 1.0
    assert rows["correctness"].skipped == 1
    assert rows["correctness"].excluded == 2
    assert rows["faithfulness"].n == 5
    assert rows["faithfulness"].agreement == 1.0
    assert rows["faithfulness"].kappa is None
    assert rows["faithfulness"].skipped == 0
    assert rows["faithfulness"].excluded == 1
    markdown = render_markdown(matrix)
    assert "## Judge calibration" in markdown
    assert "### answer-1 · dense" in markdown
    assert "Judge model: `judge-model`" in markdown
    assert "| Skipped |" in markdown
    assert "Cohen's kappa is —" in markdown


def test_report_with_two_label_files_has_one_calibration_table_each(tmp_path):
    first_run = calibration_answer_run()
    second_run = replace(
        multi_grader_answer_run_file(
            "bm25",
            {
                "correctness": [1.0, 0.0, 1.0, None, 0.5],
                "faithfulness": [1.0, 1.0, 1.0, 1.0, 1.0],
            },
            run_id="answer-2",
        ),
        sha256="f" * 64,
    )
    labels = {
        "a0": {"correctness": True, "faithfulness": True},
        "a1": {"correctness": False, "faithfulness": True},
    }

    matrix = build_matrix(
        [first_run, second_run],
        seed=1,
        resamples=10,
        labels=[
            written_calibration_label_file(tmp_path, first_run, labels, "labels-1.jsonl"),
            written_calibration_label_file(tmp_path, second_run, labels, "labels-2.jsonl"),
        ],
    )

    assert [table.config for table in matrix.calibration_tables] == ["dense", "bm25"]
    markdown = render_markdown(matrix)
    assert markdown.count("## Judge calibration") == 1
    assert "### answer-1 · dense" in markdown
    assert "### answer-2 · bm25" in markdown


def test_a_label_file_without_its_results_file_is_an_error():
    run = calibration_answer_run()
    label_file = calibration_label_file(run, {})
    other = replace(label_file, run=replace(label_file.run, run_id="other-run"))

    with pytest.raises(ValueError, match="does not match any results file"):
        build_matrix([run], seed=1, resamples=10, labels=[other])


def test_a_label_file_for_a_changed_results_file_is_an_error():
    run = calibration_answer_run()
    label_file = calibration_label_file(run, {})
    other = replace(label_file, run=replace(label_file.run, sha256="e" * 64))

    with pytest.raises(ValueError, match="different results file") as caught:
        build_matrix([run], seed=1, resamples=10, labels=[other])

    assert "e" * 64 in str(caught.value)
    assert SHA256 in str(caught.value)


def test_a_label_file_needs_an_answer_run():
    run = replace(run_file("dense"), sha256=SHA256)
    label_file = calibration_label_file(run, {})

    with pytest.raises(ValueError, match="needs an answer Ablation Run"):
        build_matrix([run], seed=1, resamples=10, labels=[label_file])


def test_without_labels_the_report_has_no_judge_calibration_section():
    matrix = build_matrix([calibration_answer_run()], seed=1, resamples=10)

    assert matrix.calibration_tables == ()
    assert "Judge calibration" not in render_markdown(matrix)
    assert "Judge calibration" not in render_html(matrix)


def calibration_entry(
    grader,
    major,
    fingerprint,
    agreement,
    *,
    model="qwen3.8-flash",
    n=60,
    inferred=False,
    recorded_at="2026-01-01T00:00:00+00:00",
    labels_sha256="a" * 64,
):
    """Build one stored calibration entry for the Judges table."""
    return CalibrationEntry(
        grader=grader,
        major=major,
        fingerprint=fingerprint,
        model=model,
        n=n,
        agreement=agreement,
        agreement_ci=(max(0.0, agreement - 0.05), min(1.0, agreement + 0.05)),
        accuracy=agreement,
        accuracy_ci=(max(0.0, agreement - 0.05), min(1.0, agreement + 0.05)),
        kappa=0.5,
        kappa_ci=(0.4, 0.6),
        labels=CalibrationRef(path="eval/labels/labels.jsonl", sha256=labels_sha256),
        run=CalibrationRef(path="eval/runs/run.jsonl", sha256="b" * 64),
        inferred=inferred,
        recorded_at=recorded_at,
    )


def judge_run(fingerprints, versions, judge_model="qwen3.8-flash"):
    """Build the calibration answer run with fingerprints and versions set."""
    run = calibration_answer_run()
    return replace(
        run,
        run=replace(
            run.run,
            judge_model=judge_model,
            grader_versions=versions,
            grader_fingerprints=fingerprints,
        ),
    )


def judge_table_rows(markdown):
    """Parse the Judges table's body rows into their cells."""
    lines = markdown.splitlines()
    start = lines.index("## Judges")
    rows = []
    for line in lines[start + 1 :]:
        if not line.startswith("|"):
            if rows:
                break
            continue
        cells = [cell.strip() for cell in line.strip().strip("|").split("|")]
        if cells[0] in ("Grader", "---"):
            continue
        rows.append(cells)
    return rows


def test_the_judges_table_marks_a_calibrated_and_an_uncalibrated_fingerprint():
    specs = default_judge_specs()
    run = judge_run(
        {
            "correctness": specs["correctness"].fingerprint,
            "faithfulness": specs["faithfulness"].fingerprint,
        },
        {"correctness": 1, "faithfulness": 2},
    )

    matrix = build_matrix(
        [run],
        seed=1,
        resamples=10,
        calibration=[calibration_entry("correctness", 1, specs["correctness"].fingerprint, 0.9)],
    )

    rows = {(row.grader, row.major): row for row in matrix.judge_rows}
    assert rows[("correctness", 1)].flag is None
    assert rows[("correctness", 1)].agreement == 0.9
    assert rows[("correctness", 1)].kappa == 0.5
    assert rows[("faithfulness", 2)].flag == "uncalibrated"
    assert rows[("faithfulness", 2)].agreement is None
    markdown = render_markdown(matrix)
    assert "## Judges" in markdown
    parsed = judge_table_rows(markdown)
    assert parsed[0][0] == "Correctness"
    assert parsed[0][5] == "0.500 [0.400, 0.600]"
    assert parsed[0][6] == "—"
    assert parsed[1][0] == "Faithfulness"
    assert parsed[1][6] == "uncalibrated"
    assert "<h2>Judges</h2>" in render_html(matrix)


def test_the_judges_table_marks_an_inferred_fingerprint_from_an_older_run():
    specs = default_judge_specs()
    run = judge_run({}, {"correctness": 1, "faithfulness": 2})

    matrix = build_matrix(
        [run],
        seed=1,
        resamples=10,
        calibration=[
            calibration_entry(
                "correctness", 1, specs["correctness"].fingerprint, 0.9, inferred=True
            )
        ],
    )

    row = next(row for row in matrix.judge_rows if row.grader == "correctness")
    assert row.fingerprint == specs["correctness"].fingerprint
    assert row.inferred is True
    assert row.flag is None
    parsed = judge_table_rows(render_markdown(matrix))
    assert parsed[0][2] == f"{specs['correctness'].fingerprint} (inferred)"


def test_the_judges_table_shows_an_unknown_fingerprint_for_an_unattributable_run():
    matrix = build_matrix([calibration_answer_run()], seed=1, resamples=10)

    rows = {row.grader: row for row in matrix.judge_rows}
    assert rows["correctness"].fingerprint is None
    assert rows["correctness"].inferred is False
    assert rows["correctness"].flag == "uncalibrated"
    parsed = judge_table_rows(render_markdown(matrix))
    assert parsed[0][2] == "unknown"
    assert parsed[0][6] == "uncalibrated"


def test_a_judges_agreement_below_the_previous_major_by_more_than_the_tolerance_regresses():
    specs = default_judge_specs()
    run = judge_run({"correctness": "abc123abc123"}, {"correctness": 2})
    calibration = [
        calibration_entry("correctness", 1, specs["correctness"].fingerprint, 0.9),
        calibration_entry("correctness", 2, "abc123abc123", 0.8),
    ]

    matrix = build_matrix([run], seed=1, resamples=10, calibration=calibration)
    tolerant = build_matrix(
        [run], seed=1, resamples=10, calibration=calibration, calibration_tolerance=0.2
    )

    row = next(row for row in matrix.judge_rows if row.grader == "correctness")
    tolerated = next(row for row in tolerant.judge_rows if row.grader == "correctness")
    assert row.flag == "regressed"
    assert tolerated.flag is None
    assert judge_table_rows(render_markdown(matrix))[0][6] == "regressed"


def test_a_regression_compares_with_the_highest_calibrated_major_below():
    run = judge_run({"correctness": "abc123abc123"}, {"correctness": 3})
    calibration = [
        calibration_entry("correctness", 1, "111111111111", 0.9),
        calibration_entry("correctness", 3, "abc123abc123", 0.8),
    ]

    matrix = build_matrix([run], seed=1, resamples=10, calibration=calibration)

    row = next(row for row in matrix.judge_rows if row.grader == "correctness")
    assert row.flag == "regressed"


def test_a_regression_compares_with_the_latest_entry_of_the_highest_previous_major():
    run = judge_run({"correctness": "abc123abc123"}, {"correctness": 2})
    calibration = [
        calibration_entry(
            "correctness",
            1,
            "111111111111",
            0.9,
            recorded_at="2026-01-01T00:00:00+00:00",
        ),
        calibration_entry(
            "correctness",
            1,
            "111111111111",
            0.81,
            recorded_at="2026-02-01T00:00:00+00:00",
            labels_sha256="b" * 64,
        ),
        calibration_entry("correctness", 2, "abc123abc123", 0.8),
    ]

    matrix = build_matrix([run], seed=1, resamples=10, calibration=calibration)

    row = next(row for row in matrix.judge_rows if row.grader == "correctness")
    assert row.flag is None


@pytest.mark.parametrize("tolerance", [-0.1, "loose"])
def test_build_matrix_rejects_a_bad_calibration_tolerance(tolerance):
    with pytest.raises(ValueError, match="calibration tolerance"):
        build_matrix(
            [calibration_answer_run()],
            seed=1,
            resamples=10,
            calibration_tolerance=tolerance,
        )


def test_the_report_flags_an_unpinned_model_instead_of_failing(monkeypatch):
    specs = dict(default_judge_specs())
    specs["correctness"] = replace(specs["correctness"], model="gpt-4o", model_pinned=False)
    monkeypatch.setattr("trelis_eval.report.report_judge_specs", lambda: specs)
    run = judge_run({"correctness": specs["correctness"].fingerprint}, {"correctness": 1})

    matrix = build_matrix([run], seed=1, resamples=10)

    row = next(row for row in matrix.judge_rows if row.grader == "correctness")
    assert row.model_pinned is False
    assert row.flag == "model not pinned"
    assert judge_table_rows(render_markdown(matrix))[0][6] == "model not pinned"


class FixedSampler(random.Random):
    """A Random that returns prepared resamples instead of drawing them."""

    def __init__(self, samples):
        super().__init__(0)
        self.samples = list(samples)

    def choices(self, population, *, k):
        assert k == len(population)
        return self.samples.pop(0)


def test_bootstrap_ci_is_reproducible_and_holds_the_sample_mean():
    values = [float(value) for value in range(1, 11)]

    first = bootstrap_ci(values, statistics_mean, rng=random.Random(4), resamples=1000)
    second = bootstrap_ci(values, statistics_mean, rng=random.Random(4), resamples=1000)

    assert first == second
    assert first is not None
    low, high = first
    assert low < high
    assert low <= statistics_mean(values) <= high


def test_bootstrap_ci_changes_with_the_seed():
    values = VARIED_VALUES

    first = bootstrap_ci(values, statistics_mean, rng=random.Random(1), resamples=1000)
    second = bootstrap_ci(values, statistics_mean, rng=random.Random(2), resamples=1000)

    assert first != second


def test_bootstrap_ci_is_none_without_values_and_the_value_itself_for_constants():
    assert bootstrap_ci([], statistics_mean, rng=random.Random(0), resamples=100) is None
    assert bootstrap_ci(
        [0.25, 0.25, 0.25], statistics_mean, rng=random.Random(0), resamples=100
    ) == (0.25, 0.25)


def test_bootstrap_ci_takes_the_nearest_rank_bounds():
    # Four resamples: ranks ceil(0.025 * 4) = 1 and ceil(0.975 * 4) = 4.
    rng = FixedSampler([[40.0, 40.0], [10.0, 10.0], [30.0, 30.0], [20.0, 20.0]])

    assert bootstrap_ci([0.0, 1.0], lambda values: values[0], rng=rng, resamples=4) == (
        10.0,
        40.0,
    )
    assert rng.samples == []

    # Forty resamples: the upper bound is rank ceil(0.975 * 40) = 39, not 40.
    rng = FixedSampler([[float(value)] * 2 for value in range(40, 0, -1)])

    assert bootstrap_ci([0.0, 1.0], lambda values: values[0], rng=rng, resamples=40) == (
        1.0,
        39.0,
    )


def test_bootstrap_ci_drops_invalid_resamples_before_taking_bounds():
    rng = FixedSampler(
        [
            [0.0, 0.0, 0.0],
            [1.0, 1.0, 1.0],
            [0.0, 0.0, 0.0],
            [2.0, 2.0, 2.0],
        ]
    )

    interval = bootstrap_ci(
        [0.0, 1.0, 2.0],
        lambda sample: sample[0],
        rng=rng,
        resamples=4,
        drop=lambda value: value == 0.0,
    )

    assert interval == (1.0, 2.0)

    rng = FixedSampler([[0.0, 0.0, 0.0]] * 4)
    assert (
        bootstrap_ci(
            [0.0, 1.0, 2.0],
            lambda sample: sample[0],
            rng=rng,
            resamples=4,
            drop=lambda value: value == 0.0,
        )
        is None
    )


def test_bootstrap_ci_rejects_a_resample_count_below_one():
    with pytest.raises(ValueError, match="resamples"):
        bootstrap_ci([1.0, 2.0], statistics_mean, rng=random.Random(0), resamples=0)


@pytest.mark.parametrize("confidence", [0.0, 1.0, -0.5, 1.5])
def test_bootstrap_ci_rejects_a_confidence_outside_zero_and_one(confidence):
    with pytest.raises(ValueError, match="confidence"):
        bootstrap_ci(
            [1.0, 2.0],
            statistics_mean,
            rng=random.Random(0),
            resamples=10,
            confidence=confidence,
        )


def test_a_lower_confidence_level_gives_a_narrower_interval():
    values = [float(value) for value in range(1, 11)]
    narrower = bootstrap_ci(
        values, statistics_mean, rng=random.Random(5), resamples=2000, confidence=0.8
    )
    wider = bootstrap_ci(
        values, statistics_mean, rng=random.Random(5), resamples=2000, confidence=0.95
    )

    assert narrower is not None
    assert wider is not None
    assert narrower[1] - narrower[0] < wider[1] - wider[0]


def test_matrix_point_estimates_are_the_summary_means_and_every_metric_has_an_interval():
    run = run_file("dense")

    matrix = build_matrix([run], seed=3, resamples=200)

    assert matrix.golden_set == run.golden_set
    assert matrix.top_k == 10
    assert matrix.seed == 3
    assert matrix.resamples == 200
    assert matrix.confidence == 0.95
    [row] = matrix.rows
    assert row.config == "dense"
    assert row.run_id == "run-1"
    assert row.harness_version == "0.1.0"
    assert row.concurrency == 1
    assert (row.scored, row.skipped, row.error) == (3, 0, 0)
    summary = run.run.summary
    recorded = (
        summary.recall_at_5,
        summary.recall_at_10,
        summary.mrr,
        summary.ndcg_at_10,
    )
    for name, point in zip(METRIC_NAMES, recorded, strict=True):
        estimate = row.estimates[name]
        assert estimate is not None
        assert estimate.point == point
        assert estimate.low <= estimate.high
    latency = row.estimates[LATENCY_P50]
    assert latency is not None
    assert latency.point == summary.latency_p50
    latency = row.estimates[LATENCY_P95]
    assert latency is not None
    assert latency.point == summary.latency_p95


def test_matrix_shows_n_a_for_every_metric_when_nothing_was_scored():
    run = run_file("dense", (), (), skipped=2)

    matrix = build_matrix([run], seed=1, resamples=50)

    [row] = matrix.rows
    assert (row.scored, row.skipped, row.error) == (0, 2, 0)
    assert all(estimate is None for estimate in row.estimates.values())
    assert row.estimates[LATENCY_P50] is None
    assert row.estimates[LATENCY_P95] is None
    markdown = render_markdown(matrix)
    assert "| n/a |" in markdown
    assert "0.000" not in markdown
    page = render_html(matrix)
    assert '<td class="num">n/a</td>' in page
    assert "0.000" not in page


def test_matrix_rejects_results_from_different_golden_sets():
    first = run_file("dense")
    second = run_file("bm25", golden_sha256="c" * 64)

    with pytest.raises(ValueError, match="Golden Set"):
        build_matrix([first, second], seed=1, resamples=50)


def test_matrix_rejects_results_with_different_top_k():
    first = run_file("dense")
    second = run_file("bm25", top_k=20)

    with pytest.raises(ValueError, match="top_k"):
        build_matrix([first, second], seed=1, resamples=50)


def test_matrix_rejects_two_files_for_the_same_retrieval_config():
    first = run_file("dense")
    second = run_file("dense", run_id="run-2")

    with pytest.raises(ValueError, match="dense"):
        build_matrix([first, second], seed=1, resamples=50)


def test_matrix_rejects_no_results_files():
    with pytest.raises(ValueError, match="no results"):
        build_matrix([], seed=1, resamples=50)


def test_reordering_files_does_not_change_a_rows_interval():
    dense = run_file("dense")
    bm25 = run_file("bm25", latencies=(5.0, 15.0, 25.0))
    hybrid = run_file("bm25+dense", tuple(reversed(PER_QUESTION)), (7.0, 11.0, 13.0))

    forward = build_matrix([dense, bm25, hybrid], seed=11, resamples=300)
    backward = build_matrix([hybrid, bm25, dense], seed=11, resamples=300)

    assert forward.rows == tuple(reversed(backward.rows))


def test_render_markdown_puts_an_interval_in_every_metric_and_latency_cell():
    matrix = build_matrix([run_file("dense")], seed=2, resamples=100)

    markdown = render_markdown(matrix)

    [row] = matrix.rows
    table_rows = [line for line in markdown.splitlines() if line.startswith("| dense |")]
    assert table_rows[0].count("[") == 6
    assert table_rows[0].count("]") == 6
    for header in (
        "Recall@5",
        "Recall@10",
        "MRR",
        "nDCG@10",
        "Latency p50 (ms)",
        "Latency p95 (ms)",
        "Tokens",
        "Cost per Correct Answer",
        "Concurrency",
    ):
        assert header in markdown
    assert "100 resamples" in markdown
    assert "95%" in markdown
    assert "seed 2" in markdown
    assert matrix.golden_set.sha256 in markdown
    assert "top_k: 10" in markdown
    assert "run-1" in markdown
    assert "0.1.0" in markdown
    latency = row.estimates[LATENCY_P50]
    assert latency is not None
    assert f"{latency.point:.1f} [{latency.low:.1f}, {latency.high:.1f}]" in table_rows[0]


def test_render_html_escapes_config_names_and_paths_and_references_no_external_assets():
    name = '<script>alert("x")</script>'
    path = '<b>"golden"</b>'
    source = run_file(name)
    run = replace(source, golden_set=replace(source.golden_set, path=path))
    matrix = build_matrix([run], seed=1, resamples=50)

    page = render_html(matrix)

    assert "<script" not in page.lower()
    assert "<link" not in page.lower()
    assert " src=" not in page.lower()
    assert html.escape(name) in page
    assert html.escape(path) in page
    estimate = matrix.rows[0].estimates[RECALL_5]
    assert estimate is not None
    assert f"{estimate.point:.3f} [{estimate.low:.3f}, {estimate.high:.3f}]" in page


def test_render_html_marks_a_report_mixing_concurrencies():
    matrix = build_matrix(
        [run_file("dense", concurrency=1), run_file("bm25", concurrency=4)],
        seed=1,
        resamples=50,
    )

    page = render_html(matrix)
    markdown = render_markdown(matrix)

    assert "different concurrency" in page.lower()
    assert "different concurrency" in markdown.lower()


def test_slice_tables_list_question_types_then_hops_by_number():
    questions = [
        question_in(0, ("inference_query", "hops-10"), (1.0, 1.0, 1.0, 1.0)),
        question_in(1, ("comparison_query", "hops-2"), (0.0, 1.0, 0.5, 0.7)),
        question_in(2, ("hops-2",), (0.5, 0.5, 0.0, 0.2)),
        question_in(3, ("temporal_query", "hops-10"), (1.0, 0.0, 0.0, 0.0)),
        replace(
            unscored_question(4, QuestionStatus.SKIPPED),
            slices=("temporal_query", "hops-10"),
        ),
        replace(
            unscored_question(5, QuestionStatus.ERROR),
            slices=("error_query", "hops-7"),
        ),
    ]

    matrix = build_matrix([file_from_questions("dense", questions)], seed=1, resamples=50)

    assert [table.name for table in matrix.slice_tables] == [
        "comparison_query",
        "error_query",
        "inference_query",
        "temporal_query",
        "hops-2",
        "hops-7",
        "hops-10",
    ]
    assert [table.questions for table in matrix.slice_tables] == [1, 1, 1, 2, 2, 1, 3]
    error_table = next(table for table in matrix.slice_tables if table.name == "error_query")
    [error_row] = error_table.rows
    assert (error_table.questions, error_row.questions, error_row.scored) == (1, 1, 0)


def test_a_slice_table_holds_its_slices_metrics_with_a_slice_seeded_interval():
    questions = [
        question_in(0, ("comparison_query",), (1.0, 1.0, 1.0, 1.0)),
        question_in(1, ("comparison_query",), (0.0, 1.0, 0.5, 0.7)),
        question_in(2, ("hops-2",), (0.5, 0.5, 0.0, 0.2)),
    ]

    matrix = build_matrix([file_from_questions("dense", questions)], seed=3, resamples=200)

    table = next(table for table in matrix.slice_tables if table.name == "comparison_query")
    [row] = table.rows
    assert row.scored == 2
    assert row.estimates[RECALL_5].point == pytest.approx(0.5)
    assert row.estimates[RECALL_10].point == pytest.approx(1.0)
    assert row.estimates[MRR].point == pytest.approx(0.75)
    assert row.estimates[NDCG_10].point == pytest.approx(0.85)
    expected = bootstrap_ci(
        [1.0, 0.0],
        statistics_mean,
        rng=random.Random("3:dense:comparison_query:recall@5"),
        resamples=200,
    )
    assert expected is not None
    assert (row.estimates[RECALL_5].low, row.estimates[RECALL_5].high) == expected


def test_a_slice_table_holds_the_graders_mean_and_outcomes():
    questions = [
        replace(answer_question(0, 1.0), slices=("comparison_query",)),
        replace(answer_question(1, 0.0), slices=("comparison_query",)),
        replace(answer_question(2, 1.0), slices=("hops-2",)),
    ]

    matrix = build_matrix(
        [file_from_questions("dense", questions, kind=RunKind.ANSWER)],
        seed=1,
        resamples=100,
    )

    assert matrix.graders == (CORRECTNESS,)
    table = next(table for table in matrix.slice_tables if table.name == "comparison_query")
    [row] = table.rows
    assert row.scored == 2
    assert row.estimates[CORRECTNESS].point == pytest.approx(0.5)
    assert row.grader_outcomes[CORRECTNESS].scores == (1.0, 0.0)
    section = render_markdown(matrix).split("### comparison_query", 1)[1]
    table_row = next(line for line in section.splitlines() if line.startswith("| dense |"))
    assert "0.500 [" in table_row


def test_each_slice_draws_its_interval_from_its_own_seeded_rng():
    questions = [
        question_in(index, ("alpha",), (value, 1.0, 1.0, 1.0))
        for index, value in enumerate(VARIED_VALUES)
    ] + [
        question_in(100 + index, ("beta",), (value, 1.0, 1.0, 1.0))
        for index, value in enumerate(VARIED_VALUES)
    ]

    matrix = build_matrix([file_from_questions("dense", questions)], seed=3, resamples=500)

    alpha = next(table for table in matrix.slice_tables if table.name == "alpha")
    beta = next(table for table in matrix.slice_tables if table.name == "beta")
    alpha_estimate = alpha.rows[0].estimates[RECALL_5]
    beta_estimate = beta.rows[0].estimates[RECALL_5]
    assert alpha_estimate is not None
    assert beta_estimate is not None
    alpha_expected = bootstrap_ci(
        VARIED_VALUES,
        mean,
        rng=random.Random("3:dense:alpha:recall@5"),
        resamples=500,
    )
    beta_expected = bootstrap_ci(
        VARIED_VALUES,
        mean,
        rng=random.Random("3:dense:beta:recall@5"),
        resamples=500,
    )
    assert (alpha_estimate.low, alpha_estimate.high) == alpha_expected
    assert (beta_estimate.low, beta_estimate.high) == beta_expected
    assert (alpha_estimate.low, alpha_estimate.high) != (
        beta_estimate.low,
        beta_estimate.high,
    )
    again = build_matrix([file_from_questions("dense", questions)], seed=3, resamples=500)
    assert render_markdown(matrix) == render_markdown(again)


def test_a_config_without_the_slice_shows_dashes_in_every_cell():
    dense = [question_in(0, ("comparison_query", "hops-2"), (1.0, 1.0, 1.0, 1.0))]
    bm25 = [question_in(1, ("hops-2",), (0.0, 0.0, 0.0, 0.0))]

    matrix = build_matrix(
        [file_from_questions("dense", dense), file_from_questions("bm25", bm25)],
        seed=1,
        resamples=50,
    )

    table = next(table for table in matrix.slice_tables if table.name == "comparison_query")
    rows = {row.config: row for row in table.rows}
    assert rows["bm25"].questions == 0
    assert rows["bm25"].scored == 0
    assert all(estimate is None for estimate in rows["bm25"].estimates.values())

    section = render_markdown(matrix).split("### comparison_query", 1)[1]
    table_row = next(line for line in section.splitlines() if line.startswith("| bm25 |"))
    assert table_cells(table_row) == ["bm25", "—", "—", "—", "—", "—"]


def test_a_slice_with_only_errored_questions_still_gets_a_table():
    questions = [
        replace(
            unscored_question(0, QuestionStatus.ERROR),
            slices=("temporal_query", "hops-2"),
        ),
        question_in(1, ("inference_query", "hops-1"), (1.0, 1.0, 1.0, 1.0)),
    ]

    matrix = build_matrix([file_from_questions("dense", questions)], seed=1, resamples=50)

    table = next(table for table in matrix.slice_tables if table.name == "temporal_query")
    [row] = table.rows
    assert (table.questions, row.questions, row.scored) == (1, 1, 0)
    section = render_markdown(matrix).split("### temporal_query", 1)[1]
    table_row = next(line for line in section.splitlines() if line.startswith("| dense |"))
    assert table_cells(table_row) == ["dense", "n/a", "n/a", "n/a", "n/a", "0"]


def test_failure_attribution_counts_and_shares_per_config_and_slice():
    questions = [
        graded_question(0, ("comparison_query",), ok(1.0), ok(1.0)),
        graded_question(1, ("comparison_query",), ok(1.0), ok(0.5)),
        graded_question(2, ("comparison_query",), ok(1.0), not_applicable()),
        graded_question(3, ("comparison_query",), ok(1.0), failed()),
        graded_question(4, ("comparison_query",), ok(1.0)),
        graded_question(
            5,
            ("hops-2",),
            ok(0.0),
            ok(1.0),
            evidence=(EVIDENCE, OTHER_EVIDENCE),
            retrieved=(EVIDENCE,),
        ),
        graded_question(6, ("hops-2",), ok(0.0), ok(1.0)),
        graded_question(7, ("hops-2",), ok(0.0), ok(1.0), evidence=(), retrieved=()),
        graded_question(8, ("hops-2",), failed()),
        graded_question(9, ("hops-2",), not_applicable()),
    ]

    matrix = build_matrix(
        [file_from_questions("dense", questions, kind=RunKind.ANSWER)],
        seed=1,
        resamples=50,
    )

    [table] = matrix.attribution_tables
    assert table.config == "dense"
    assert [row.name for row in table.rows] == ["All", "comparison_query", "hops-2"]
    rows = {row.name: row for row in table.rows}
    assert rows["All"].graded == 10
    assert rows["All"].counts == {
        FailureLabel.CORRECT: 1,
        FailureLabel.RETRIEVAL_MISS: 1,
        FailureLabel.GENERATION_ERROR: 2,
        FailureLabel.CITATION_ERROR: 2,
        FailureLabel.UNATTRIBUTED: 4,
    }
    assert rows["comparison_query"].graded == 5
    assert rows["comparison_query"].counts == {
        FailureLabel.CORRECT: 1,
        FailureLabel.RETRIEVAL_MISS: 0,
        FailureLabel.GENERATION_ERROR: 0,
        FailureLabel.CITATION_ERROR: 2,
        FailureLabel.UNATTRIBUTED: 2,
    }
    assert rows["hops-2"].graded == 5
    assert rows["hops-2"].counts == {
        FailureLabel.CORRECT: 0,
        FailureLabel.RETRIEVAL_MISS: 1,
        FailureLabel.GENERATION_ERROR: 2,
        FailureLabel.CITATION_ERROR: 0,
        FailureLabel.UNATTRIBUTED: 2,
    }

    section = render_markdown(matrix).split("## Failure Attribution", 1)[1]
    all_row = next(line for line in section.splitlines() if line.startswith("| All |"))
    assert table_cells(all_row) == [
        "All",
        "10",
        "1 (10%)",
        "1 (10%)",
        "2 (20%)",
        "2 (20%)",
        "4 (40%)",
    ]


def test_only_answer_runs_get_a_failure_attribution_table():
    retrieval = file_from_questions("bm25", [question_in(0, ("hops-1",), (1.0, 1.0, 1.0, 1.0))])
    answer = file_from_questions(
        "dense",
        [graded_question(0, ("hops-1",), ok(1.0), ok(1.0))],
        kind=RunKind.ANSWER,
        run_id="answer-1",
    )

    matrix = build_matrix([retrieval, answer], seed=1, resamples=50)

    assert [table.config for table in matrix.attribution_tables] == ["dense"]
    section = render_markdown(matrix).split("## Failure Attribution", 1)[1]
    assert "### dense" in section
    assert "### bm25" not in section


def test_each_answer_run_gets_its_own_failure_attribution_table():
    correct_run = file_from_questions(
        "dense",
        [graded_question(0, ("hops-1",), ok(1.0), ok(1.0))],
        kind=RunKind.ANSWER,
        run_id="answer-1",
    )
    wrong_run = file_from_questions(
        "bm25",
        [graded_question(1, ("hops-1",), ok(0.0), ok(1.0))],
        kind=RunKind.ANSWER,
        run_id="answer-2",
    )

    matrix = build_matrix([correct_run, wrong_run], seed=1, resamples=50)

    assert [table.config for table in matrix.attribution_tables] == ["dense", "bm25"]
    dense = next(table for table in matrix.attribution_tables if table.config == "dense")
    bm25 = next(table for table in matrix.attribution_tables if table.config == "bm25")
    assert dense.rows[0].counts[FailureLabel.CORRECT] == 1
    assert bm25.rows[0].counts[FailureLabel.GENERATION_ERROR] == 1


def test_an_attribution_row_with_nothing_graded_shows_a_dash_share():
    retrieval = file_from_questions(
        "bm25", [question_in(0, ("comparison_query",), (1.0, 1.0, 1.0, 1.0))]
    )
    answer = file_from_questions(
        "dense",
        [graded_question(1, ("hops-1",), ok(1.0), ok(1.0))],
        kind=RunKind.ANSWER,
        run_id="answer-1",
    )

    matrix = build_matrix([retrieval, answer], seed=1, resamples=50)

    [table] = matrix.attribution_tables
    assert [row.name for row in table.rows] == ["All", "comparison_query", "hops-1"]
    empty = next(row for row in table.rows if row.name == "comparison_query")
    assert empty.graded == 0
    assert all(count == 0 for count in empty.counts.values())
    section = render_markdown(matrix).split("### dense", 1)[1]
    table_row = next(
        line for line in section.splitlines() if line.startswith("| comparison_query |")
    )
    assert table_cells(table_row) == [
        "comparison_query",
        "0",
        "0 (—)",
        "0 (—)",
        "0 (—)",
        "0 (—)",
        "0 (—)",
    ]


def test_a_retrieval_only_report_says_there_is_no_answer_run():
    matrix = build_matrix(
        [file_from_questions("dense", [question_in(0, ("hops-1",), (1.0, 1.0, 1.0, 1.0))])],
        seed=1,
        resamples=50,
    )

    assert matrix.attribution_tables == ()
    markdown = render_markdown(matrix)
    section = markdown.split("## Failure Attribution", 1)[1]
    assert "No answer Ablation Run" in section
    assert "###" not in section
    assert "No answer Ablation Run" in render_html(matrix)


def test_both_renderers_carry_the_slice_and_failure_sections_byte_identically():
    questions = [graded_question(0, ("comparison_query", "hops-2"), ok(1.0), ok(1.0))]
    first = build_matrix(
        [file_from_questions("dense", questions, kind=RunKind.ANSWER)],
        seed=1,
        resamples=50,
    )
    second = build_matrix(
        [file_from_questions("dense", questions, kind=RunKind.ANSWER)],
        seed=1,
        resamples=50,
    )

    markdown = render_markdown(first)
    page = render_html(first)

    assert "## Slices" in markdown
    assert "## Failure Attribution" in markdown
    assert "<h2>Slices</h2>" in page
    assert "<h2>Failure Attribution</h2>" in page
    assert markdown == render_markdown(second)
    assert page == render_html(second)
