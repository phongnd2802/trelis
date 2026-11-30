"""Tests for the regression gate over a baseline and a candidate run."""

from __future__ import annotations

import pytest

from trelis_eval.ablation_run import (
    AblationRun,
    AblationRunFile,
    GoldenSetRef,
    GradeSummary,
    ManifestRef,
    ModelMode,
    RetrievalConfig,
    RunKind,
    RunSummary,
    load_ablation_run,
    write_ablation_run,
)
from trelis_eval.gate import DEFAULT_METRICS, evaluate_gate, format_gate, gate_metric

SHA256 = "a" * 64


def retrieval_file(
    recall_at_10: float | None,
    *,
    config: str = "bm25",
    scored: int = 50,
    errors: int = 0,
    golden_sha: str = SHA256,
) -> AblationRunFile:
    summary = RunSummary(
        recall_at_5=1.0,
        recall_at_10=recall_at_10,
        mrr=1.0,
        ndcg_at_10=1.0,
        scored=scored,
        skipped=0,
        error=errors,
        latency_p50=1.0,
        latency_p95=2.0,
    )
    return _file(
        config,
        RunKind.RETRIEVAL,
        summary,
        techniques=(config,),
        golden_sha=golden_sha,
    )


def answer_file(
    faithfulness: float | None,
    *,
    config: str = "bm25",
    scored: int = 50,
    errors: int = 0,
    ok: int | None = None,
    grader_error: int = 0,
    not_applicable: int = 0,
    golden_sha: str = SHA256,
    grader_versions: dict[str, int] | None = None,
) -> AblationRunFile:
    if ok is None:
        ok = 0 if faithfulness is None else 50
    summary = RunSummary(
        recall_at_5=1.0,
        recall_at_10=1.0,
        mrr=1.0,
        ndcg_at_10=1.0,
        scored=scored,
        skipped=0,
        error=errors,
        latency_p50=1.0,
        latency_p95=2.0,
        grades={
            "faithfulness": GradeSummary(
                mean=faithfulness,
                ok=ok,
                grader_error=grader_error,
                not_applicable=not_applicable,
            )
        },
    )
    return _file(
        config,
        RunKind.ANSWER,
        summary,
        techniques=(config,),
        graders=("faithfulness",),
        golden_sha=golden_sha,
        grader_versions=grader_versions,
    )


def _file(
    config: str,
    kind: RunKind,
    summary: RunSummary,
    *,
    techniques: tuple[str, ...],
    graders: tuple[str, ...] = (),
    golden_sha: str = SHA256,
    grader_versions: dict[str, int] | None = None,
) -> AblationRunFile:
    return AblationRunFile(
        run_id=f"{config}-{kind.value}",
        golden_set=GoldenSetRef(
            path="eval/data/multihop-rag/golden.jsonl",
            sha256=golden_sha,
            questions=50,
        ),
        manifest=ManifestRef(path="eval/data/multihop-rag/manifest.jsonl", sha256="b" * 64),
        base_url="http://127.0.0.1:8090",
        harness_version="0.1.0",
        run=AblationRun(
            config=RetrievalConfig(name=config, techniques=techniques),
            top_k=10,
            started_at="2026-01-01T00:00:00+00:00",
            finished_at="2026-01-01T00:01:00+00:00",
            questions=(),
            summary=summary,
            kind=kind,
            model_mode=ModelMode.REPLAY,
            judge_model="judge" if kind is RunKind.ANSWER else None,
            graders=graders,
            grader_versions=dict(grader_versions or {}),
        ),
    )


def write_tree(root, *, recall=0.80, faithfulness=0.90):
    """Write one retrieval and one answer run under a results directory."""
    write_ablation_run(root / "retrieval" / "bm25.jsonl", retrieval_file(recall))
    write_ablation_run(root / "answer" / "bm25.jsonl", answer_file(faithfulness))


def loaded_results(root):
    """Load every results file under a gate directory, the way the CLI finds them."""
    if not root.is_dir():
        return []
    return [
        load_ablation_run(path)
        for path in sorted(root.rglob("*.jsonl"), key=lambda path: str(path))
    ]


def test_gate_metric_reads_the_summary_and_grades():
    retrieval = retrieval_file(0.74).run
    answer = answer_file(0.66).run

    assert gate_metric(retrieval, "recall@10") == pytest.approx(0.74)
    assert gate_metric(retrieval, "faithfulness") is None
    assert gate_metric(answer, "recall@10") == pytest.approx(1.0)
    assert gate_metric(answer, "faithfulness") == pytest.approx(0.66)


