"""Tests for the interactive labelling loop."""

from __future__ import annotations

from io import StringIO

import pytest
from calibration_fixtures import (
    CLOCK,
    RUN_PATH,
    SECRET_RATIONALE,
    answer_question,
    answer_run_file,
    golden_question,
    ok,
)

from trelis_eval.calibration import LabelSample, load_label_file, new_label_file, sample_questions
from trelis_eval.client import Chunk, Citation, TrelisError
from trelis_eval.labelling import label_questions


class ScriptedInput:
    """Return scripted answers, or fail when the test script runs out."""

    def __init__(self, *answers):
        self.answers = list(answers)

    def __call__(self):
        if not self.answers:
            raise AssertionError("the label loop asked more times than the test scripted")
        return self.answers.pop(0)


def chunk_fetcher(chunk_id):
    return Chunk(
        id=chunk_id,
        document_id="doc-1",
        seq=0,
        content=f"CHUNK CONTENT for {chunk_id}",
        context_header="# Source Heading",
    )


def label_a_run(*, question_count=2, citations=None):
    """Build a run and a new label file for the loop tests."""
    citations = citations or ()
    questions = [
        answer_question(f"q{index}", grades={"correctness": ok()}, citations=citations)
        for index in range(1, question_count + 1)
    ]
    run_file = answer_run_file(questions)
    label_file = new_label_file(
        run_file,
        RUN_PATH,
        LabelSample(size=question_count, seed=1),
        labeller="tester",
        clock=lambda: CLOCK,
    )
    golden = {question.id: golden_question(question.id) for question in questions}
    return run_file, label_file, golden


def test_label_loop_records_y_and_n_and_never_prints_judge_grades(tmp_path):
    citations = (Citation(marker=1, chunk_id="chunk-1", document_id="doc-1"),)
    run_file, label_file, golden = label_a_run(citations=citations)
    output = StringIO()

    final = label_questions(
        run_file,
        golden,
        label_file,
        sample_questions(run_file.run, LabelSample(size=2, seed=1)),
        tmp_path / "labels.jsonl",
        chunk_fetcher,
        input_fn=ScriptedInput("y", "n"),
        output=output,
        clock=lambda: CLOCK,
    )

    assert final.labels["q1"].labels == {"correctness": True}
    assert final.labels["q2"].labels == {"correctness": False}
    assert final.labels["q1"].labelled_at == CLOCK
    text = output.getvalue()
    assert "1/2" in text
    assert "2/2" in text
    assert "Question q1?" in text
    assert "Expected q1" in text
    assert "ANSWER TEXT" in text
    assert "[1] # Source Heading" in text
    assert "CHUNK CONTENT for chunk-1" in text
    assert "Does the answer say the same as the expected answer?" in text
    assert SECRET_RATIONALE not in text
    raw = (tmp_path / "labels.jsonl").read_text(encoding="utf-8")
    assert "ANSWER TEXT" not in raw
    assert "CHUNK CONTENT" not in raw
    assert SECRET_RATIONALE not in raw
    assert load_label_file(tmp_path / "labels.jsonl").labels == final.labels


def test_label_loop_re_asks_on_an_unknown_answer(tmp_path):
    run_file, label_file, golden = label_a_run(question_count=1)
    output = StringIO()

    final = label_questions(
        run_file,
        golden,
        label_file,
        sample_questions(run_file.run, LabelSample(size=1, seed=1)),
        tmp_path / "labels.jsonl",
        chunk_fetcher,
        input_fn=ScriptedInput("maybe", "y"),
        output=output,
        clock=lambda: CLOCK,
    )

    assert final.labels["q1"].labels == {"correctness": True}
    assert "Please answer y, n, s or q." in output.getvalue()


def test_label_loop_omits_a_skipped_label_but_keeps_the_question(tmp_path):
    run_file, label_file, golden = label_a_run(question_count=1)

    final = label_questions(
        run_file,
        golden,
        label_file,
        sample_questions(run_file.run, LabelSample(size=1, seed=1)),
        tmp_path / "labels.jsonl",
        chunk_fetcher,
        input_fn=ScriptedInput("s"),
        output=StringIO(),
        clock=lambda: CLOCK,
    )

    assert final.labels["q1"].labels == {}
    assert load_label_file(tmp_path / "labels.jsonl").labels["q1"].labels == {}


def test_label_loop_quits_without_recording_the_current_question(tmp_path):
    run_file, label_file, golden = label_a_run(question_count=1)

    final = label_questions(
        run_file,
        golden,
        label_file,
        sample_questions(run_file.run, LabelSample(size=1, seed=1)),
        tmp_path / "labels.jsonl",
        chunk_fetcher,
        input_fn=ScriptedInput("q"),
        output=StringIO(),
        clock=lambda: CLOCK,
    )

    assert final.labels == {}
    assert (tmp_path / "labels.jsonl").exists()
    assert load_label_file(tmp_path / "labels.jsonl").labels == {}


def test_label_loop_resumes_at_the_first_unlabelled_question(tmp_path):
    run_file, label_file, golden = label_a_run()
    sample = sample_questions(run_file.run, LabelSample(size=2, seed=1))
    path = tmp_path / "labels.jsonl"

    first = label_questions(
        run_file,
        golden,
        label_file,
        sample,
        path,
        chunk_fetcher,
        input_fn=ScriptedInput("y", "q"),
        output=StringIO(),
        clock=lambda: CLOCK,
    )
    assert first.labels.keys() == {"q1"}

    output = StringIO()
    resumed = label_questions(
        run_file,
        golden,
        load_label_file(path),
        sample,
        path,
        chunk_fetcher,
        input_fn=ScriptedInput("n"),
        output=output,
        clock=lambda: CLOCK,
    )

    assert resumed.labels["q1"].labels == {"correctness": True}
    assert resumed.labels["q2"].labels == {"correctness": False}
    text = output.getvalue()
    assert "1/2" not in text
    assert "2/2" in text


def test_a_404_chunk_is_shown_as_not_readable(tmp_path):
    citation = Citation(marker=1, chunk_id="missing-chunk", document_id="doc-1")
    run_file, label_file, golden = label_a_run(question_count=1, citations=(citation,))
    output = StringIO()

    def missing(_chunk_id):
        raise TrelisError(404, 1004, "No readable Chunk")

    final = label_questions(
        run_file,
        golden,
        label_file,
        sample_questions(run_file.run, LabelSample(size=1, seed=1)),
        tmp_path / "labels.jsonl",
        missing,
        input_fn=ScriptedInput("y"),
        output=output,
        clock=lambda: CLOCK,
    )

    assert final.labels["q1"].labels == {"correctness": True}
    assert "[1] not readable" in output.getvalue()


def test_a_non_404_chunk_error_is_not_hidden(tmp_path):
    citation = Citation(marker=1, chunk_id="chunk-1", document_id="doc-1")
    run_file, label_file, golden = label_a_run(question_count=1, citations=(citation,))

    def broken(_chunk_id):
        raise TrelisError(500, 1000, "internal server error")

    with pytest.raises(TrelisError, match="internal server error"):
        label_questions(
            run_file,
            golden,
            label_file,
            sample_questions(run_file.run, LabelSample(size=1, seed=1)),
            tmp_path / "labels.jsonl",
            broken,
            input_fn=ScriptedInput("y"),
            output=StringIO(),
            clock=lambda: CLOCK,
        )
