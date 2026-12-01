"""Hand-built runs, Grades and label files shared by calibration tests."""

from __future__ import annotations

from trelis_eval.ablation_run import (
    AblationRun,
    AblationRunFile,
    GoldenSetRef,
    ManifestRef,
    QuestionMetrics,
    QuestionResult,
    QuestionStatus,
    RetrievalConfig,
    RunKind,
    RunSummary,
)
from trelis_eval.calibration import (
    LabelEntry,
    LabelFile,
    LabelGoldenSetRef,
    LabelRunRef,
    LabelSample,
)
from trelis_eval.client import ServerVersion, Usage
from trelis_eval.golden import GoldenQuestion
from trelis_eval.graders import Grade, GradeStatus

SHA256 = "a" * 64
OTHER_SHA256 = "d" * 64
RUN_PATH = "eval/runs/answer-1/dense.jsonl"
GOLDEN_PATH = "eval/data/multihop-rag/strat500-golden.jsonl"
GOLDEN_SHA256 = "b" * 64
CLOCK = "2026-01-01T00:00:00+00:00"
SECRET_RATIONALE = "JUDGE RATIONALE MUST NOT PRINT"


def ok(score=1.0):
    return Grade(score=score, rationale=SECRET_RATIONALE, status=GradeStatus.OK)


def grader_error():
    return Grade(score=None, rationale="judge failed", status=GradeStatus.GRADER_ERROR)


def not_applicable():
    return Grade(score=None, rationale="nothing to check", status=GradeStatus.NOT_APPLICABLE)


def answer_question(
    question_id,
    *,
    slices=("inference_query",),
    grades=None,
    status=QuestionStatus.SCORED,
    citations=(),
):
    """Build one scored answer question, or an unscored one when asked."""
    scored = status is QuestionStatus.SCORED
    return QuestionResult(
        id=question_id,
        slices=tuple(slices),
        status=status,
        evidence=(),
        retrieved=(),
        trace=(),
        metrics=QuestionMetrics(1.0, 1.0, 1.0, 1.0) if scored else None,
        latency_ms=1.0,
        answer="ANSWER TEXT" if scored else None,
        citations=tuple(citations),
        finish_reason="stop" if scored else None,
        usage=Usage(prompt_tokens=1, completion_tokens=1, total_tokens=2) if scored else None,
        grades=grades or {},
    )


def answer_run_file(
    questions,
    *,
    run_id="answer-1",
    config="dense",
    sha256=SHA256,
    judge_model="judge-model",
    grader_versions=None,
    grader_fingerprints=None,
    server=None,
):
    """Build an answer Ablation Run file from hand-built questions."""
    questions = tuple(questions)
    return AblationRunFile(
        run_id=run_id,
        golden_set=GoldenSetRef(path=GOLDEN_PATH, sha256=GOLDEN_SHA256, questions=len(questions)),
        manifest=ManifestRef(path="manifest.jsonl", sha256="c" * 64),
        base_url="http://trelis.test",
        harness_version="0.1.0",
        sha256=sha256,
        run=AblationRun(
            config=RetrievalConfig(name=config, techniques=(config,)),
            top_k=10,
            started_at="2026-01-01T00:00:00+00:00",
            finished_at="2026-01-01T00:01:00+00:00",
            questions=questions,
            summary=RunSummary(
                recall_at_5=1.0,
                recall_at_10=1.0,
                mrr=1.0,
                ndcg_at_10=1.0,
                scored=sum(1 for question in questions if question.status is QuestionStatus.SCORED),
                skipped=0,
                error=0,
                latency_p50=1.0,
                latency_p95=1.0,
            ),
            kind=RunKind.ANSWER,
            judge_model=judge_model,
            graders=tuple(sorted({name for question in questions for name in question.grades})),
            grader_versions=dict(grader_versions or {}),
            grader_fingerprints=dict(grader_fingerprints or {}),
            server=ServerVersion.from_json(server) if server is not None else None,
        ),
    )


def make_label_file(
    run_file,
    labels,
    *,
    graders=("correctness",),
    size=60,
    seed=1,
    labeller="tester",
    created_at=CLOCK,
    sha256="",
    run_path=RUN_PATH,
):
    """Build a label file from ``{question id: {grader: bool}}``."""
    return LabelFile(
        run=LabelRunRef(
            path=run_path,
            sha256=run_file.sha256,
            run_id=run_file.run_id,
            config=run_file.run.config.name,
            judge_model=run_file.run.judge_model,
        ),
        golden_set=LabelGoldenSetRef(path=GOLDEN_PATH, sha256=GOLDEN_SHA256),
        sample=LabelSample(size=size, seed=seed),
        graders=tuple(graders),
        labeller=labeller,
        created_at=created_at,
        labels={
            question_id: LabelEntry(id=question_id, labels=dict(values), labelled_at=created_at)
            for question_id, values in labels.items()
        },
        sha256=sha256,
    )


def golden_question(question_id):
    return GoldenQuestion(
        id=question_id,
        question=f"Question {question_id}?",
        expected_answer=f"Expected {question_id}",
        evidence=(),
        slices=("inference_query",),
    )
