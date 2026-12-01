"""Tests for calibration sampling, statistics and the label file format."""

from __future__ import annotations

import json
import os
from collections import Counter
from dataclasses import replace
from pathlib import Path

import pytest
from calibration_fixtures import (
    CLOCK,
    GOLDEN_PATH,
    GOLDEN_SHA256,
    OTHER_SHA256,
    RUN_PATH,
    SHA256,
    answer_question,
    answer_run_file,
    grader_error,
    make_label_file,
    not_applicable,
    ok,
)
from fakes import VERSION

from trelis_eval.ablation_run import (
    QuestionStatus,
    file_sha256,
    load_ablation_run,
    write_ablation_run,
)
from trelis_eval.calibration import (
    LabelEntry,
    LabelFileError,
    LabelSample,
    agreement,
    calibration_statistics,
    check_resume,
    cohens_kappa,
    eligible_questions,
    load_calibration,
    load_label_file,
    new_label_file,
    sample_questions,
    store_calibration,
    write_label_file,
)
from trelis_eval.graders import judge_grader_names
from trelis_eval.judge_specs import JudgeSpecError, default_judge_specs


def write_and_load_label_file(tmp_path, run_file, labels, **kwargs):
    """Write a label file and load it, as the report does, so it carries a digest."""
    path = tmp_path / "labels.jsonl"
    write_label_file(path, make_label_file(run_file, labels, **kwargs))
    return load_label_file(path)


def test_label_sample_rejects_a_bad_size_or_seed():
    with pytest.raises(ValueError, match="sample size"):
        LabelSample(size=0, seed=1)
    with pytest.raises(ValueError, match="sample size"):
        LabelSample(size=True, seed=1)
    with pytest.raises(ValueError, match="sample seed"):
        LabelSample(size=1, seed="1")


# Sampling


def test_sampling_is_deterministic_and_sorted_by_question_id():
    questions = [
        answer_question(f"q{index:02d}", grades={"correctness": ok()}) for index in range(20)
    ]
    run = answer_run_file(questions).run

    first = sample_questions(run, LabelSample(size=5, seed=7))
    second = sample_questions(run, LabelSample(size=5, seed=7))

    assert [question.id for question in first] == [question.id for question in second]
    assert [question.id for question in first] == sorted(question.id for question in first)


def test_sampling_allocates_by_question_type_with_largest_remainder_and_name_ties():
    questions = [
        *(
            answer_question(
                f"c{index}",
                slices=("comparison_query", "hops-2"),
                grades={"correctness": ok()},
            )
            for index in range(5)
        ),
        *(
            answer_question(f"i{index}", slices=("inference_query",), grades={"correctness": ok()})
            for index in range(3)
        ),
        *(
            answer_question(f"t{index}", slices=("temporal_query",), grades={"correctness": ok()})
            for index in range(2)
        ),
    ]
    run = answer_run_file(questions).run

    sample = sample_questions(run, LabelSample(size=5, seed=1))

    types = {
        question.id: next(name for name in question.slices if name.endswith("_query"))
        for question in questions
    }
    assert Counter(types[question.id] for question in sample) == {
        "comparison_query": 3,
        "inference_query": 1,
        "temporal_query": 1,
    }


def test_sampling_keeps_only_scored_questions_with_an_ok_judge_grade():
    questions = [
        answer_question("a", grades={"correctness": ok()}),
        answer_question("b", grades={"correctness": grader_error()}),
        answer_question("c", grades={"correctness": not_applicable()}),
        answer_question("d", grades={"custom": ok()}),
        answer_question("e", grades={"faithfulness": ok()}),
        replace(
            answer_question("f", grades={"correctness": ok()}),
            status=QuestionStatus.SKIPPED,
        ),
    ]
    run = answer_run_file(questions).run

    assert [question.id for question in eligible_questions(run)] == ["a", "e"]
    assert [question.id for question in sample_questions(run, LabelSample(size=10, seed=1))] == [
        "a",
        "e",
    ]


def test_sampling_takes_every_eligible_question_when_there_are_fewer_than_the_size():
    run = answer_run_file(
        [answer_question(f"q{index}", grades={"correctness": ok()}) for index in range(3)]
    ).run

    assert [question.id for question in sample_questions(run, LabelSample(size=60, seed=1))] == [
        "q0",
        "q1",
        "q2",
    ]


