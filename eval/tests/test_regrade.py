"""Tests for re-grading a kept answer run without asking its questions again."""

import json
from dataclasses import replace

import pytest
from fakes import VERSION, ScriptedJudge

from trelis_eval.ablation_run import (
    AblationRun,
    AblationRunFile,
    GoldenSetRef,
    GradeSummary,
    ManifestRef,
    QuestionResult,
    QuestionStatus,
    RetrievalConfig,
    RetrievedRecord,
    RunKind,
    RunSummary,
    grade_outcomes,
    load_ablation_run,
    write_ablation_run,
)
from trelis_eval.client import Chunk, Citation, ServerVersion, TrelisError, Usage
from trelis_eval.golden import GoldenQuestion
from trelis_eval.graders import Grade, GradeStatus, build_graders
from trelis_eval.judge_specs import default_judge_specs
from trelis_eval.metrics import mean
from trelis_eval.regrade import regrade_answer_run

NOW = "2026-11-30T00:00:00+00:00"
RUN_SHA256 = "c" * 64


def claims_reply(*claims, rationale="checked"):
    return json.dumps(
        {
            "claims": [{"claim": claim, "supported": supported} for claim, supported in claims],
            "rationale": rationale,
        }
    )


def citation(marker, chunk_id="chunk-1"):
    return Citation(marker=marker, chunk_id=chunk_id, document_id="doc-a")


def retrieved_record(chunk_id, document_id="doc-a"):
    return RetrievedRecord(
        chunk_id=chunk_id,
        document_id=document_id,
        source_id="https://example.com/a",
        score=0.9,
        scores={"dense": 0.9},
    )


def golden_by_id(*question_ids):
    return {
        question_id: GoldenQuestion(
            id=question_id,
            question=f"Question {question_id}?",
            expected_answer="An answer.",
            evidence=(),
            slices=("inference_query",),
        )
        for question_id in question_ids
    }


def scored_question(
    question_id="q1",
    answer="An answer. [1]",
    *,
    citations=(),
    retrieved=(),
    grades=None,
):
    return QuestionResult(
        id=question_id,
        slices=("inference_query",),
        status=QuestionStatus.SCORED,
        evidence=(),
        retrieved=tuple(retrieved),
        trace=(),
        metrics=None,
        latency_ms=12.5,
        answer=answer,
        citations=tuple(citations),
        finish_reason="stop",
        usage=Usage(prompt_tokens=10, completion_tokens=2, total_tokens=12),
        grades=dict(grades or {}),
    )


def skipped_question(question_id="q2"):
    return QuestionResult(
        id=question_id,
        slices=("null_query",),
        status=QuestionStatus.SKIPPED,
        evidence=(),
        retrieved=(),
        trace=(),
        metrics=None,
        latency_ms=0.0,
    )


def error_question(question_id="q3"):
    return QuestionResult(
        id=question_id,
        slices=("inference_query",),
        status=QuestionStatus.ERROR,
        evidence=(),
        retrieved=(),
        trace=(),
        metrics=None,
        latency_ms=3.0,
        error="HTTP 500 (code 1000): boom",
    )


def summary_of(name, questions):
    outcomes = grade_outcomes(questions, name)
    return GradeSummary(
        mean=mean(outcomes.scores),
        ok=len(outcomes.scores),
        grader_error=outcomes.grader_error,
        not_applicable=outcomes.not_applicable,
    )


def build_run_file(questions, *, graders=("faithfulness",), judge_model="old-judge"):
    questions = tuple(questions)
    return AblationRunFile(
        run_id="run-1",
        golden_set=GoldenSetRef(path="golden.jsonl", sha256="a" * 64, questions=len(questions)),
        manifest=ManifestRef(path="manifest.jsonl", sha256="b" * 64),
        base_url="http://trelis.test",
        harness_version="0.1.0",
        sha256=RUN_SHA256,
        run=AblationRun(
            config=RetrievalConfig(name="dense", techniques=("dense",)),
            top_k=10,
            started_at="2026-01-01T00:00:00+00:00",
            finished_at="2026-01-01T00:01:00+00:00",
            questions=questions,
            summary=RunSummary(
                recall_at_5=None,
                recall_at_10=None,
                mrr=None,
                ndcg_at_10=None,
                scored=sum(question.status is QuestionStatus.SCORED for question in questions),
                skipped=sum(question.status is QuestionStatus.SKIPPED for question in questions),
                error=sum(question.status is QuestionStatus.ERROR for question in questions),
                latency_p50=None,
                latency_p95=None,
                grades={name: summary_of(name, questions) for name in graders},
            ),
            kind=RunKind.ANSWER,
            judge_model=judge_model,
            graders=tuple(graders),
            server=ServerVersion.from_json(VERSION),
        ),
    )