def test_gate_passes_when_no_metric_dropped_by_more_than_the_threshold(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_tree(baseline, recall=0.80, faithfulness=0.90)
    write_tree(candidate, recall=0.79, faithfulness=0.89)

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert not result.failed
    assert sorted((row.metric, row.passed) for row in result.rows) == [
        ("errors", True),
        ("errors", True),
        ("faithfulness", True),
        ("faithfulness ok", True),
        ("recall@10", True),
        ("scored", True),
        ("scored", True),
    ]


def test_gate_fails_on_a_recall_drop(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_tree(baseline, recall=0.80, faithfulness=0.90)
    write_tree(candidate, recall=0.77, faithfulness=0.90)

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [(row.metric, row.baseline, row.candidate) for row in failures] == [
        ("recall@10", pytest.approx(0.80), pytest.approx(0.77))
    ]


def test_gate_fails_on_a_faithfulness_drop(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_tree(baseline, recall=0.80, faithfulness=0.90)
    write_tree(candidate, recall=0.80, faithfulness=0.85)

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [row.metric for row in failures] == ["faithfulness"]


def test_gate_fails_when_the_candidate_scored_fewer_questions(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", retrieval_file(0.80, scored=50))
    write_ablation_run(candidate / "bm25.jsonl", retrieval_file(0.80, scored=49))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [row.metric for row in failures] == ["scored"]
    assert failures[0].note == "candidate scored fewer questions"


def test_gate_fails_when_the_candidate_has_question_errors(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", retrieval_file(0.80))
    write_ablation_run(candidate / "bm25.jsonl", retrieval_file(0.80, errors=1))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [row.metric for row in failures] == ["errors"]
    assert failures[0].note == "candidate had 1 question error"


def test_gate_fails_when_a_gated_grader_had_errors(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", answer_file(0.90))
    write_ablation_run(candidate / "bm25.jsonl", answer_file(0.90, grader_error=1))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [row.metric for row in failures] == ["faithfulness ok"]
    assert failures[0].note == "candidate had 1 Grader error"


def test_gate_fails_when_the_candidate_graded_fewer_answers(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", answer_file(0.90, ok=50))
    write_ablation_run(candidate / "bm25.jsonl", answer_file(0.90, ok=49))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [row.metric for row in failures] == ["faithfulness ok"]
    assert failures[0].note == "candidate graded fewer answers"


def test_a_changed_grader_passes_with_a_not_comparable_note(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", answer_file(0.90, ok=50))
    write_ablation_run(
        candidate / "bm25.jsonl",
        answer_file(
            0.80,
            ok=38,
            not_applicable=12,
            grader_versions={"faithfulness": 2},
        ),
    )

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert not result.failed
    faithfulness_rows = [row for row in result.rows if row.metric.startswith("faithfulness")]
    assert [row.metric for row in faithfulness_rows] == ["faithfulness", "faithfulness ok"]
    assert all(row.passed for row in faithfulness_rows)
    assert {row.note for row in faithfulness_rows} == {"grader changed (v1 → v2): not comparable"}
    rendered = format_gate(result)
    assert rendered.count("grader changed (v1 → v2): not comparable") == 2


def test_equal_grader_versions_still_fail_when_fewer_answers_are_graded(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", answer_file(0.90, ok=50))
    write_ablation_run(
        candidate / "bm25.jsonl",
        answer_file(0.90, ok=49, grader_versions={"faithfulness": 1}),
    )

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [row.metric for row in failures] == ["faithfulness ok"]
    assert failures[0].note == "candidate graded fewer answers"


def test_a_grader_error_fails_even_across_versions(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", answer_file(0.90, ok=50))
    write_ablation_run(
        candidate / "bm25.jsonl",
        answer_file(
            0.90,
            ok=38,
            grader_error=1,
            grader_versions={"faithfulness": 2},
        ),
    )

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [row.metric for row in failures] == ["faithfulness ok"]
    assert failures[0].note == "candidate had 1 Grader error; candidate graded fewer answers"


def test_gate_fails_on_a_different_golden_set(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", retrieval_file(0.80, golden_sha="a" * 64))
    write_ablation_run(candidate / "bm25.jsonl", retrieval_file(0.80, golden_sha="b" * 64))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [row.metric for row in failures] == ["golden set"]
    assert "different Golden Sets" in failures[0].note
    assert "same smoke selection" in failures[0].note


def test_gate_passes_a_drop_of_exactly_the_threshold(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_tree(baseline, recall=0.80, faithfulness=0.90)
    write_tree(candidate, recall=0.78, faithfulness=0.88)

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert not result.failed
    assert all(row.passed for row in result.rows)


def test_gate_passes_with_no_baseline(tmp_path):
    candidate = tmp_path / "candidate"
    write_tree(candidate)

    result = evaluate_gate([], loaded_results(candidate))

    assert result.no_baseline
    assert not result.failed
    assert "no baseline yet" in format_gate(result)


def test_gate_passes_with_an_empty_baseline_directory(tmp_path):
    baseline = tmp_path / "baseline"
    baseline.mkdir()
    candidate = tmp_path / "candidate"
    write_tree(candidate)

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.no_baseline
    assert not result.failed


def test_gate_fails_when_the_candidate_lacks_a_gated_metric(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_tree(baseline, faithfulness=0.90)
    write_ablation_run(candidate / "retrieval" / "bm25.jsonl", retrieval_file(0.80))
    write_ablation_run(candidate / "answer" / "bm25.jsonl", answer_file(None))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    missing = [row for row in result.rows if not row.passed]
    assert [row.metric for row in missing] == ["faithfulness", "faithfulness ok"]
    assert missing[0].note == "missing from candidate"


def test_gate_fails_when_the_candidate_metric_is_missing_even_if_the_baseline_is_too(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "retrieval" / "bm25.jsonl", retrieval_file(0.80))
    write_ablation_run(baseline / "answer" / "bm25.jsonl", answer_file(None))
    write_ablation_run(candidate / "retrieval" / "bm25.jsonl", retrieval_file(0.80))
    write_ablation_run(candidate / "answer" / "bm25.jsonl", answer_file(None))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    missing = [row for row in result.rows if not row.passed]
    assert [row.metric for row in missing] == ["faithfulness"]


def test_gate_fails_when_the_candidate_lacks_a_gated_run(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_tree(baseline)
    write_ablation_run(candidate / "retrieval" / "bm25.jsonl", retrieval_file(0.80))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    missing = [row for row in result.rows if not row.passed]
    assert [row.metric for row in missing] == ["faithfulness"]


def test_gate_gates_only_the_requested_metrics(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_tree(baseline, recall=0.80, faithfulness=0.90)
    write_tree(candidate, recall=0.77, faithfulness=0.85)

    result = evaluate_gate(
        loaded_results(baseline),
        loaded_results(candidate),
        metrics=("recall@10",),
    )

    assert result.failed
    assert [row.metric for row in result.rows if row.metric in ("recall@10", "faithfulness")] == [
        "recall@10"
    ]
    assert {row.metric for row in result.rows} == {"errors", "recall@10", "scored"}


def test_gate_matches_runs_by_config_and_kind(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_ablation_run(baseline / "bm25.jsonl", retrieval_file(0.80, config="bm25"))
    write_ablation_run(baseline / "dense.jsonl", retrieval_file(0.90, config="dense"))
    write_ablation_run(candidate / "bm25.jsonl", retrieval_file(0.81, config="bm25"))
    write_ablation_run(candidate / "dense.jsonl", retrieval_file(0.70, config="dense"))

    result = evaluate_gate(loaded_results(baseline), loaded_results(candidate))

    assert result.failed
    failures = [row for row in result.rows if not row.passed]
    assert [(row.config, row.metric) for row in failures] == [("dense", "recall@10")]


def test_gate_rejects_two_runs_with_the_same_config_and_kind(tmp_path):
    runs = tmp_path / "runs"
    write_ablation_run(runs / "one.jsonl", retrieval_file(0.80))
    write_ablation_run(runs / "two.jsonl", retrieval_file(0.80))

    with pytest.raises(ValueError, match="bm25"):
        evaluate_gate([], loaded_results(runs))


def test_gate_rejects_an_empty_metric_list(tmp_path):
    with pytest.raises(ValueError, match="metric"):
        evaluate_gate([], [], metrics=())


def test_gate_rejects_a_negative_max_drop(tmp_path):
    with pytest.raises(ValueError, match="max_drop"):
        evaluate_gate([], [], max_drop=-0.1)


def test_format_gate_prints_both_numbers_and_the_drop(tmp_path):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_tree(baseline, recall=0.80, faithfulness=0.90)
    write_tree(candidate, recall=0.77, faithfulness=0.90)

    rendered = format_gate(evaluate_gate(loaded_results(baseline), loaded_results(candidate)))

    assert "recall@10" in rendered
    assert "0.8000" in rendered
    assert "0.7700" in rendered
    assert "-0.0300" in rendered
    assert "FAIL" in rendered
    assert "PASS" in rendered


def test_default_metrics_are_recall_10_and_faithfulness():
    assert DEFAULT_METRICS == ("recall@10", "faithfulness")