def test_sampling_returns_nothing_when_no_question_is_eligible():
    run = answer_run_file([answer_question("q", grades={"correctness": grader_error()})]).run

    assert sample_questions(run, LabelSample(size=5, seed=1)) == []


# Statistics


def test_agreement_and_kappa_on_a_textbook_table():
    pairs = [(True, True)] * 20 + [(False, False)] * 15 + [(True, False)] * 5 + [(False, True)] * 10

    assert agreement(pairs) == pytest.approx(0.7)
    assert cohens_kappa(pairs) == pytest.approx(0.4)


def test_kappa_is_one_for_perfect_agreement_that_varies():
    pairs = [(True, True)] * 10 + [(False, False)] * 10

    assert agreement(pairs) == 1.0
    assert cohens_kappa(pairs) == pytest.approx(1.0)


def test_kappa_is_zero_when_agreement_is_only_chance():
    pairs = (
        [(True, True)] * 25 + [(True, False)] * 25 + [(False, True)] * 25 + [(False, False)] * 25
    )

    assert agreement(pairs) == pytest.approx(0.5)
    assert cohens_kappa(pairs) == pytest.approx(0.0)


def test_kappa_is_undefined_when_expected_agreement_is_one():
    pairs = [(True, True)] * 3

    assert agreement(pairs) == 1.0
    assert cohens_kappa(pairs) is None


def test_empty_pairs_have_no_agreement_or_kappa():
    assert agreement([]) is None
    assert cohens_kappa([]) is None


def test_statistics_binarize_scores_and_count_skipped_and_excluded_labels(tmp_path):
    run_file = answer_run_file(
        [
            answer_question("q1", grades={"correctness": ok(1.0), "faithfulness": ok(1.0)}),
            answer_question("q2", grades={"correctness": ok(0.5), "faithfulness": ok(1.0)}),
            answer_question("q3", grades={"correctness": grader_error(), "faithfulness": ok(1.0)}),
            answer_question("q4", grades={"correctness": ok(1.0), "faithfulness": ok(1.0)}),
        ]
    )
    labels = write_and_load_label_file(
        tmp_path,
        run_file,
        {
            "q1": {"correctness": True, "faithfulness": True},
            "q2": {"correctness": True, "faithfulness": True},
            "q3": {"correctness": True, "faithfulness": True},
            "q4": {},
            "missing": {"correctness": True, "faithfulness": True},
        },
        graders=("correctness", "faithfulness"),
    )

    stats = {
        row.grader: row for row in calibration_statistics(labels, run_file, seed=1, resamples=50)
    }

    correctness = stats["correctness"]
    assert correctness.n == 2
    assert correctness.agreement == pytest.approx(0.5)
    assert correctness.kappa == pytest.approx(0.0)
    assert correctness.skipped == 1
    assert correctness.excluded == 2
    assert correctness.n + correctness.skipped + correctness.excluded == 5
    assert correctness.agreement_ci is not None
    assert correctness.kappa_ci is not None

    faithfulness = stats["faithfulness"]
    assert faithfulness.n == 3
    assert faithfulness.agreement == 1.0
    assert faithfulness.kappa is None
    assert faithfulness.kappa_ci is None
    assert faithfulness.skipped == 1
    assert faithfulness.excluded == 1
    assert faithfulness.n + faithfulness.skipped + faithfulness.excluded == 5


def test_statistics_are_seeded_and_reproducible(tmp_path):
    run_file = answer_run_file(
        [
            answer_question(f"q{index}", grades={"correctness": ok(1.0 if index % 2 else 0.0)})
            for index in range(12)
        ]
    )
    labels = write_and_load_label_file(
        tmp_path,
        run_file,
        {f"q{index}": {"correctness": index % 3 != 0} for index in range(12)},
        size=12,
    )

    first = calibration_statistics(labels, run_file, seed=3, resamples=100)
    second = calibration_statistics(labels, run_file, seed=3, resamples=100)

    assert first == second
    assert first[0].agreement_ci is not None
    assert first[0].kappa_ci is not None


def test_statistics_require_a_label_file_loaded_from_disk():
    run_file = answer_run_file([answer_question("q1", grades={"correctness": ok()})])
    labels = make_label_file(run_file, {"q1": {"correctness": True}})

    with pytest.raises(ValueError, match="sha256"):
        calibration_statistics(labels, run_file, seed=1, resamples=10)