def chunk(chunk_id, content="The mission launched in 2024."):
    return Chunk(
        id=chunk_id,
        document_id="doc-a",
        seq=0,
        content=content,
        context_header="# Header",
    )


def fetcher(chunks):
    seen = []

    def fetch(chunk_id):
        seen.append(chunk_id)
        if chunk_id not in chunks:
            raise TrelisError(404, None, "chunk not found")
        return chunks[chunk_id]

    return fetch, seen


def regrade(run_file, graders, fetch, *, golden_ids, concurrency=1):
    return regrade_answer_run(
        run_file,
        golden_by_id(*golden_ids),
        graders,
        fetch,
        judge_model="new-judge",
        regraded_from="dense.jsonl",
        concurrency=concurrency,
        now=lambda: NOW,
    )


def json_lines(path):
    return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]


def without(record, *names):
    return {name: value for name, value in record.items() if name not in names}


def test_regrade_replaces_the_selected_grade_and_keeps_the_other(tmp_path):
    old_faithfulness = Grade(score=0.0, rationale="old judgement", status=GradeStatus.OK)
    correctness = Grade(score=1.0, rationale="normalized match", status=GradeStatus.OK)
    question = scored_question(
        citations=(citation(1),),
        retrieved=(retrieved_record("chunk-1"),),
        grades={"correctness": correctness, "faithfulness": old_faithfulness},
    )
    run_file = build_run_file([question], graders=("correctness", "faithfulness"))
    judge = ScriptedJudge(claims_reply(("An answer.", True)))
    fetch, seen = fetcher({"chunk-1": chunk("chunk-1")})

    regraded, count = regrade(
        run_file,
        build_graders(["faithfulness"], judge),
        fetch,
        golden_ids=["q1"],
    )

    assert count == 1
    assert seen == ["chunk-1"]
    assert regraded.regraded_at == NOW
    assert regraded.regraded_from == "dense.jsonl"
    assert regraded.regraded_from_sha256 == RUN_SHA256
    assert regraded.run.judge_model == "new-judge"
    assert regraded.run.graders == ("correctness", "faithfulness")
    assert regraded.run.grader_versions == {"correctness": 1, "faithfulness": 2}
    result = regraded.run.questions[0]
    assert result.grades["faithfulness"].score == 1.0
    assert result.grades["correctness"] == correctness
    assert result.answer == question.answer
    assert result.citations == question.citations
    assert result.usage == question.usage
    assert regraded.run.summary.grades["faithfulness"] == GradeSummary(
        mean=1.0, ok=1, grader_error=0, not_applicable=0
    )
    assert regraded.run.summary.grades["correctness"] == run_file.run.summary.grades["correctness"]


def test_a_regraded_file_differs_only_in_its_grades_and_header_note(tmp_path):
    question = scored_question(
        citations=(citation(1),),
        retrieved=(retrieved_record("chunk-1"),),
        grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
    )
    run_file = build_run_file([question])
    input_path = tmp_path / "dense.jsonl"
    write_ablation_run(input_path, run_file)
    judge = ScriptedJudge(claims_reply(("An answer.", True)))
    fetch, _ = fetcher({"chunk-1": chunk("chunk-1")})

    regraded, _ = regrade(
        run_file, build_graders(["faithfulness"], judge), fetch, golden_ids=["q1"]
    )
    output_path = tmp_path / "regraded.jsonl"
    write_ablation_run(output_path, regraded)

    original = json_lines(input_path)
    output = json_lines(output_path)
    note = (
        "judge_model",
        "regraded_at",
        "regraded_from",
        "regraded_from_sha256",
        "grader_versions",
        "grader_fingerprints",
    )
    assert without(output[0], *note) == without(original[0], *note)
    assert without(output[1], "grades") == without(original[1], "grades")
    assert without(output[-1], "grades") == without(original[-1], "grades")
    assert original[1]["grades"] != output[1]["grades"]