# Label files


def test_label_file_round_trips(tmp_path):
    run_file = answer_run_file([answer_question("q1", grades={"correctness": ok()})])
    label_file = make_label_file(run_file, {"q1": {"correctness": True}})
    path = tmp_path / "labels.jsonl"

    write_label_file(path, label_file)
    loaded = load_label_file(path)

    assert loaded.run == label_file.run
    assert loaded.golden_set == label_file.golden_set
    assert loaded.sample == label_file.sample
    assert loaded.graders == label_file.graders
    assert loaded.labeller == label_file.labeller
    assert loaded.created_at == label_file.created_at
    assert loaded.labels == label_file.labels
    assert len(loaded.sha256) == 64


def raw_header(**overrides):
    value = {
        "schema_version": 1,
        "type": "labels",
        "run": {
            "path": RUN_PATH,
            "sha256": SHA256,
            "run_id": "answer-1",
            "config": "dense",
            "judge_model": "judge-model",
        },
        "golden_set": {"path": GOLDEN_PATH, "sha256": GOLDEN_SHA256},
        "sample": {"size": 2, "seed": 1},
        "graders": ["correctness"],
        "labeller": "tester",
        "created_at": CLOCK,
    }
    value.update(overrides)
    return value


def write_lines(path, *values):
    path.write_text("\n".join(json.dumps(value) for value in values) + "\n", encoding="utf-8")


def label_line(question_id="q1", labels=None):
    return {
        "type": "label",
        "id": question_id,
        "labels": {"correctness": True} if labels is None else labels,
        "labelled_at": CLOCK,
    }


def test_label_file_rejects_an_unknown_schema_version(tmp_path):
    path = tmp_path / "labels.jsonl"
    write_lines(path, raw_header(schema_version=2))

    with pytest.raises(LabelFileError, match="schema_version"):
        load_label_file(path)


def test_label_file_rejects_an_unknown_grader(tmp_path):
    path = tmp_path / "labels.jsonl"
    write_lines(path, raw_header(graders=["nope"]), label_line(labels={"nope": True}))

    with pytest.raises(LabelFileError, match="unknown judge-based Grader"):
        load_label_file(path)


def test_label_file_rejects_a_duplicate_question_id(tmp_path):
    path = tmp_path / "labels.jsonl"
    write_lines(path, raw_header(), label_line(), label_line())

    with pytest.raises(LabelFileError, match="duplicate id"):
        load_label_file(path)


def test_label_file_rejects_a_bad_sample_size(tmp_path):
    path = tmp_path / "labels.jsonl"
    write_lines(path, raw_header(sample={"size": 0, "seed": 1}))

    with pytest.raises(LabelFileError, match="sample size"):
        load_label_file(path)


def test_label_file_rejects_a_non_boolean_label(tmp_path):
    path = tmp_path / "labels.jsonl"
    write_lines(path, raw_header(), label_line(labels={"correctness": "yes"}))

    with pytest.raises(LabelFileError, match="must be a boolean"):
        load_label_file(path)


def test_label_file_write_is_atomic(tmp_path, monkeypatch):
    run_file = answer_run_file([answer_question("q1", grades={"correctness": ok()})])
    original = make_label_file(run_file, {"q1": {"correctness": True}})
    path = tmp_path / "labels.jsonl"
    write_label_file(path, original)
    before = path.read_bytes()
    changed = replace(
        original,
        labels={"q1": original.labels["q1"], "q2": LabelEntry("q2", {}, CLOCK)},
    )

    def fail(_source, _destination):
        raise OSError("disk full")

    monkeypatch.setattr(os, "replace", fail)

    with pytest.raises(OSError, match="disk full"):
        write_label_file(path, changed)

    assert path.read_bytes() == before
    assert not (tmp_path / "labels.jsonl.tmp").exists()


def test_new_label_file_records_the_run_digest_and_judge_graders():
    run_file = answer_run_file(
        [answer_question("q1", grades={"correctness": ok(), "faithfulness": ok(), "custom": ok()})]
    )

    label_file = new_label_file(
        run_file,
        RUN_PATH,
        LabelSample(size=60, seed=1),
        labeller="tester",
        clock=lambda: CLOCK,
    )

    assert label_file.run.sha256 == SHA256
    assert label_file.run.run_id == "answer-1"
    assert label_file.run.config == "dense"
    assert label_file.graders == ("correctness", "faithfulness")
    assert label_file.sample == LabelSample(size=60, seed=1)
    assert label_file.created_at == CLOCK
    assert label_file.labels == {}
    assert label_file.sha256 == ""