def test_a_regraded_version_3_file_keeps_the_server_and_response_models(tmp_path):
    question = scored_question(
        citations=(citation(1),),
        retrieved=(retrieved_record("chunk-1"),),
        grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
    )
    run_file = build_run_file([question])
    changed = {**VERSION, "revision": "e4f5a6b"}
    run_file = replace(
        run_file,
        run=replace(
            run_file.run,
            response_models={"chat": ("gpt-4o-2024-08-06",)},
            invalid_reason="server changed mid-run: revision a1b2c3d -> e4f5a6b",
            server_end=ServerVersion.from_json(changed),
        ),
    )
    judge = ScriptedJudge(claims_reply(("An answer.", True)))
    fetch, _ = fetcher({"chunk-1": chunk("chunk-1")})

    regraded, _ = regrade(
        run_file, build_graders(["faithfulness"], judge), fetch, golden_ids=["q1"]
    )
    output_path = tmp_path / "regraded.jsonl"
    write_ablation_run(output_path, regraded)

    loaded = load_ablation_run(output_path)
    assert loaded.run.server == run_file.run.server
    assert loaded.run.server_end == run_file.run.server_end
    assert loaded.run.response_models == {"chat": ("gpt-4o-2024-08-06",)}
    assert loaded.run.invalid_reason == run_file.run.invalid_reason
    header = json_lines(output_path)[0]
    assert header["server"] == VERSION
    assert header["server_end"] == changed


def test_regrading_a_version_2_run_writes_a_version_5_file_without_a_server(tmp_path):
    question = scored_question(
        citations=(citation(1),),
        retrieved=(retrieved_record("chunk-1"),),
        grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
    )
    input_path = tmp_path / "v2.jsonl"
    write_ablation_run(input_path, build_run_file([question]))
    records = json_lines(input_path)
    for record in records:
        record["schema_version"] = 2
    for name in (
        "server",
        "server_end",
        "response_models",
        "invalid_reason",
        "grader_fingerprints",
        "variant",
    ):
        records[0].pop(name, None)
    input_path.write_text(
        "\n".join(json.dumps(record) for record in records) + "\n", encoding="utf-8"
    )
    run_file = load_ablation_run(input_path)
    assert run_file.run.server is None

    judge = ScriptedJudge(claims_reply(("An answer.", True)))
    fetch, _ = fetcher({"chunk-1": chunk("chunk-1")})
    regraded, count = regrade(
        run_file, build_graders(["faithfulness"], judge), fetch, golden_ids=["q1"]
    )
    output_path = tmp_path / "regraded.jsonl"
    write_ablation_run(output_path, regraded)

    loaded = load_ablation_run(output_path)
    assert count == 1
    assert loaded.run.server is None
    assert loaded.run.server_end is None
    assert loaded.run.response_models == {}
    assert loaded.run.invalid_reason is None
    assert loaded.run.grader_fingerprints == {
        "faithfulness": default_judge_specs()["faithfulness"].fingerprint
    }
    output = json_lines(output_path)
    assert {record["schema_version"] for record in output} == {5}
    assert output[0]["server"] is None
    assert output[0]["response_models"] == {}
    assert "server_end" not in output[0]
    assert "invalid_reason" not in output[0]
    assert output[0]["regraded_from"] == "dense.jsonl"
    assert output[1]["grades"]["faithfulness"]["score"] == 1.0


def test_an_unanswered_question_is_copied_through_unchanged():
    good = scored_question(
        "q1", answer="An answer.", grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)}
    )
    skipped = skipped_question("q2")
    error = error_question("q3")
    run_file = build_run_file([good, skipped, error])
    judge = ScriptedJudge(claims_reply(("An answer.", True)))
    fetch, seen = fetcher({})

    regraded, count = regrade(
        run_file, build_graders(["faithfulness"], judge), fetch, golden_ids=["q1"]
    )

    assert count == 1
    assert seen == []
    assert regraded.run.questions[1] == skipped
    assert regraded.run.questions[2] == error
    assert len(judge.prompts) == 1


def test_a_cited_chunk_that_cannot_be_fetched_is_a_grader_error_and_the_run_continues():
    missing = scored_question(
        "q1",
        citations=(citation(1, "gone"),),
        retrieved=(retrieved_record("gone"),),
        grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
    )
    good = scored_question(
        "q2",
        citations=(citation(1),),
        retrieved=(retrieved_record("chunk-1"),),
        grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
    )
    run_file = build_run_file([missing, good])
    judge = ScriptedJudge(claims_reply(("An answer.", True)))
    fetch, seen = fetcher({"chunk-1": chunk("chunk-1")})

    regraded, count = regrade(
        run_file,
        build_graders(["faithfulness"], judge),
        fetch,
        golden_ids=["q1", "q2"],
        concurrency=2,
    )

    assert count == 2
    assert sorted(seen) == ["chunk-1", "gone"]
    failed = regraded.run.questions[0].grades["faithfulness"]
    assert failed.status is GradeStatus.GRADER_ERROR
    assert failed.score is None
    assert "could not be fetched" in failed.rationale
    assert "[1]" in failed.rationale
    assert "gone" in failed.rationale
    assert regraded.run.questions[1].grades["faithfulness"].status is GradeStatus.OK
    assert len(judge.prompts) == 1


def test_a_citation_outside_the_stored_retrieved_chunks_is_a_grader_error():
    question = scored_question(
        citations=(citation(1, "elsewhere"),),
        grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
    )
    run_file = build_run_file([question])
    judge = ScriptedJudge("must not be asked")

    def should_not_fetch(chunk_id):
        pytest.fail(f"a citation outside the run's retrieved Chunks is not fetched: {chunk_id}")

    regraded, _ = regrade(
        run_file,
        build_graders(["faithfulness"], judge),
        should_not_fetch,
        golden_ids=["q1"],
    )

    grade = regraded.run.questions[0].grades["faithfulness"]
    assert grade.status is GradeStatus.GRADER_ERROR
    assert grade.score is None
    assert grade.rationale == "citation [1] does not name a retrieved Chunk"
    assert judge.prompts == []


def test_correctness_is_regraded_without_fetching_cited_chunks():
    question = scored_question(
        answer="An answer.",
        citations=(citation(1),),
        retrieved=(retrieved_record("chunk-1"),),
        grades={"correctness": Grade(0.0, "old", GradeStatus.OK)},
    )
    run_file = build_run_file([question], graders=("correctness",))
    judge = ScriptedJudge("must not be asked")

    def should_not_fetch(chunk_id):
        pytest.fail(f"correctness does not read Chunk {chunk_id}")

    regraded, _ = regrade(
        run_file,
        build_graders(["correctness"], judge),
        should_not_fetch,
        golden_ids=["q1"],
    )

    assert regraded.run.questions[0].grades["correctness"].score == 1.0
    assert judge.prompts == []


def test_a_regraded_header_round_trips_and_needs_every_note_field(tmp_path):
    question = scored_question(
        citations=(citation(1),),
        retrieved=(retrieved_record("chunk-1"),),
        grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
    )
    run_file = build_run_file([question])
    judge = ScriptedJudge(claims_reply(("An answer.", True)))
    fetch, _ = fetcher({"chunk-1": chunk("chunk-1")})
    regraded, _ = regrade(
        run_file, build_graders(["faithfulness"], judge), fetch, golden_ids=["q1"]
    )
    path = tmp_path / "regraded.jsonl"
    write_ablation_run(path, regraded)

    loaded = load_ablation_run(path)

    assert loaded.regraded_at == NOW
    assert loaded.regraded_from == "dense.jsonl"
    assert loaded.regraded_from_sha256 == RUN_SHA256
    assert loaded.run.judge_model == "new-judge"
    assert loaded.run.grader_versions == {"faithfulness": 2}

    lines = path.read_text(encoding="utf-8").splitlines()
    header = json.loads(lines[0])
    del header["regraded_from_sha256"]
    lines[0] = json.dumps(header)
    broken = tmp_path / "broken.jsonl"
    broken.write_text("\n".join(lines) + "\n", encoding="utf-8")

    with pytest.raises(ValueError, match="regraded_from_sha256"):
        load_ablation_run(broken)