def test_check_resume_rejects_a_changed_run_size_or_seed():
    run_file = answer_run_file([answer_question("q1", grades={"correctness": ok()})])
    label_file = make_label_file(run_file, {})

    with pytest.raises(LabelFileError) as changed_run:
        check_resume(
            label_file,
            replace(run_file, sha256=OTHER_SHA256),
            LabelSample(size=60, seed=1),
        )
    assert SHA256 in str(changed_run.value)
    assert OTHER_SHA256 in str(changed_run.value)

    with pytest.raises(LabelFileError, match="size"):
        check_resume(label_file, run_file, LabelSample(size=59, seed=1))
    with pytest.raises(LabelFileError, match="seed"):
        check_resume(label_file, run_file, LabelSample(size=60, seed=2))


# Stored calibration


def store_inputs(
    tmp_path,
    *,
    judge_model="qwen3.8-flash",
    grader_versions=None,
    fingerprints=None,
    labels_sha256=None,
):
    """Write one answer run and its label file, as `calibrate store` reads them."""
    questions = [
        answer_question(f"q{index}", grades={"faithfulness": ok(float(index % 2 == 0))})
        for index in range(4)
    ]
    run_file = answer_run_file(
        questions,
        judge_model=judge_model,
        grader_versions=grader_versions or {"faithfulness": 2},
        grader_fingerprints=fingerprints,
        server=VERSION,
    )
    run_path = tmp_path / "run.jsonl"
    write_ablation_run(run_path, run_file)
    loaded = load_ablation_run(run_path)
    label_file = make_label_file(
        loaded,
        {f"q{index}": {"faithfulness": index % 2 == 0} for index in range(4)},
        graders=("faithfulness",),
        run_path=str(run_path),
    )
    if labels_sha256 is not None:
        label_file = replace(label_file, run=replace(label_file.run, sha256=labels_sha256))
    labels_path = tmp_path / "labels.jsonl"
    write_label_file(labels_path, label_file)
    return labels_path, run_path, tmp_path / "calibration.jsonl"


def test_store_calibration_infers_the_current_fingerprint_from_model_and_major(tmp_path):
    labels, run_path, calibration_path = store_inputs(tmp_path)

    store_calibration(labels, calibration_path)

    [entry] = load_calibration(calibration_path)
    spec = default_judge_specs()["faithfulness"]
    assert entry.grader == "faithfulness"
    assert entry.major == 2
    assert entry.fingerprint == spec.fingerprint
    assert entry.model == spec.model
    assert entry.inferred is True
    assert entry.n == 4
    assert entry.agreement == pytest.approx(1.0)
    assert entry.accuracy == entry.agreement
    assert entry.accuracy_ci == entry.agreement_ci
    assert entry.kappa == pytest.approx(1.0)
    assert entry.labels.path == str(labels)
    assert entry.run.path == str(run_path)
    assert entry.run.sha256 == file_sha256(run_path)
    assert entry.recorded_at


def test_store_calibration_uses_the_run_fingerprint_when_it_has_one(tmp_path):
    labels, _, calibration_path = store_inputs(
        tmp_path, fingerprints={"faithfulness": "abc123abc123"}
    )

    store_calibration(labels, calibration_path)

    [entry] = load_calibration(calibration_path)
    assert entry.fingerprint == "abc123abc123"
    assert entry.major == 2
    assert entry.inferred is False


def test_store_calibration_resolves_a_missing_judge_model_from_one_fingerprint(tmp_path):
    labels, _, calibration_path = store_inputs(
        tmp_path,
        judge_model=None,
        fingerprints={"faithfulness": default_judge_specs()["faithfulness"].fingerprint},
    )

    store_calibration(labels, calibration_path)

    [entry] = load_calibration(calibration_path)
    assert entry.model == default_judge_specs()["faithfulness"].model


def test_store_calibration_refuses_a_fingerprint_it_cannot_resolve_to_one_model(tmp_path):
    labels, _, calibration_path = store_inputs(
        tmp_path, judge_model=None, fingerprints={"faithfulness": "abc123abc123"}
    )

    with pytest.raises(ValueError, match="names no judge_model"):
        store_calibration(labels, calibration_path)


def test_store_calibration_accepts_a_label_file_for_the_pre_regrade_digest(tmp_path):
    labels_path, run_path, calibration_path = store_inputs(tmp_path)
    original_sha256 = "a" * 64
    loaded = load_ablation_run(run_path)
    regraded = replace(
        loaded,
        regraded_at=CLOCK,
        regraded_from="original.jsonl",
        regraded_from_sha256=original_sha256,
    )
    write_ablation_run(run_path, regraded)
    loaded = load_ablation_run(run_path)
    header = json.loads(labels_path.read_text(encoding="utf-8").splitlines()[0])
    header["run"]["sha256"] = original_sha256
    lines = labels_path.read_text(encoding="utf-8").splitlines()
    labels_path.write_text(
        json.dumps(header) + "\n" + "\n".join(lines[1:]) + "\n", encoding="utf-8"
    )

    store_calibration(labels_path, calibration_path)

    [entry] = load_calibration(calibration_path)
    assert entry.run.sha256 == loaded.sha256
    assert entry.fingerprint == default_judge_specs()["faithfulness"].fingerprint


def test_store_calibration_refuses_when_the_judge_specs_are_not_pinned(tmp_path, monkeypatch):
    labels, _, calibration_path = store_inputs(tmp_path)

    def refuse():
        raise JudgeSpecError("gpt-4o is not pinned")

    monkeypatch.setattr("trelis_eval.calibration.default_judge_specs", refuse)

    with pytest.raises(JudgeSpecError, match="not pinned"):
        store_calibration(labels, calibration_path)

    assert not calibration_path.exists()


def test_load_calibration_rejects_a_blank_line(tmp_path):
    _, _, calibration_path = store_inputs(tmp_path)
    store_calibration(tmp_path / "labels.jsonl", calibration_path)
    calibration_path.write_text(
        calibration_path.read_text(encoding="utf-8") + "\n", encoding="utf-8"
    )

    with pytest.raises(ValueError, match="blank line"):
        load_calibration(calibration_path)


def test_load_calibration_rejects_a_duplicate_entry(tmp_path):
    _, _, calibration_path = store_inputs(tmp_path)
    store_calibration(tmp_path / "labels.jsonl", calibration_path)
    line = calibration_path.read_text(encoding="utf-8").strip()
    calibration_path.write_text(line + "\n" + line + "\n", encoding="utf-8")

    with pytest.raises(ValueError, match="duplicate calibration"):
        load_calibration(calibration_path)


@pytest.mark.parametrize(
    ("judge_model", "grader_versions", "match"),
    [
        ("another-judge", {"faithfulness": 2}, "another-judge"),
        ("qwen3.8-flash", {"faithfulness": 1}, "version 1"),
    ],
)
def test_store_calibration_refuses_an_older_run_it_cannot_attribute(
    tmp_path, judge_model, grader_versions, match
):
    labels, _, calibration_path = store_inputs(
        tmp_path, judge_model=judge_model, grader_versions=grader_versions
    )

    with pytest.raises(ValueError, match=match) as caught:
        store_calibration(labels, calibration_path)

    message = str(caught.value)
    assert "faithfulness" in message
    assert default_judge_specs()["faithfulness"].fingerprint in message
    assert not calibration_path.exists()


def test_store_calibration_refuses_a_label_file_for_another_run_digest(tmp_path):
    labels, _, calibration_path = store_inputs(tmp_path, labels_sha256="f" * 64)

    with pytest.raises(ValueError, match="different results file"):
        store_calibration(labels, calibration_path)


def test_store_calibration_upserts_one_entry_for_the_same_labels(tmp_path):
    labels, _, calibration_path = store_inputs(tmp_path)

    store_calibration(labels, calibration_path)
    store_calibration(labels, calibration_path)

    assert len(load_calibration(calibration_path)) == 1
    assert len(calibration_path.read_text(encoding="utf-8").splitlines()) == 1


def test_the_committed_calibration_file_loads_for_every_grader():
    path = Path(__file__).resolve().parents[1] / "judges" / "calibration.jsonl"

    entries = load_calibration(path)

    assert {entry.grader for entry in entries} == set(judge_grader_names())
