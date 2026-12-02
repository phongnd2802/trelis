"""Tests for the trelis-eval command line."""

import json
from dataclasses import replace
from pathlib import Path

import httpx
import pytest
from fakes import VERSION, AnswerServer, VersionResponder, serving_version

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
    Usage,
    file_sha256,
    grade_outcomes,
    write_ablation_run,
)
from trelis_eval.cli import DEFAULT_PRICES, CliError, _open_judges, main
from trelis_eval.client import Citation, ServerVersion
from trelis_eval.golden import (
    Evidence,
    GoldenQuestion,
    load_golden_set,
    write_golden_set,
)
from trelis_eval.graders import Grade, GradeStatus
from trelis_eval.judge_specs import default_judge_specs
from trelis_eval.metrics import mean
from trelis_eval.model_proxy import (
    Fixture,
    FixtureError,
    FixtureStore,
    RecordedResponse,
)

FIXTURES = Path(__file__).parent / "fixtures"


def line(question_id, slices):
    return json.dumps(
        {
            "id": question_id,
            "question": "Who?",
            "expected_answer": "A",
            "evidence": [],
            "slices": slices,
        }
    )


def test_golden_validate_prints_the_count_and_slice_counts(tmp_path, capsys):
    path = tmp_path / "golden.jsonl"
    path.write_text(
        "\n".join(
            [
                line("q1", ["comparison_query", "hops-1"]),
                line("q2", ["comparison_query", "hops-2"]),
            ]
        )
        + "\n",
        encoding="utf-8",
    )

    assert main(["golden", "validate", str(path)]) == 0

    output = capsys.readouterr().out
    assert "2 questions" in output
    assert "comparison_query: 2" in output
    assert "hops-1: 1" in output


def test_golden_validate_prints_errors_and_exits_one(tmp_path, capsys):
    path = tmp_path / "golden.jsonl"
    path.write_text(
        json.dumps({"id": "q1", "question": "Who?", "expected_answer": "A", "evidence": []}) + "\n",
        encoding="utf-8",
    )

    assert main(["golden", "validate", str(path)]) == 1

    error = capsys.readouterr().err
    assert f"{path}:1:" in error
    assert "missing field 'slices'" in error


class IngestServer:
    """A MockTransport handler that accepts uploads and completes each Document."""

    def __init__(self, final_status="completed"):
        self.final_status = final_status
        self.document_ids = []
        self.uploads = []

    def __call__(self, request):
        if request.method == "POST":
            document_id = f"doc-{len(self.document_ids) + 1}"
            self.document_ids.append(document_id)
            self.uploads.append(request.content)
            return self._document(document_id, "pending")
        document_id = request.url.path.rsplit("/", 1)[-1]
        return self._document(document_id, self.final_status)

    @staticmethod
    def _document(document_id, status):
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {
                    "id": document_id,
                    "title": "ignored",
                    "file_name": "ignored.md",
                    "parse_status": status,
                    "parse_error": "parse: broken" if status == "failed" else "",
                },
            },
        )


class FlakyServer:
    """Fails the first upload and keeps one accepted Document's poll failing."""

    def __init__(self):
        self.posts = 0
        self.document_ids = []

    def __call__(self, request):
        if request.method == "POST":
            self.posts += 1
            if self.posts == 1:
                return self._error()
            document_id = f"doc-{len(self.document_ids) + 1}"
            self.document_ids.append(document_id)
            return IngestServer._document(document_id, "pending")
        document_id = request.url.path.rsplit("/", 1)[-1]
        if document_id == "doc-1":
            return self._error()
        return IngestServer._document(document_id, "completed")

    @staticmethod
    def _error():
        return httpx.Response(
            500,
            json={"success": False, "error": {"code": 1000, "message": "boom"}},
        )


def run_ingest(tmp_path, monkeypatch, transport, *extra):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    golden_out = tmp_path / "subset-golden.jsonl"
    manifest_out = tmp_path / "manifest.jsonl"
    code = main(
        [
            "multihop",
            "ingest",
            "--data-dir",
            str(FIXTURES),
            "--questions",
            "2",
            "--extra-docs",
            "1",
            "--seed",
            "7",
            "--principals",
            "alice,bob",
            "--golden-out",
            str(golden_out),
            "--manifest-out",
            str(manifest_out),
            "--poll-interval",
            "0",
            "--timeout",
            "5",
            *extra,
        ],
        transport=transport,
    )
    return code, golden_out, manifest_out


def test_multihop_ingest_writes_the_subset_golden_set_and_manifest(tmp_path, monkeypatch, capsys):
    server = IngestServer()

    code, golden_out, manifest_out = run_ingest(tmp_path, monkeypatch, httpx.MockTransport(server))

    assert code == 0
    golden = load_golden_set(golden_out)
    assert [question.id for question in golden] == ["mhr-0000", "mhr-0001"]
    manifest = [json.loads(line) for line in manifest_out.read_text(encoding="utf-8").splitlines()]
    assert [record["source_id"] for record in manifest] == [
        "https://example.com/alpha",
        "https://example.com/beta",
        "https://example.com/gamma",
        "https://example.com/delta",
    ]
    assert [record["document_id"] for record in manifest] == [
        "doc-1",
        "doc-2",
        "doc-3",
        "doc-4",
    ]
    assert {record["status"] for record in manifest} == {"completed"}
    assert all(b"alice,bob" in upload for upload in server.uploads)
    output = capsys.readouterr().out
    assert "completed=4" in output
    assert "failed=0" in output


def test_multihop_ingest_exits_one_when_a_document_fails(tmp_path, monkeypatch, capsys):
    server = IngestServer(final_status="failed")

    code, _, manifest_out = run_ingest(tmp_path, monkeypatch, httpx.MockTransport(server))

    assert code == 1
    manifest = [json.loads(line) for line in manifest_out.read_text(encoding="utf-8").splitlines()]
    assert {record["status"] for record in manifest} == {"failed"}
    assert {record["error"] for record in manifest} == {"parse: broken"}
    assert "failed=4" in capsys.readouterr().out


def test_multihop_ingest_writes_outputs_when_requests_fail(tmp_path, monkeypatch, capsys):
    server = FlakyServer()

    code, golden_out, manifest_out = run_ingest(
        tmp_path, monkeypatch, httpx.MockTransport(server), "--timeout", "0"
    )

    assert code == 1
    assert len(load_golden_set(golden_out)) == 2
    manifest = [json.loads(line) for line in manifest_out.read_text(encoding="utf-8").splitlines()]
    assert [record["status"] for record in manifest] == [
        "error",
        "timeout",
        "completed",
        "completed",
    ]
    assert manifest[0]["document_id"] is None
    assert "HTTP 500" in manifest[0]["error"]
    assert "HTTP 500" in manifest[1]["error"]
    output = capsys.readouterr().out
    assert "completed=2" in output
    assert "error=1" in output
    assert "timeout=1" in output


def test_multihop_ingest_requires_an_api_key(tmp_path, monkeypatch, capsys):
    monkeypatch.delenv("TRELIS_API_KEY", raising=False)

    def should_not_be_called(request):
        pytest.fail("the client was called without an API key")

    code = main(
        [
            "multihop",
            "ingest",
            "--data-dir",
            str(FIXTURES),
            "--questions",
            "1",
        ],
        transport=httpx.MockTransport(should_not_be_called),
    )

    assert code != 0
    assert "TRELIS_API_KEY is not set" in capsys.readouterr().err


def test_multihop_golden_writes_the_full_golden_set(tmp_path, capsys):
    out = tmp_path / "golden.jsonl"

    assert main(["multihop", "golden", "--data-dir", str(FIXTURES), "--out", str(out)]) == 0

    assert len(load_golden_set(out)) == 4
    assert "4 Golden questions" in capsys.readouterr().out


def test_multihop_ingest_stratified_uses_the_sample_and_its_evidence(tmp_path, monkeypatch, capsys):
    server = IngestServer()

    code, golden_out, manifest_out = run_ingest(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(server),
        "--sample",
        "stratified",
    )

    assert code == 0
    golden = load_golden_set(golden_out)
    assert [question.id for question in golden] == ["mhr-0000", "mhr-0001"]
    manifest = [json.loads(line) for line in manifest_out.read_text(encoding="utf-8").splitlines()]
    assert "https://example.com/alpha" in {record["source_id"] for record in manifest}
    assert "https://example.com/beta" in {record["source_id"] for record in manifest}
    assert "4" in capsys.readouterr().out


def retrieval_question(question_id, source_ids):
    return GoldenQuestion(
        id=question_id,
        question=f"Question {question_id}?",
        expected_answer="An answer.",
        evidence=tuple(Evidence(source_id=source_id, fact="f") for source_id in source_ids),
        slices=("inference_query", "hops-1"),
    )


def retrieval_chunk(document_id, chunk_id):
    return {
        "chunk_id": chunk_id,
        "document_id": document_id,
        "seq": 0,
        "content": "The retrieved content.",
        "context_header": "# Header",
        "score": 0.9,
        "scores": {"dense": 0.9},
    }


class RetrievalServer:
    """A MockTransport handler for POST /retrieve and GET /version."""

    def __init__(
        self,
        results_by_query,
        *,
        failing_queries=(),
        failure_status=400,
        trace=(),
        versions=(VERSION,),
    ):
        self.results_by_query = results_by_query
        self.failing_queries = set(failing_queries)
        self.failure_status = failure_status
        self.trace = list(trace)
        self.version = VersionResponder(versions)
        self.requests = []

    def __call__(self, request):
        if request.url.path == "/version":
            return self.version(request)
        body = json.loads(request.content)
        self.requests.append(body)
        if body["query"] in self.failing_queries:
            code = 1010 if self.failure_status == 400 else 1000
            return httpx.Response(
                self.failure_status,
                json={
                    "success": False,
                    "error": {"code": code, "message": "request failed", "details": None},
                },
            )
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {
                    "results": self.results_by_query.get(body["query"], []),
                    "trace": self.trace,
                },
            },
        )


def write_retrieval_inputs(tmp_path, questions, records):
    golden_path = tmp_path / "golden.jsonl"
    write_golden_set(golden_path, questions)
    manifest_path = tmp_path / "manifest.jsonl"
    manifest_path.write_text(
        ("\n".join(json.dumps(record) for record in records) + "\n") if records else "",
        encoding="utf-8",
    )
    return golden_path, manifest_path


def completed_record(source_id, document_id):
    return {
        "source_id": source_id,
        "document_id": document_id,
        "file_name": "a.md",
        "status": "completed",
        "duplicate": False,
        "error": "",
    }


def run_retrieval(tmp_path, monkeypatch, transport, *extra):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    questions = [
        retrieval_question("mhr-0000", ["https://example.com/a"]),
        retrieval_question("mhr-0001", ["https://example.com/a"]),
    ]
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        questions,
        [completed_record("https://example.com/a", "doc-a")],
    )
    out_dir = tmp_path / "runs"
    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(out_dir),
            "--run-id",
            "20260101T000000Z",
            "--model-mode",
            "passthrough",
            *extra,
        ],
        transport=transport,
    )
    return code, out_dir


def test_retrieval_run_writes_one_file_per_config_under_one_run_id(tmp_path, monkeypatch, capsys):
    server = RetrievalServer(
        {
            "Question mhr-0000?": [retrieval_chunk("doc-a", "chunk-1")],
            "Question mhr-0001?": [retrieval_chunk("doc-a", "chunk-2")],
        }
    )

    code, out_dir = run_retrieval(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(server),
        "--config",
        "dense",
        "--config",
        "bm25+dense",
    )

    assert code == 0
    run_dir = out_dir / "20260101T000000Z"
    assert sorted(path.name for path in run_dir.iterdir()) == [
        "bm25+dense.jsonl",
        "dense.jsonl",
    ]
    lines = [
        json.loads(line)
        for line in (run_dir / "dense.jsonl").read_text(encoding="utf-8").splitlines()
    ]
    assert lines[0]["run_id"] == "20260101T000000Z"
    assert lines[0]["config"] == {"name": "dense", "techniques": ["dense"]}
    assert lines[0]["model_mode"] == "passthrough"
    assert lines[0]["golden_set"]["questions"] == 2
    assert lines[-1]["counts"] == {"scored": 2, "skipped": 0, "error": 0}
    assert "test-key" not in (run_dir / "dense.jsonl").read_text(encoding="utf-8")
    output = capsys.readouterr().out
    assert "dense: scored=2 skipped=0 error=0" in output
    assert "bm25+dense: scored=2 skipped=0 error=0" in output
    assert str(run_dir / "dense.jsonl") in output
    assert str(run_dir / "bm25+dense.jsonl") in output


def test_retrieval_run_defaults_to_one_dense_config(tmp_path, monkeypatch):
    server = RetrievalServer(
        {
            "Question mhr-0000?": [retrieval_chunk("doc-a", "chunk-1")],
            "Question mhr-0001?": [retrieval_chunk("doc-a", "chunk-2")],
        }
    )

    code, out_dir = run_retrieval(tmp_path, monkeypatch, httpx.MockTransport(server))

    assert code == 0
    assert [path.name for path in (out_dir / "20260101T000000Z").iterdir()] == ["dense.jsonl"]


def test_retrieval_run_asks_a_principal_question_with_its_key(tmp_path, monkeypatch):
    monkeypatch.setenv("TRELIS_API_KEY", "default-key")
    monkeypatch.setenv("TRELIS_EVAL_KEY_ALICE", "alice-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    question = replace(retrieval_question("mhr-0000", ["https://example.com/a"]), principal="alice")
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        [question],
        [completed_record("https://example.com/a", "doc-a")],
    )
    headers = []

    def handler(request):
        headers.append(request.headers["Authorization"])
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {"results": [retrieval_chunk("doc-a", "chunk-1")], "trace": []},
            },
        )

    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(tmp_path / "runs"),
            "--run-id",
            "20260101T000000Z",
            "--model-mode",
            "passthrough",
            "--config",
            "dense",
        ],
        transport=httpx.MockTransport(serving_version(handler)),
    )

    assert code == 0
    assert headers == ["Bearer alice-key"]


def test_a_missing_principal_key_fails_before_any_request(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "default-key")
    monkeypatch.delenv("TRELIS_EVAL_KEY_ALICE", raising=False)
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    question = replace(retrieval_question("mhr-0000", ["https://example.com/a"]), principal="alice")
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        [question],
        [completed_record("https://example.com/a", "doc-a")],
    )

    def handler(request):
        pytest.fail("no request may run without the Principal's key")

    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(tmp_path / "runs"),
            "--run-id",
            "20260101T000000Z",
            "--model-mode",
            "passthrough",
            "--config",
            "dense",
        ],
        transport=httpx.MockTransport(handler),
    )

    assert code == 1
    assert "TRELIS_EVAL_KEY_ALICE" in capsys.readouterr().err


def test_retrieval_run_records_the_model_mode_from_the_environment(tmp_path, monkeypatch):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    monkeypatch.setenv("TRELIS_EVAL_MODEL_MODE", "replay")
    server = RetrievalServer(
        {
            "Question mhr-0000?": [retrieval_chunk("doc-a", "chunk-1")],
            "Question mhr-0001?": [retrieval_chunk("doc-a", "chunk-2")],
        }
    )
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        [
            retrieval_question("mhr-0000", ["https://example.com/a"]),
            retrieval_question("mhr-0001", ["https://example.com/a"]),
        ],
        [completed_record("https://example.com/a", "doc-a")],
    )
    out_dir = tmp_path / "runs"

    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(out_dir),
            "--run-id",
            "20260101T000000Z",
        ],
        transport=httpx.MockTransport(server),
    )

    assert code == 0
    header = json.loads(
        (out_dir / "20260101T000000Z" / "dense.jsonl").read_text(encoding="utf-8").splitlines()[0]
    )
    assert header["model_mode"] == "replay"


def test_a_retrieval_run_needs_a_model_mode_before_any_request(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.delenv("TRELIS_EVAL_MODEL_MODE", raising=False)
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        [retrieval_question("mhr-0000", ["https://example.com/a"])],
        [completed_record("https://example.com/a", "doc-a")],
    )

    def should_not_be_called(request):
        pytest.fail("a missing model mode must fail before any request")

    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(tmp_path / "runs"),
        ],
        transport=httpx.MockTransport(should_not_be_called),
    )

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "--model-mode" in error
    assert "TRELIS_EVAL_MODEL_MODE" in error
    assert len(error.splitlines()) == 1


def test_an_answer_run_needs_a_model_mode_before_any_request(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.delenv("TRELIS_EVAL_MODEL_MODE", raising=False)
    set_judge_env(monkeypatch)
    argv = answer_arguments(tmp_path)
    model_mode_at = argv.index("--model-mode")
    del argv[model_mode_at : model_mode_at + 2]

    def should_not_be_called(request):
        pytest.fail("a missing model mode must fail before any request")

    code = main(argv, transport=httpx.MockTransport(should_not_be_called))

    assert code == 1
    error = capsys.readouterr().err
    assert "--model-mode" in error
    assert "TRELIS_EVAL_MODEL_MODE" in error


def test_retrieval_run_rejects_bad_config_syntax_before_calling_trelis(
    tmp_path, monkeypatch, capsys
):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        [retrieval_question("mhr-0000", ["https://example.com/a"])],
        [completed_record("https://example.com/a", "doc-a")],
    )

    def should_not_be_called(request):
        pytest.fail("a malformed --config must fail before any request")

    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(tmp_path / "runs"),
            "--model-mode",
            "passthrough",
            "--config",
            "dense+",
        ],
        transport=httpx.MockTransport(should_not_be_called),
    )

    assert code == 1
    assert "invalid retrieval config" in capsys.readouterr().err


def test_retrieval_run_rejects_two_configs_with_the_same_canonical_name(
    tmp_path, monkeypatch, capsys
):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        [retrieval_question("mhr-0000", ["https://example.com/a"])],
        [completed_record("https://example.com/a", "doc-a")],
    )

    def should_not_be_called(request):
        pytest.fail("duplicate configs must fail before any request")

    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(tmp_path / "runs"),
            "--model-mode",
            "passthrough",
            "--config",
            "dense+bm25",
            "--config",
            "bm25+dense",
        ],
        transport=httpx.MockTransport(should_not_be_called),
    )

    assert code == 1
    assert "more than once" in capsys.readouterr().err


def test_retrieval_run_exits_one_when_no_question_was_scored(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        [
            GoldenQuestion(
                id="mhr-0000",
                question="Unanswerable?",
                expected_answer="Insufficient information.",
                evidence=(),
                slices=("null_query", "hops-0"),
            )
        ],
        [],
    )
    out_dir = tmp_path / "runs"

    def should_not_be_called(request):
        pytest.fail("a null query needs no request")

    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(out_dir),
            "--run-id",
            "run-1",
            "--model-mode",
            "passthrough",
        ],
        transport=httpx.MockTransport(serving_version(should_not_be_called)),
    )

    assert code == 1
    lines = [
        json.loads(line)
        for line in (out_dir / "run-1" / "dense.jsonl").read_text(encoding="utf-8").splitlines()
    ]
    assert lines[1]["status"] == "skipped"
    assert lines[-1]["counts"] == {"scored": 0, "skipped": 1, "error": 0}
    assert "scored=0 skipped=1 error=0" in capsys.readouterr().out


def test_retrieval_run_exits_zero_and_prints_the_first_question_error(
    tmp_path, monkeypatch, capsys
):
    server = RetrievalServer(
        {"Question mhr-0000?": [retrieval_chunk("doc-a", "chunk-1")]},
        failing_queries={"Question mhr-0001?"},
        failure_status=500,
    )

    code, out_dir = run_retrieval(tmp_path, monkeypatch, httpx.MockTransport(server))

    assert code == 0
    lines = [
        json.loads(line)
        for line in (out_dir / "20260101T000000Z" / "dense.jsonl")
        .read_text(encoding="utf-8")
        .splitlines()
    ]
    assert lines[2]["status"] == "error"
    assert "HTTP 500" in lines[2]["error"]
    assert lines[-1]["counts"] == {"scored": 1, "skipped": 0, "error": 1}
    output = capsys.readouterr().out
    assert "error=1" in output
    assert "first_error=" in output
    assert "HTTP 500" in output


@pytest.mark.parametrize("top_k", ["0", "9", "101"])
def test_retrieval_run_requires_top_k_between_10_and_100(tmp_path, monkeypatch, capsys, top_k):
    def should_not_be_called(request):
        pytest.fail("an invalid top_k must fail before any request")

    code, _ = run_retrieval(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(should_not_be_called),
        "--top-k",
        top_k,
    )

    assert code == 1
    assert "between 10 and 100" in capsys.readouterr().err


def test_retrieval_run_refuses_to_overwrite_an_existing_results_file(tmp_path, monkeypatch, capsys):
    existing = tmp_path / "runs" / "20260101T000000Z" / "dense.jsonl"
    existing.parent.mkdir(parents=True)
    existing.write_text("earlier run\n", encoding="utf-8")

    def should_not_be_called(request):
        pytest.fail("an existing results file must fail before any request")

    code, _ = run_retrieval(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(should_not_be_called),
    )

    assert code == 1
    assert str(existing) in capsys.readouterr().err
    assert existing.read_text(encoding="utf-8") == "earlier run\n"


def test_retrieval_run_aborts_one_config_and_continues_with_the_next(tmp_path, monkeypatch, capsys):
    requests = []

    def handler(request):
        body = json.loads(request.content)
        requests.append(body)
        if "bm25" in body["retrieval_config"]["techniques"]:
            return httpx.Response(
                400,
                json={
                    "success": False,
                    "error": {
                        "code": 1010,
                        "message": 'retrieval technique "bm25" is not implemented',
                        "details": None,
                    },
                },
            )
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {
                    "results": [retrieval_chunk("doc-a", f"chunk-{len(requests)}")],
                    "trace": [],
                },
            },
        )

    code, out_dir = run_retrieval(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(serving_version(handler)),
        "--config",
        "bm25",
        "--config",
        "dense",
    )

    assert code == 1
    run_dir = out_dir / "20260101T000000Z"
    assert [path.name for path in run_dir.iterdir()] == ["dense.jsonl"]
    output = capsys.readouterr().out
    assert "config bm25: aborted:" in output
    assert "dense: scored=2 skipped=0 error=0" in output
    assert len(requests) == 3


def test_retrieval_run_aborts_a_config_after_repeated_question_errors(
    tmp_path, monkeypatch, capsys
):
    requests = []

    def handler(request):
        body = json.loads(request.content)
        requests.append(body)
        return httpx.Response(
            502,
            json={
                "success": False,
                "error": {
                    "code": 1012,
                    "message": "the rerank model provider rejected the call (HTTP 402)",
                    "details": None,
                },
            },
        )

    code, out_dir = run_retrieval(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(serving_version(handler)),
        "--max-consecutive-errors",
        "2",
    )

    assert code == 1
    assert not (out_dir / "20260101T000000Z" / "dense.jsonl").exists()
    output = capsys.readouterr().out
    assert "config dense: aborted: 2 consecutive question errors; last: HTTP 502" in output
    assert len(requests) == 2


def test_retrieval_run_refuses_an_estimating_server(tmp_path, monkeypatch, capsys):
    def should_not_be_called(request):
        raise AssertionError(f"request after the tokenizer refusal: {request.url}")

    estimating = {**VERSION, "tokenizer": {"name": "estimate"}}
    code, out_dir = run_retrieval(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(serving_version(should_not_be_called, (estimating,))),
        "--config",
        "dense",
    )

    assert code == 1
    assert not (out_dir / "20260101T000000Z" / "dense.jsonl").exists()
    output = capsys.readouterr().out
    assert output.count("aborted:") == 1
    assert "the server was built without the real tokenizer" in output
    assert "-tags hftokenizers" in output


def test_retrieval_run_zero_max_consecutive_errors_keeps_the_question_errors(
    tmp_path, monkeypatch, capsys
):
    def handler(request):
        return httpx.Response(
            502,
            json={
                "success": False,
                "error": {
                    "code": 1012,
                    "message": "the rerank model provider rejected the call (HTTP 402)",
                    "details": None,
                },
            },
        )

    code, out_dir = run_retrieval(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(serving_version(handler)),
        "--max-consecutive-errors",
        "0",
    )

    assert code == 1
    path = out_dir / "20260101T000000Z" / "dense.jsonl"
    assert path.exists()
    summary = json.loads(path.read_text(encoding="utf-8").splitlines()[-1])
    assert summary["counts"]["error"] == 2
    output = capsys.readouterr().out
    assert "aborted" not in output


def test_retrieval_run_passes_request_timeout_and_concurrency(tmp_path, monkeypatch):
    import trelis_eval.cli as cli

    seen = {}
    real_client = cli.TrelisClient

    def spy_client(*args, **kwargs):
        seen["timeout"] = kwargs.get("timeout")
        return real_client(*args, **kwargs)

    monkeypatch.setattr(cli, "TrelisClient", spy_client)
    server = RetrievalServer({"Question mhr-0000?": [retrieval_chunk("doc-a", "chunk-1")]})

    code, out_dir = run_retrieval(
        tmp_path,
        monkeypatch,
        httpx.MockTransport(server),
        "--request-timeout",
        "90",
        "--concurrency",
        "3",
    )

    assert code == 0
    assert seen["timeout"] == 90.0
    header = json.loads(
        (out_dir / "20260101T000000Z" / "dense.jsonl").read_text(encoding="utf-8").splitlines()[0]
    )
    assert header["concurrency"] == 3


def test_retrieval_run_defaults_to_a_120s_request_timeout_and_one_request_at_a_time(
    tmp_path, monkeypatch
):
    import trelis_eval.cli as cli

    seen = {}
    real_client = cli.TrelisClient

    def spy_client(*args, **kwargs):
        seen["timeout"] = kwargs.get("timeout")
        return real_client(*args, **kwargs)

    monkeypatch.setattr(cli, "TrelisClient", spy_client)
    code, out_dir = run_retrieval(tmp_path, monkeypatch, httpx.MockTransport(RetrievalServer({})))

    assert code == 0
    assert seen["timeout"] == 120.0
    header = json.loads(
        (out_dir / "20260101T000000Z" / "dense.jsonl").read_text(encoding="utf-8").splitlines()[0]
    )
    assert header["concurrency"] == 1


def answer_arguments(tmp_path, *extra):
    """Write the two-answer Golden Set inputs and return the answer-run argv."""
    questions = [
        retrieval_question("mhr-0000", ["https://example.com/a"]),
        retrieval_question("mhr-0001", ["https://example.com/a"]),
    ]
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        questions,
        [completed_record("https://example.com/a", "doc-a")],
    )
    return [
        "answer",
        "run",
        "--golden",
        str(golden_path),
        "--manifest",
        str(manifest_path),
        "--out-dir",
        str(tmp_path / "runs"),
        "--run-id",
        "20260101T000000Z",
        "--model-mode",
        "passthrough",
        *extra,
    ]


def set_judge_env(monkeypatch):
    monkeypatch.setenv("TRELIS_EVAL_JUDGE_API_KEY", "judge-key-never-logged")
    monkeypatch.setenv("TRELIS_EVAL_JUDGE_BASE_URL", "http://judge.test/v1")


def test_answer_run_without_judge_config_fails_before_any_request(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    for name in (
        "TRELIS_EVAL_JUDGE_API_KEY",
        "TRELIS_EVAL_JUDGE_BASE_URL",
    ):
        monkeypatch.delenv(name, raising=False)

    def should_not_be_called(request):
        pytest.fail("missing judge config must fail before any request")

    code = main(answer_arguments(tmp_path), transport=httpx.MockTransport(should_not_be_called))

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "TRELIS_EVAL_JUDGE" in error
    assert len(error.splitlines()) == 1
    assert not (tmp_path / "runs" / "20260101T000000Z" / "dense.jsonl").exists()


def test_answer_run_rejects_an_unknown_grader_before_any_request(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    set_judge_env(monkeypatch)

    def should_not_be_called(request):
        pytest.fail("an unknown Grader must fail before any request")

    code = main(
        answer_arguments(tmp_path, "--graders", "nope"),
        transport=httpx.MockTransport(should_not_be_called),
    )

    assert code == 1
    error = capsys.readouterr().err
    assert "nope" in error
    assert "correctness" in error


def test_open_judges_refuses_one_model_with_different_params():
    specs = default_judge_specs()
    selected = {
        "correctness": replace(specs["correctness"], params={"temperature": 0}),
        "faithfulness": replace(specs["faithfulness"], params={"temperature": 1}),
    }

    with pytest.raises(CliError, match="different params"):
        with _open_judges("http://judge.test/v1", "key", selected, 1.0):
            pass


def test_answer_run_refuses_the_removed_judge_model_flag(tmp_path, monkeypatch):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    set_judge_env(monkeypatch)

    with pytest.raises(SystemExit):
        main(answer_arguments(tmp_path, "--judge-model", "flag-judge-model"))


def test_answer_run_writes_grades_the_judge_model_and_the_summary(tmp_path, monkeypatch, capsys):
    import trelis_eval.cli as cli

    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    # The flags below must win over these environment values.
    monkeypatch.setenv("TRELIS_EVAL_JUDGE_API_KEY", "judge-key-never-logged")
    monkeypatch.setenv("TRELIS_EVAL_JUDGE_BASE_URL", "http://env-judge.test/v1")
    monkeypatch.setenv("TRELIS_EVAL_JUDGE_MODEL", "env-judge-model-must-be-ignored")
    server = AnswerServer(
        {
            "Question mhr-0000?": {
                "answer": "An answer.",
                "results": [retrieval_chunk("doc-a", "chunk-1")],
            },
            "Question mhr-0001?": {
                "answer": "A different answer.",
                "results": [retrieval_chunk("doc-a", "chunk-2")],
            },
        }
    )
    seen = {}
    real_judge = cli.JudgeClient

    def judge_handler(_request):
        return httpx.Response(
            200,
            json={
                "choices": [
                    {
                        "message": {
                            "role": "assistant",
                            "content": '{"correct": true, "rationale": "same claim"}',
                        }
                    }
                ]
            },
        )

    def spy_judge(base_url, api_key, model, **kwargs):
        seen["base_url"] = base_url
        seen["api_key"] = api_key
        seen["model"] = model
        return real_judge(
            base_url,
            api_key,
            model,
            transport=httpx.MockTransport(judge_handler),
            **kwargs,
        )

    monkeypatch.setattr(cli, "JudgeClient", spy_judge)

    code = main(
        answer_arguments(
            tmp_path,
            "--graders",
            "correctness",
            "--judge-base-url",
            "http://flag-judge.test/v1",
        ),
        transport=httpx.MockTransport(server),
    )

    assert code == 0
    assert seen["base_url"] == "http://flag-judge.test/v1"
    assert seen["model"] == "qwen3.8-flash"
    assert seen["api_key"] == "judge-key-never-logged"
    lines = [
        json.loads(line)
        for line in (tmp_path / "runs" / "20260101T000000Z" / "dense.jsonl")
        .read_text(encoding="utf-8")
        .splitlines()
    ]
    assert lines[0]["kind"] == "answer"
    assert lines[0]["model_mode"] == "passthrough"
    assert lines[0]["judge_model"] == "qwen3.8-flash"
    assert lines[0]["graders"] == ["correctness"]
    assert lines[0]["grader_fingerprints"] == {
        "correctness": default_judge_specs()["correctness"].fingerprint
    }
    assert lines[1]["grades"]["correctness"]["score"] == 1.0
    assert lines[-1]["grades"]["correctness"] == {
        "mean": 1.0,
        "ok": 2,
        "grader_error": 0,
        "not_applicable": 0,
    }
    output = capsys.readouterr().out
    assert "dense: scored=2 skipped=0 error=0" in output
    assert "correctness" in output
    assert "grader_error=0" in output
    assert "judge-key-never-logged" not in output
    raw = (tmp_path / "runs" / "20260101T000000Z" / "dense.jsonl").read_text(encoding="utf-8")
    assert "judge-key-never-logged" not in raw


def test_answer_run_writes_a_pipeline_and_an_agent_results_file(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    server = AnswerServer(
        {
            "Question mhr-0000?": {
                "answer": "An answer.",
                "results": [retrieval_chunk("doc-a", "chunk-1")],
            },
            "Question mhr-0001?": {
                "answer": "An answer.",
                "results": [retrieval_chunk("doc-a", "chunk-2")],
            },
        }
    )

    code = main(
        answer_arguments(
            tmp_path,
            "--graders",
            "correctness",
            "--config",
            "bm25",
            "--config",
            "agent:bm25",
        ),
        transport=httpx.MockTransport(server),
    )

    assert code == 0
    run_dir = tmp_path / "runs" / "20260101T000000Z"
    assert sorted(path.name for path in run_dir.iterdir()) == ["agent-bm25.jsonl", "bm25.jsonl"]
    pipeline = [
        json.loads(line)
        for line in (run_dir / "bm25.jsonl").read_text(encoding="utf-8").splitlines()
    ]
    agent = [
        json.loads(line)
        for line in (run_dir / "agent-bm25.jsonl").read_text(encoding="utf-8").splitlines()
    ]
    assert pipeline[0]["mode"] == "pipeline"
    assert pipeline[0]["config"] == {"name": "bm25", "techniques": ["bm25"]}
    assert set(pipeline[1]["metrics"]) == {"recall@5", "recall@10", "mrr", "ndcg@10"}
    assert agent[0]["mode"] == "agent"
    assert agent[0]["config"] == {"name": "agent:bm25", "techniques": ["bm25"]}
    assert agent[1]["metrics"] == {"recall@all": 1.0}
    assert "mode" not in server.requests[0]
    assert "mode" not in server.requests[1]
    assert server.requests[2]["mode"] == "agent"
    assert server.requests[3]["mode"] == "agent"
    assert all(
        request["retrieval_config"] == {"techniques": ["bm25"]} for request in server.requests
    )
    output = capsys.readouterr().out
    assert "bm25: scored=2 skipped=0 error=0 recall@5=" in output
    assert "agent:bm25: scored=2 skipped=0 error=0 recall@all=1.0000" in output
    assert str(run_dir / "bm25.jsonl") in output
    assert str(run_dir / "agent-bm25.jsonl") in output


def test_retrieval_run_rejects_an_agent_config_before_any_request(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        [retrieval_question("mhr-0000", ["https://example.com/a"])],
        [completed_record("https://example.com/a", "doc-a")],
    )

    def should_not_be_called(request):
        pytest.fail("an agent config must be rejected before any request")

    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(tmp_path / "runs"),
            "--model-mode",
            "passthrough",
            "--config",
            "agent:dense",
        ],
        transport=httpx.MockTransport(should_not_be_called),
    )

    assert code == 1
    error = capsys.readouterr().err
    assert "agent" in error
    assert "answer run" in error
    assert len(error.splitlines()) == 1


def test_answer_run_default_graders_writes_all_three_graders(tmp_path, monkeypatch, capsys):
    import trelis_eval.cli as cli

    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    monkeypatch.setenv("TRELIS_EVAL_JUDGE_API_KEY", "judge-key-never-logged")
    set_judge_env(monkeypatch)
    answers = {
        f"Question mhr-000{index}?": {
            "answer": "An answer. [1]",
            "results": [retrieval_chunk("doc-a", f"chunk-{index}")],
            "citations": [{"marker": 1, "chunk_id": f"chunk-{index}", "document_id": "doc-a"}],
        }
        for index in range(2)
    }
    replies = [
        '{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}',
        '{"citations": [{"marker": 1, "supported": true}], "rationale": "supported"}',
    ] * 2

    def judge_handler(_request):
        return httpx.Response(
            200,
            json={
                "choices": [
                    {
                        "message": {
                            "role": "assistant",
                            "content": replies.pop(0),
                        }
                    }
                ]
            },
        )

    real_judge = cli.JudgeClient

    def judge_factory(base_url, api_key, model, **kwargs):
        return real_judge(
            base_url,
            api_key,
            model,
            transport=httpx.MockTransport(judge_handler),
            **kwargs,
        )

    monkeypatch.setattr(cli, "JudgeClient", judge_factory)

    code = main(
        answer_arguments(tmp_path),
        transport=httpx.MockTransport(AnswerServer(answers)),
    )

    assert code == 0
    lines = [
        json.loads(line)
        for line in (tmp_path / "runs" / "20260101T000000Z" / "dense.jsonl")
        .read_text(encoding="utf-8")
        .splitlines()
    ]
    assert lines[0]["graders"] == ["correctness", "faithfulness", "citation_precision"]
    for question_line in lines[1:3]:
        assert set(question_line["grades"]) == {
            "correctness",
            "faithfulness",
            "citation_precision",
        }
        assert question_line["grades"]["correctness"]["score"] == 1.0
        assert question_line["grades"]["faithfulness"]["score"] == 1.0
        assert question_line["grades"]["citation_precision"]["score"] == 1.0
    assert lines[-1]["grades"]["faithfulness"] == {
        "mean": 1.0,
        "ok": 2,
        "grader_error": 0,
        "not_applicable": 0,
    }
    assert replies == []
    output = capsys.readouterr().out
    assert "faithfulness mean=" in output
    assert "citation_precision mean=" in output
    assert "not_applicable=0" in output


def test_proxy_record_requires_an_upstream(capsys):
    code = main(["proxy", "--mode", "record", "--fixtures", "unused"])

    assert code == 1
    assert "at least one --upstream" in capsys.readouterr().err


def test_proxy_rejects_a_malformed_upstream_before_listening(capsys):
    code = main(
        ["proxy", "--mode", "record", "--upstream", "Embedding=https://openrouter.ai/api/v1"]
    )

    assert code == 1
    assert "--upstream" in capsys.readouterr().err


def test_proxy_rejects_a_malformed_listen_address_before_listening(capsys):
    code = main(["proxy", "--mode", "replay", "--listen", "not-an-address"])

    assert code == 1
    assert "--listen" in capsys.readouterr().err


def test_proxy_without_mode_fails_with_one_error_line(capsys):
    code = main(["proxy"])

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "--mode" in error
    assert len(error.splitlines()) == 1


def test_multihop_fetch_passes_the_revision(tmp_path, monkeypatch, capsys):
    calls = []

    def fake_fetch(data_dir, *, revision):
        calls.append((data_dir, revision))
        return []

    monkeypatch.setattr("trelis_eval.cli.fetch", fake_fetch)

    assert (
        main(
            [
                "multihop",
                "fetch",
                "--data-dir",
                str(tmp_path),
                "--revision",
                "0123456789abcdef",
            ]
        )
        == 0
    )

    assert calls == [(tmp_path, "0123456789abcdef")]
    assert capsys.readouterr().out == ""


def save_fixture(fixtures: Path, role: str, request: dict, key: str) -> None:
    """Save one fixture in the layout the proxy writes."""
    FixtureStore(fixtures).save(
        Fixture(
            key=key,
            role=role,
            path="/embeddings",
            request=request,
            response=RecordedResponse(
                status=200,
                content_type="application/json",
                stream=False,
                chunks=(b"{}",),
            ),
            recorded_at="2026-01-01T00:00:00Z",
        )
    )


def test_proxy_fixtures_counts_each_role_and_model(tmp_path, capsys):
    fixtures = tmp_path / "fixtures"
    save_fixture(fixtures, "embedding", {"model": "model-a", "input": ["a"]}, "a" * 64)
    save_fixture(fixtures, "embedding", {"model": "model-a", "input": ["b"]}, "b" * 64)
    save_fixture(fixtures, "embedding", {"model": "model-b", "input": ["c"]}, "c" * 64)
    save_fixture(fixtures, "rerank", {"model": "model-c", "query": "q"}, "d" * 64)
    (fixtures / "misses.jsonl").write_text("{}\n", encoding="utf-8")

    assert main(["proxy", "fixtures", "--fixtures", str(fixtures)]) == 0

    assert capsys.readouterr().out.splitlines() == [
        "embedding model-a: 2 fixtures",
        "embedding model-b: 1 fixture",
        "rerank model-c: 1 fixture",
    ]


def test_proxy_fixtures_lists_a_fixture_without_a_model_last(tmp_path, capsys):
    fixtures = tmp_path / "fixtures"
    save_fixture(fixtures, "embedding", {"model": "model-a", "input": ["a"]}, "a" * 64)
    save_fixture(fixtures, "embedding", {"input": ["b"]}, "b" * 64)

    assert main(["proxy", "fixtures", "--fixtures", str(fixtures)]) == 0

    assert capsys.readouterr().out.splitlines() == [
        "embedding model-a: 1 fixture",
        "embedding (no model): 1 fixture",
    ]


def test_proxy_fixtures_json_lists_role_model_and_count(tmp_path, capsys):
    fixtures = tmp_path / "fixtures"
    save_fixture(fixtures, "embedding", {"model": "model-a", "input": ["a"]}, "a" * 64)
    save_fixture(fixtures, "embedding", {"model": "model-a", "input": ["b"]}, "b" * 64)
    save_fixture(fixtures, "embedding", {"model": "model-b", "input": ["c"]}, "c" * 64)
    save_fixture(fixtures, "embedding", {"input": ["d"]}, "d" * 64)
    save_fixture(fixtures, "rerank", {"model": "model-c", "query": "q"}, "e" * 64)

    assert main(["proxy", "fixtures", "--json", "--fixtures", str(fixtures)]) == 0

    assert json.loads(capsys.readouterr().out) == [
        {"role": "embedding", "model": "model-a", "count": 2},
        {"role": "embedding", "model": "model-b", "count": 1},
        {"role": "embedding", "model": None, "count": 1},
        {"role": "rerank", "model": "model-c", "count": 1},
    ]


def test_proxy_fixtures_json_prints_an_empty_list(tmp_path, capsys):
    fixtures = tmp_path / "fixtures"

    assert main(["proxy", "fixtures", "--json", "--fixtures", str(fixtures)]) == 0

    assert json.loads(capsys.readouterr().out) == []


def test_proxy_fixtures_says_so_for_an_empty_tree(tmp_path, capsys):
    fixtures = tmp_path / "fixtures"

    assert main(["proxy", "fixtures", "--fixtures", str(fixtures)]) == 0

    assert capsys.readouterr().out.strip() == f"No fixtures in {fixtures}"


def test_proxy_fixtures_reports_a_broken_tree_as_one_error_line(tmp_path, capsys):
    fixtures = tmp_path / "fixtures"
    shard = fixtures / "embedding" / "ab"
    shard.mkdir(parents=True)
    (shard / ("ab" + "0" * 62 + ".json")).write_text("{", encoding="utf-8")

    try:
        code = main(["proxy", "fixtures", "--fixtures", str(fixtures)])
    except FixtureError:
        pytest.fail("the CLI let FixtureError escape instead of printing one error line")

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "is not valid JSON" in error
    assert len(error.splitlines()) == 1


def test_proxy_fixtures_rejects_a_mode(tmp_path, capsys):
    code = main(["proxy", "--mode", "replay", "fixtures", "--fixtures", str(tmp_path)])

    assert code == 1
    error = capsys.readouterr().err
    assert "--mode" in error
    assert "fixtures" in error


@pytest.mark.parametrize(
    "options",
    [
        ["--fake", "embedding"],
        ["--fake-dimensions", "16"],
        ["--usage-log", "usage.jsonl"],
    ],
)
def test_proxy_fixtures_rejects_fake_options(tmp_path, capsys, options):
    code = main(["proxy", *options, "fixtures", "--fixtures", str(tmp_path)])

    assert code == 1
    error = capsys.readouterr().err
    assert options[0] in error
    assert "fixtures" in error


def test_proxy_rejects_an_unsupported_fake_role(capsys):
    code = main(["proxy", "--mode", "replay", "--fake", "rerank"])

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "only embedding" in error
    assert len(error.splitlines()) == 1


def test_proxy_rejects_a_fake_role_that_is_also_an_upstream(capsys):
    code = main(
        [
            "proxy",
            "--mode",
            "record",
            "--upstream",
            "embedding=https://openrouter.ai/api/v1",
            "--fake",
            "embedding",
        ]
    )

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "--fake embedding" in error
    assert len(error.splitlines()) == 1


def write_gate_run(root: Path, recall: float) -> None:
    """Write one retrieval results file for the gate tests."""
    run = AblationRun(
        config=RetrievalConfig(name="bm25", techniques=("bm25",)),
        top_k=10,
        started_at="2026-01-01T00:00:00+00:00",
        finished_at="2026-01-01T00:01:00+00:00",
        questions=(),
        summary=RunSummary(
            recall_at_5=1.0,
            recall_at_10=recall,
            mrr=1.0,
            ndcg_at_10=1.0,
            scored=50,
            skipped=0,
            error=0,
            latency_p50=1.0,
            latency_p95=2.0,
        ),
        server=ServerVersion.from_json(VERSION),
    )
    write_ablation_run(
        root / "bm25.jsonl",
        AblationRunFile(
            run_id="bm25-run",
            golden_set=GoldenSetRef(
                path="eval/data/multihop-rag/golden.jsonl",
                sha256="a" * 64,
                questions=50,
            ),
            manifest=ManifestRef(
                path="eval/data/multihop-rag/manifest.jsonl",
                sha256="b" * 64,
            ),
            base_url="http://127.0.0.1:8090",
            harness_version="0.1.0",
            run=run,
        ),
    )


def test_gate_prints_the_table_and_exits_one_on_a_drop(tmp_path, capsys):
    baseline = tmp_path / "baseline"
    candidate = tmp_path / "candidate"
    write_gate_run(baseline, 0.80)
    write_gate_run(candidate, 0.70)

    code = main(["gate", "--baseline", str(baseline), "--candidate", str(candidate)])

    assert code == 1
    output = capsys.readouterr().out
    assert "bm25 (retrieval)" in output
    assert "recall@10" in output
    assert "0.8000" in output
    assert "0.7000" in output
    assert "-0.1000" in output
    assert "FAIL" in output


def test_gate_passes_without_a_baseline(tmp_path, capsys):
    candidate = tmp_path / "candidate"
    write_gate_run(candidate, 0.80)

    code = main(
        [
            "gate",
            "--baseline",
            str(tmp_path / "missing"),
            "--candidate",
            str(candidate),
        ]
    )

    assert code == 0
    assert "no baseline yet" in capsys.readouterr().out


def test_gate_without_a_candidate_fails_with_one_error_line(capsys):
    code = main(["gate", "--baseline", "unused"])

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "--baseline" in error
    assert "--candidate" in error
    assert len(error.splitlines()) == 1


def test_gate_rejects_a_candidate_with_no_results(tmp_path, capsys):
    candidate = tmp_path / "candidate"
    candidate.mkdir()

    code = main(
        [
            "gate",
            "--baseline",
            str(tmp_path / "missing"),
            "--candidate",
            str(candidate),
        ]
    )

    assert code == 1
    assert "no Ablation Run results" in capsys.readouterr().err


@pytest.mark.parametrize(
    ("flag", "value"),
    [("--concurrency", "0"), ("--concurrency", "33"), ("--request-timeout", "0")],
)
def test_retrieval_run_rejects_bad_timeout_or_concurrency(
    tmp_path, monkeypatch, capsys, flag, value
):
    def should_not_be_called(request):
        pytest.fail("a bad flag must fail before any request")

    with pytest.raises(SystemExit) as caught:
        run_retrieval(tmp_path, monkeypatch, httpx.MockTransport(should_not_be_called), flag, value)

    assert caught.value.code == 2


def test_retrieval_run_prints_per_step_latencies(tmp_path, monkeypatch, capsys):
    trace = [
        {"step": "embed_query", "technique": "dense", "duration_ms": 4, "model": "m"},
        {"step": "search", "technique": "dense", "duration_ms": 19000, "candidates": 1},
    ]
    server = RetrievalServer({}, trace=trace)

    code, _ = run_retrieval(tmp_path, monkeypatch, httpx.MockTransport(server))

    assert code == 0
    output = capsys.readouterr().out
    assert (
        "steps: dense/embed_query p50=4ms p95=4ms, dense/search p50=19000ms p95=19000ms" in output
    )


def write_varied_results_file(tmp_path, monkeypatch):
    """Write one results file whose questions rank the evidence differently."""
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    questions = [
        retrieval_question(f"mhr-{index:04d}", ["https://example.com/a"]) for index in range(8)
    ]
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        questions,
        [completed_record("https://example.com/a", "doc-a")],
    )
    # Evidence at ranks 1 to 8 behind unmapped Chunks, so MRR and nDCG@10 vary
    # between questions and their intervals depend on the seed.
    server = RetrievalServer(
        {
            f"Question mhr-{index:04d}?": [
                *(retrieval_chunk(f"doc-x{rank}", f"c{index}-{rank}") for rank in range(index)),
                retrieval_chunk("doc-a", f"c{index}-a"),
            ]
            for index in range(8)
        }
    )
    out_dir = tmp_path / "runs"
    code = main(
        [
            "retrieval",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(out_dir),
            "--run-id",
            "20260101T000000Z",
            "--model-mode",
            "passthrough",
        ],
        transport=httpx.MockTransport(server),
    )
    assert code == 0
    return out_dir / "20260101T000000Z" / "dense.jsonl"


def write_answer_results_file(tmp_path, monkeypatch):
    """Write one correctness-graded answer run whose generate step names a model."""
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        retrieval_question("mhr-0000", ["https://example.com/a"]),
        retrieval_question("mhr-0001", ["https://example.com/a"]),
    ]
    golden_path, manifest_path = write_retrieval_inputs(
        tmp_path,
        questions,
        [completed_record("https://example.com/a", "doc-a")],
    )
    trace = [{"step": "generate", "duration_ms": 5, "model": "chat-x"}]
    server = AnswerServer(
        {
            f"Question mhr-000{index}?": {
                "answer": "An answer.",
                "results": [retrieval_chunk("doc-a", f"chunk-{index}")],
                "trace": trace,
            }
            for index in range(2)
        }
    )
    out_dir = tmp_path / "runs"
    code = main(
        [
            "answer",
            "run",
            "--golden",
            str(golden_path),
            "--manifest",
            str(manifest_path),
            "--out-dir",
            str(out_dir),
            "--run-id",
            "20260101T000000Z",
            "--model-mode",
            "passthrough",
            "--graders",
            "correctness",
        ],
        transport=httpx.MockTransport(server),
    )
    assert code == 0
    return out_dir / "20260101T000000Z" / "dense.jsonl"


def test_report_writes_byte_identical_output_on_a_rebuild(tmp_path, monkeypatch, capsys):
    results = write_varied_results_file(tmp_path, monkeypatch)
    monkeypatch.delenv("TRELIS_API_KEY")
    first = tmp_path / "report-1"
    second = tmp_path / "report-2"

    assert main(["report", str(results), "--resamples", "100", "--out-dir", str(first)]) == 0
    assert main(["report", str(results), "--resamples", "100", "--out-dir", str(second)]) == 0

    for name in ("ablation-matrix.md", "ablation-matrix.html"):
        assert (first / name).read_bytes() == (second / name).read_bytes()
    output = capsys.readouterr().out
    assert str(first / "ablation-matrix.md") in output
    assert str(first / "ablation-matrix.html") in output


def test_report_accepts_a_directory_of_results_files(tmp_path, monkeypatch):
    results = write_varied_results_file(tmp_path, monkeypatch)
    out_dir = tmp_path / "report"

    code = main(["report", str(results.parent), "--resamples", "50", "--out-dir", str(out_dir)])

    assert code == 0
    markdown = (out_dir / "ablation-matrix.md").read_text(encoding="utf-8")
    assert "| dense |" in markdown
    assert (out_dir / "ablation-matrix.html").exists()


def test_report_rejects_a_directory_without_results_files(tmp_path, capsys):
    empty = tmp_path / "empty"
    empty.mkdir()

    code = main(["report", str(empty), "--out-dir", str(tmp_path / "report")])

    assert code == 1
    assert "no *.jsonl" in capsys.readouterr().err


def test_report_a_different_seed_moves_the_intervals(tmp_path, monkeypatch):
    results = write_varied_results_file(tmp_path, monkeypatch)
    first = tmp_path / "seed-1"
    second = tmp_path / "seed-2"

    assert (
        main(["report", str(results), "--seed", "1", "--resamples", "500", "--out-dir", str(first)])
        == 0
    )
    assert (
        main(
            ["report", str(results), "--seed", "2", "--resamples", "500", "--out-dir", str(second)]
        )
        == 0
    )

    def matrix_rows(out_dir):
        lines = (out_dir / "ablation-matrix.md").read_text(encoding="utf-8").splitlines()
        return [line for line in lines if line.startswith("| dense |")]

    assert matrix_rows(first) != matrix_rows(second)


def test_report_exits_one_on_results_from_different_golden_sets(tmp_path, monkeypatch, capsys):
    results = write_varied_results_file(tmp_path, monkeypatch)
    lines = results.read_text(encoding="utf-8").splitlines()
    header = json.loads(lines[0])
    header["config"] = {"name": "bm25", "techniques": ["bm25"]}
    header["golden_set"]["sha256"] = "0" * 64
    other = tmp_path / "other" / "bm25.jsonl"
    other.parent.mkdir(parents=True)
    other.write_text("\n".join([json.dumps(header), *lines[1:]]) + "\n", encoding="utf-8")

    code = main(["report", str(results), str(other), "--out-dir", str(tmp_path / "report")])

    assert code == 1
    assert "Golden Set" in capsys.readouterr().err
    assert not (tmp_path / "report").exists()


def _results_on_another_golden_set(tmp_path, results):
    """A copy of results whose header names a different Golden Set."""
    lines = results.read_text(encoding="utf-8").splitlines()
    header = json.loads(lines[0])
    header["golden_set"]["sha256"] = "1" * 64
    other = tmp_path / "other-golden" / "dense.jsonl"
    other.parent.mkdir(parents=True)
    other.write_text("\n".join([json.dumps(header), *lines[1:]]) + "\n", encoding="utf-8")
    return other


def test_report_refuses_to_replace_a_report_of_another_golden_set(tmp_path, monkeypatch, capsys):
    results = write_varied_results_file(tmp_path, monkeypatch)
    out_dir = tmp_path / "report"
    assert main(["report", str(results), "--resamples", "50", "--out-dir", str(out_dir)]) == 0
    kept = {
        name: (out_dir / name).read_bytes()
        for name in ("ablation-matrix.md", "ablation-matrix.html")
    }
    capsys.readouterr()

    other = _results_on_another_golden_set(tmp_path, results)
    code = main(["report", str(other), "--resamples", "50", "--out-dir", str(out_dir)])

    assert code == 1
    error = capsys.readouterr().err
    assert "another Golden Set" in error
    assert "--out-dir" in error
    assert "--force" in error
    for name, content in kept.items():
        assert (out_dir / name).read_bytes() == content


def test_report_force_replaces_a_report_of_another_golden_set(tmp_path, monkeypatch):
    results = write_varied_results_file(tmp_path, monkeypatch)
    out_dir = tmp_path / "report"
    assert main(["report", str(results), "--resamples", "50", "--out-dir", str(out_dir)]) == 0

    other = _results_on_another_golden_set(tmp_path, results)
    code = main(["report", str(other), "--resamples", "50", "--out-dir", str(out_dir), "--force"])

    assert code == 0
    assert "1" * 64 in (out_dir / "ablation-matrix.md").read_text(encoding="utf-8")


def test_report_replaces_a_report_of_the_same_golden_set(tmp_path, monkeypatch):
    results = write_varied_results_file(tmp_path, monkeypatch)
    out_dir = tmp_path / "report"
    assert (
        main(
            ["report", str(results), "--seed", "1", "--resamples", "50", "--out-dir", str(out_dir)]
        )
        == 0
    )

    code = main(
        ["report", str(results), "--seed", "2", "--resamples", "50", "--out-dir", str(out_dir)]
    )

    assert code == 0


def test_the_default_price_table_is_the_committed_template():
    assert DEFAULT_PRICES == Path(__file__).resolve().parent.parent / "prices.toml"
    assert DEFAULT_PRICES.is_file()


def test_report_with_a_missing_price_table_exits_one(tmp_path, monkeypatch, capsys):
    results = write_varied_results_file(tmp_path, monkeypatch)
    out_dir = tmp_path / "report"

    code = main(
        [
            "report",
            str(results),
            "--prices",
            str(tmp_path / "missing.toml"),
            "--out-dir",
            str(out_dir),
        ]
    )

    assert code == 1
    assert "missing.toml" in capsys.readouterr().err
    assert not out_dir.exists()


def test_report_with_a_price_table_adds_the_cost_column(tmp_path, monkeypatch, capsys):
    results = write_answer_results_file(tmp_path, monkeypatch)
    prices = tmp_path / "prices.toml"
    prices.write_text(
        """
currency = "USD"

[models."chat-x"]
input_per_million = 100.0
output_per_million = 200.0
""",
        encoding="utf-8",
    )
    out_dir = tmp_path / "report"

    code = main(
        [
            "report",
            str(results),
            "--prices",
            str(prices),
            "--resamples",
            "50",
            "--out-dir",
            str(out_dir),
        ]
    )

    assert code == 0
    markdown = (out_dir / "ablation-matrix.md").read_text(encoding="utf-8")
    assert "Cost per Correct Answer (USD)" in markdown
    row = next(line for line in markdown.splitlines() if line.startswith("| dense |"))
    assert "0.001400" in row


def test_calibrate_label_rejects_a_retrieval_run(tmp_path, monkeypatch, capsys):
    results = write_varied_results_file(tmp_path, monkeypatch)

    code = main(
        [
            "calibrate",
            "label",
            "--run",
            str(results),
            "--labels-out",
            str(tmp_path / "labels.jsonl"),
        ]
    )

    assert code == 1
    error = capsys.readouterr().err
    assert "answer Ablation Run" in error
    assert not (tmp_path / "labels.jsonl").exists()


def test_calibrate_label_rejects_a_changed_golden_set(tmp_path, monkeypatch, capsys):
    results = write_answer_results_file(tmp_path, monkeypatch)
    header = json.loads(results.read_text(encoding="utf-8").splitlines()[0])
    golden_path = Path(header["golden_set"]["path"])
    expected = header["golden_set"]["sha256"]
    golden_path.write_text(golden_path.read_text(encoding="utf-8") + "\n", encoding="utf-8")
    actual = file_sha256(golden_path)
    labels_out = tmp_path / "labels.jsonl"

    code = main(
        [
            "calibrate",
            "label",
            "--run",
            str(results),
            "--labels-out",
            str(labels_out),
        ]
    )

    assert code == 1
    error = capsys.readouterr().err
    assert actual in error
    assert expected in error
    assert not labels_out.exists()


def test_calibrate_label_writes_a_header_and_labels_and_rejects_a_new_size(
    tmp_path, monkeypatch, capsys
):
    results = write_answer_results_file(tmp_path, monkeypatch)
    labels_out = tmp_path / "labels.jsonl"
    answers = iter(["y", "n"])
    monkeypatch.setattr("builtins.input", lambda: next(answers))

    def no_chunk_requests(request):
        pytest.fail(f"this run cites nothing, so no chunk request was expected: {request.url}")

    code = main(
        [
            "calibrate",
            "label",
            "--run",
            str(results),
            "--labels-out",
            str(labels_out),
            "--size",
            "2",
            "--seed",
            "1",
            "--labeller",
            "tester",
        ],
        transport=httpx.MockTransport(no_chunk_requests),
    )

    assert code == 0
    assert f"2/2 sampled questions labelled -> {labels_out}" in capsys.readouterr().out
    lines = [json.loads(line) for line in labels_out.read_text(encoding="utf-8").splitlines()]
    assert lines[0]["type"] == "labels"
    assert lines[0]["run"]["sha256"] == file_sha256(results)
    assert lines[0]["run"]["run_id"] == "20260101T000000Z"
    assert lines[0]["run"]["config"] == "dense"
    assert lines[0]["run"]["judge_model"] == "qwen3.8-flash"
    assert lines[0]["sample"] == {"size": 2, "seed": 1}
    assert lines[0]["graders"] == ["correctness"]
    assert lines[0]["labeller"] == "tester"
    assert [line["labels"] for line in lines[1:]] == [
        {"correctness": True},
        {"correctness": False},
    ]

    code = main(
        [
            "calibrate",
            "label",
            "--run",
            str(results),
            "--labels-out",
            str(labels_out),
            "--size",
            "1",
            "--seed",
            "1",
        ]
    )

    assert code == 1
    assert "size" in capsys.readouterr().err


def test_report_with_labels_writes_the_judge_calibration_section(tmp_path, monkeypatch, capsys):
    results = write_answer_results_file(tmp_path, monkeypatch)
    labels_out = tmp_path / "labels.jsonl"
    answers = iter(["y", "n"])
    monkeypatch.setattr("builtins.input", lambda: next(answers))
    assert (
        main(
            [
                "calibrate",
                "label",
                "--run",
                str(results),
                "--labels-out",
                str(labels_out),
                "--size",
                "2",
                "--seed",
                "1",
            ],
            transport=httpx.MockTransport(lambda request: pytest.fail("unexpected request")),
        )
        == 0
    )
    monkeypatch.delenv("TRELIS_API_KEY")
    out_dir = tmp_path / "report"

    code = main(
        [
            "report",
            str(results),
            "--labels",
            str(labels_out),
            "--resamples",
            "50",
            "--out-dir",
            str(out_dir),
        ]
    )

    assert code == 0
    markdown = (out_dir / "ablation-matrix.md").read_text(encoding="utf-8")
    assert "## Judge calibration" in markdown
    assert "### 20260101T000000Z · dense" in markdown
    assert "Judge model: `qwen3.8-flash`" in markdown
    assert "Labelled (n)" in markdown
    assert "Cohen's kappa" in markdown


def test_calibrate_store_writes_the_judge_specs_calibration(tmp_path, monkeypatch, capsys):
    results = write_answer_results_file(tmp_path, monkeypatch)
    labels_out = tmp_path / "labels.jsonl"
    answers = iter(["y", "n"])
    monkeypatch.setattr("builtins.input", lambda: next(answers))
    assert (
        main(
            [
                "calibrate",
                "label",
                "--run",
                str(results),
                "--labels-out",
                str(labels_out),
                "--size",
                "2",
                "--seed",
                "1",
            ],
            transport=httpx.MockTransport(lambda request: pytest.fail("unexpected request")),
        )
        == 0
    )
    calibration = tmp_path / "calibration.jsonl"

    code = main(
        [
            "calibrate",
            "store",
            "--labels",
            str(labels_out),
            "--calibration",
            str(calibration),
            "--resamples",
            "50",
        ]
    )

    assert code == 0
    entries = [json.loads(line) for line in calibration.read_text(encoding="utf-8").splitlines()]
    assert [entry["grader"] for entry in entries] == ["correctness"]
    assert entries[0]["major"] == 1
    assert entries[0]["fingerprint"] == default_judge_specs()["correctness"].fingerprint
    assert entries[0]["model"] == "qwen3.8-flash"
    assert entries[0]["inferred"] is False
    assert entries[0]["accuracy"] == entries[0]["agreement"]
    output = capsys.readouterr().out
    assert str(calibration) in output
    assert "1" in output


def test_calibrate_store_refuses_an_unattributable_run(tmp_path, monkeypatch, capsys):
    results = write_answer_results_file(tmp_path, monkeypatch)
    labels_out = tmp_path / "labels.jsonl"
    answers = iter(["y", "n"])
    monkeypatch.setattr("builtins.input", lambda: next(answers))
    assert (
        main(
            [
                "calibrate",
                "label",
                "--run",
                str(results),
                "--labels-out",
                str(labels_out),
                "--size",
                "2",
                "--seed",
                "1",
            ],
            transport=httpx.MockTransport(lambda request: pytest.fail("unexpected request")),
        )
        == 0
    )
    lines = [json.loads(line) for line in results.read_text(encoding="utf-8").splitlines()]
    for line in lines:
        line["schema_version"] = 3
    lines[0]["judge_model"] = "another-judge"
    del lines[0]["grader_fingerprints"]
    del lines[0]["variant"]
    results.write_text("\n".join(json.dumps(line) for line in lines) + "\n", encoding="utf-8")
    header = json.loads(labels_out.read_text(encoding="utf-8").splitlines()[0])
    header["run"]["sha256"] = file_sha256(results)
    labels_out.write_text(
        json.dumps(header)
        + "\n"
        + "\n".join(labels_out.read_text(encoding="utf-8").splitlines()[1:])
        + "\n",
        encoding="utf-8",
    )

    code = main(
        [
            "calibrate",
            "store",
            "--labels",
            str(labels_out),
            "--calibration",
            str(tmp_path / "calibration.jsonl"),
        ]
    )

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "another-judge" in error
    assert len(error.splitlines()) == 1


class ChunkServer:
    """A MockTransport handler for GET /chunks/{id}."""

    def __init__(self, chunks):
        self.chunks = chunks
        self.requests = []
        self.authorizations = []

    def __call__(self, request):
        chunk_id = request.url.path.rsplit("/", 1)[-1]
        self.requests.append(chunk_id)
        self.authorizations.append(request.headers.get("authorization"))
        if chunk_id not in self.chunks:
            return httpx.Response(
                404,
                json={"success": False, "error": {"code": 4040, "message": "chunk not found"}},
            )
        return httpx.Response(200, json={"success": True, "data": self.chunks[chunk_id]})


def chunk_payload(chunk_id, content="An answer."):
    return {
        "id": chunk_id,
        "document_id": "doc-a",
        "seq": 0,
        "content": content,
        "context_header": "# Header",
    }


def answer_question_result(
    question_id,
    answer,
    *,
    status=QuestionStatus.SCORED,
    citations=(),
    retrieved=(),
    grades=None,
    error=None,
):
    scored = status is QuestionStatus.SCORED
    return QuestionResult(
        id=question_id,
        slices=("inference_query",),
        status=status,
        evidence=(),
        retrieved=tuple(retrieved),
        trace=(),
        metrics=None,
        latency_ms=1.5,
        error=error,
        answer=answer if scored else None,
        citations=tuple(citations) if scored else (),
        finish_reason="stop" if scored else None,
        usage=Usage(prompt_tokens=10, completion_tokens=2, total_tokens=12) if scored else None,
        grades=dict(grades or {}) if scored else {},
    )


def retrieved_record(chunk_id, document_id="doc-a"):
    return RetrievedRecord(
        chunk_id=chunk_id,
        document_id=document_id,
        source_id="https://example.com/a",
        score=0.9,
        scores={"dense": 0.9},
    )


def grade_summary(name, questions):
    outcomes = grade_outcomes(questions, name)
    return GradeSummary(
        mean=mean(outcomes.scores),
        ok=len(outcomes.scores),
        grader_error=outcomes.grader_error,
        not_applicable=outcomes.not_applicable,
    )


def write_answer_results(
    tmp_path, questions, *, graders=("faithfulness",), judge_model="old-judge"
):
    """Write a kept answer run with the given hand-built question results."""
    golden_path = tmp_path / "golden.jsonl"
    write_golden_set(golden_path, [retrieval_question(question.id, []) for question in questions])
    path = tmp_path / "kept" / "dense.jsonl"
    write_ablation_run(
        path,
        AblationRunFile(
            run_id="20260101T000000Z",
            golden_set=GoldenSetRef(
                path=str(golden_path),
                sha256=file_sha256(golden_path),
                questions=len(questions),
            ),
            manifest=ManifestRef(path="manifest.jsonl", sha256="c" * 64),
            base_url="http://trelis.test",
            harness_version="0.1.0",
            run=AblationRun(
                config=RetrievalConfig(name="dense", techniques=("dense",)),
                top_k=10,
                started_at="2026-01-01T00:00:00+00:00",
                finished_at="2026-01-01T00:01:00+00:00",
                questions=tuple(questions),
                summary=RunSummary(
                    recall_at_5=None,
                    recall_at_10=None,
                    mrr=None,
                    ndcg_at_10=None,
                    scored=sum(q.status is QuestionStatus.SCORED for q in questions),
                    skipped=sum(q.status is QuestionStatus.SKIPPED for q in questions),
                    error=sum(q.status is QuestionStatus.ERROR for q in questions),
                    latency_p50=1.5,
                    latency_p95=1.5,
                    grades={name: grade_summary(name, questions) for name in graders},
                ),
                kind=RunKind.ANSWER,
                judge_model=judge_model,
                graders=tuple(graders),
                server=ServerVersion.from_json(VERSION),
            ),
        ),
    )
    return path, golden_path


def install_judge(monkeypatch, replies):
    """Answer each judge call with the next scripted reply."""
    import trelis_eval.cli as cli

    real_judge = cli.JudgeClient

    def judge_handler(_request):
        return httpx.Response(
            200,
            json={
                "choices": [
                    {
                        "message": {
                            "role": "assistant",
                            "content": replies.pop(0),
                        }
                    }
                ]
            },
        )

    def judge_factory(base_url, api_key, model, **kwargs):
        return real_judge(
            base_url,
            api_key,
            model,
            transport=httpx.MockTransport(judge_handler),
            **kwargs,
        )

    monkeypatch.setattr(cli, "JudgeClient", judge_factory)


def json_lines(path):
    return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]


def without(record, *names):
    return {name: value for name, value in record.items() if name not in names}


def test_answer_regrade_rewrites_the_grades_and_notes_the_original_file(
    tmp_path, monkeypatch, capsys
):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    old_faithfulness = Grade(score=0.0, rationale="old judgement", status=GradeStatus.OK)
    old_correctness = Grade(score=1.0, rationale="normalized match", status=GradeStatus.OK)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer. [1]",
            citations=(Citation(marker=1, chunk_id="chunk-1", document_id="doc-a"),),
            retrieved=(retrieved_record("chunk-1"),),
            grades={"correctness": old_correctness, "faithfulness": old_faithfulness},
        ),
        answer_question_result(
            "mhr-0001",
            "I could not find the answer in the provided sources.",
            grades={
                "correctness": Grade(score=0.0, rationale="wrong", status=GradeStatus.OK),
                "faithfulness": old_faithfulness,
            },
        ),
        answer_question_result("mhr-0002", None, status=QuestionStatus.SKIPPED),
        answer_question_result(
            "mhr-0003",
            None,
            status=QuestionStatus.ERROR,
            error="HTTP 500 (code 1000): boom",
        ),
    ]
    run_path, golden_path = write_answer_results(
        tmp_path, questions, graders=("correctness", "faithfulness")
    )
    install_judge(
        monkeypatch,
        [
            '{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}',
            '{"claims": [], "rationale": "a refusal"}',
        ],
    )
    server = ChunkServer({"chunk-1": chunk_payload("chunk-1")})
    out_dir = tmp_path / "regraded"

    code = main(
        [
            "answer",
            "regrade",
            str(run_path),
            "--golden",
            str(golden_path),
            "--out",
            str(out_dir),
            "--graders",
            "faithfulness",
        ],
        transport=httpx.MockTransport(server),
    )

    assert code == 0
    out_path = out_dir / run_path.name
    original = json_lines(run_path)
    output = json_lines(out_path)
    assert output[0]["regraded_from"] == run_path.name
    assert output[0]["regraded_from_sha256"] == file_sha256(run_path)
    assert "regraded_at" in output[0]
    assert output[0]["judge_model"] == "qwen3.8-flash"
    assert output[0]["graders"] == ["correctness", "faithfulness"]
    assert output[0]["grader_versions"] == {"correctness": 1, "faithfulness": 2}
    assert output[0]["grader_fingerprints"] == {
        "faithfulness": default_judge_specs()["faithfulness"].fingerprint
    }
    assert output[1]["grades"]["faithfulness"]["score"] == 1.0
    assert output[2]["grades"]["faithfulness"] == {
        "score": None,
        "rationale": "answer makes no factual claim",
        "status": "not_applicable",
    }
    assert output[1]["grades"]["correctness"] == original[1]["grades"]["correctness"]
    assert output[3] == original[3]
    assert output[4] == original[4]
    assert output[-1]["grades"]["faithfulness"] == {
        "mean": 1.0,
        "ok": 1,
        "grader_error": 0,
        "not_applicable": 1,
    }
    note = (
        "judge_model",
        "regraded_at",
        "regraded_from",
        "regraded_from_sha256",
        "grader_versions",
        "grader_fingerprints",
    )
    assert without(output[0], *note) == without(original[0], *note)
    for before, after in zip(original[1:-1], output[1:-1], strict=True):
        assert without(before, "grades") == without(after, "grades")
    assert without(output[-1], "grades") == without(original[-1], "grades")
    assert str(out_path) in capsys.readouterr().out

    report_dir = tmp_path / "reports"
    assert main(["report", str(out_path), "--out-dir", str(report_dir)]) == 0
    markdown = (report_dir / "ablation-matrix.md").read_text(encoding="utf-8")
    assert "Faithfulness" in markdown


def test_answer_regrade_writes_a_version_five_file_with_the_current_fingerprints(
    tmp_path, monkeypatch
):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer.",
            grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
        )
    ]
    run_path, _ = write_answer_results(tmp_path, questions)
    lines = json_lines(run_path)
    for line in lines:
        line["schema_version"] = 3
    del lines[0]["grader_fingerprints"]
    del lines[0]["variant"]
    run_path.write_text("\n".join(json.dumps(line) for line in lines) + "\n", encoding="utf-8")
    install_judge(
        monkeypatch,
        ['{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}'],
    )

    code = main(
        [
            "answer",
            "regrade",
            str(run_path),
            "--out",
            str(tmp_path / "regraded"),
        ],
        transport=httpx.MockTransport(lambda request: pytest.fail("unexpected request")),
    )

    assert code == 0
    header = json_lines(tmp_path / "regraded" / run_path.name)[0]
    assert header["schema_version"] == 5
    assert header["grader_fingerprints"] == {
        "faithfulness": default_judge_specs()["faithfulness"].fingerprint
    }


def test_answer_regrade_defaults_to_the_graders_the_run_recorded(tmp_path, monkeypatch):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer. [1]",
            citations=(Citation(marker=1, chunk_id="chunk-1", document_id="doc-a"),),
            retrieved=(retrieved_record("chunk-1"),),
            grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
        )
    ]
    run_path, _ = write_answer_results(tmp_path, questions)
    install_judge(
        monkeypatch,
        ['{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}'],
    )

    code = main(
        [
            "answer",
            "regrade",
            str(run_path),
            "--out",
            str(tmp_path / "regraded"),
        ],
        transport=httpx.MockTransport(ChunkServer({"chunk-1": chunk_payload("chunk-1")})),
    )

    assert code == 0
    output = json_lines(tmp_path / "regraded" / run_path.name)
    assert output[0]["graders"] == ["faithfulness"]
    assert output[0]["grader_versions"] == {"faithfulness": 2}
    assert output[1]["grades"]["faithfulness"]["score"] == 1.0


def test_answer_regrade_rejects_a_changed_golden_set(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer.",
            grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
        )
    ]
    run_path, golden_path = write_answer_results(tmp_path, questions)
    write_golden_set(golden_path, [retrieval_question("mhr-0009", [])])

    def should_not_be_called(request):
        pytest.fail("a Golden Set hash mismatch must fail before any request")

    code = main(
        [
            "answer",
            "regrade",
            str(run_path),
            "--golden",
            str(golden_path),
            "--out",
            str(tmp_path / "regraded"),
        ],
        transport=httpx.MockTransport(should_not_be_called),
    )

    assert code == 1
    error = capsys.readouterr().err
    assert error.startswith("error: ")
    assert "sha256" in error
    assert len(error.splitlines()) == 1
    assert not (tmp_path / "regraded").exists()


def test_answer_regrade_refuses_to_overwrite_its_input(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer.",
            grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
        )
    ]
    run_path, _ = write_answer_results(tmp_path, questions)

    def should_not_be_called(request):
        pytest.fail("an in-place regrade must fail before any request")

    code = main(
        ["answer", "regrade", str(run_path), "--out", str(run_path.parent)],
        transport=httpx.MockTransport(should_not_be_called),
    )

    assert code == 1
    error = capsys.readouterr().err
    assert "overwrite" in error
    assert len(error.splitlines()) == 1


def test_answer_regrade_marks_a_missing_chunk_and_keeps_going(tmp_path, monkeypatch):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer. [1]",
            citations=(Citation(marker=1, chunk_id="chunk-1", document_id="doc-a"),),
            retrieved=(retrieved_record("chunk-1"),),
            grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
        ),
        answer_question_result(
            "mhr-0001",
            "An answer. [1]",
            citations=(Citation(marker=1, chunk_id="gone", document_id="doc-a"),),
            retrieved=(retrieved_record("gone"),),
            grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
        ),
    ]
    run_path, golden_path = write_answer_results(tmp_path, questions)
    install_judge(
        monkeypatch,
        ['{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}'],
    )
    server = ChunkServer({"chunk-1": chunk_payload("chunk-1")})

    code = main(
        [
            "answer",
            "regrade",
            str(run_path),
            "--golden",
            str(golden_path),
            "--out",
            str(tmp_path / "regraded"),
            "--graders",
            "faithfulness",
            "--concurrency",
            "2",
        ],
        transport=httpx.MockTransport(server),
    )

    assert code == 0
    output = json_lines(tmp_path / "regraded" / run_path.name)
    assert output[1]["grades"]["faithfulness"]["score"] == 1.0
    failed = output[2]["grades"]["faithfulness"]
    assert failed["status"] == "grader_error"
    assert failed["score"] is None
    assert "could not be fetched" in failed["rationale"]
    assert sorted(server.requests) == ["chunk-1", "gone"]
    assert output[-1]["grades"]["faithfulness"]["grader_error"] == 1


def test_answer_regrade_reads_the_trelis_key_from_the_named_env(tmp_path, monkeypatch):
    monkeypatch.delenv("TRELIS_API_KEY", raising=False)
    monkeypatch.setenv("TRELIS_EVAL_KEY_ALICE", "alice-key-never-logged")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer. [1]",
            citations=(Citation(marker=1, chunk_id="chunk-1", document_id="doc-a"),),
            retrieved=(retrieved_record("chunk-1"),),
            grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
        )
    ]
    run_path, _ = write_answer_results(tmp_path, questions)
    install_judge(
        monkeypatch,
        ['{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}'],
    )
    server = ChunkServer({"chunk-1": chunk_payload("chunk-1")})
    out_dir = tmp_path / "regraded"

    code = main(
        [
            "answer",
            "regrade",
            str(run_path),
            "--out",
            str(out_dir),
            "--graders",
            "faithfulness",
            "--api-key-env",
            "TRELIS_EVAL_KEY_ALICE",
        ],
        transport=httpx.MockTransport(server),
    )

    assert code == 0
    assert server.authorizations == ["Bearer alice-key-never-logged"]
    raw = (out_dir / run_path.name).read_text(encoding="utf-8")
    assert "alice-key-never-logged" not in raw


def test_answer_regrade_concurrency_does_not_change_the_output(tmp_path, monkeypatch):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            f"mhr-000{index}",
            "An answer. [1]",
            citations=(Citation(marker=1, chunk_id=f"chunk-{index}", document_id="doc-a"),),
            retrieved=(retrieved_record(f"chunk-{index}"),),
            grades={"faithfulness": Grade(0.0, "old", GradeStatus.OK)},
        )
        for index in range(2)
    ]
    run_path, _ = write_answer_results(tmp_path, questions)
    reply = '{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}'
    chunks = {f"chunk-{index}": chunk_payload(f"chunk-{index}") for index in range(2)}
    first = tmp_path / "first"
    second = tmp_path / "second"

    install_judge(monkeypatch, [reply, reply, reply, reply])
    assert (
        main(
            [
                "answer",
                "regrade",
                str(run_path),
                "--out",
                str(first),
                "--graders",
                "faithfulness",
                "--concurrency",
                "1",
            ],
            transport=httpx.MockTransport(ChunkServer(chunks)),
        )
        == 0
    )
    assert (
        main(
            [
                "answer",
                "regrade",
                str(run_path),
                "--out",
                str(second),
                "--graders",
                "faithfulness",
                "--concurrency",
                "4",
            ],
            transport=httpx.MockTransport(ChunkServer(chunks)),
        )
        == 0
    )

    one = json_lines(first / run_path.name)
    four = json_lines(second / run_path.name)
    for before, after in zip(one, four, strict=True):
        assert without(before, "regraded_at") == without(after, "regraded_at")


def test_gate_passes_a_regraded_candidate_against_the_original_baseline(
    tmp_path, monkeypatch, capsys
):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer.",
            grades={"faithfulness": Grade(1.0, "supported", GradeStatus.OK)},
        )
    ]
    run_path, _ = write_answer_results(tmp_path, questions)
    baseline = tmp_path / "baseline"
    baseline.mkdir()
    (baseline / run_path.name).write_bytes(run_path.read_bytes())
    install_judge(
        monkeypatch,
        ['{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}'],
    )
    candidate = tmp_path / "candidate"

    assert (
        main(
            [
                "answer",
                "regrade",
                str(run_path),
                "--out",
                str(candidate),
                "--graders",
                "faithfulness",
            ],
            transport=httpx.MockTransport(
                lambda request: pytest.fail(f"no Chunk request was expected: {request.url}")
            ),
        )
        == 0
    )

    code = main(
        [
            "gate",
            "--baseline",
            str(baseline),
            "--candidate",
            str(candidate),
            "--metrics",
            "faithfulness",
        ]
    )

    assert code == 0
    output = capsys.readouterr().out
    assert "faithfulness" in output
    assert "PASS" in output


def test_report_accepts_labels_from_the_file_a_run_was_regraded_from(tmp_path, monkeypatch, capsys):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer.",
            grades={"faithfulness": Grade(1.0, "supported", GradeStatus.OK)},
        )
    ]
    run_path, _ = write_answer_results(tmp_path, questions)
    labels = tmp_path / "labels.jsonl"
    monkeypatch.setattr("builtins.input", lambda: "y")

    def no_request(request):
        pytest.fail(f"no request was expected: {request.url}")

    assert (
        main(
            [
                "calibrate",
                "label",
                "--run",
                str(run_path),
                "--labels-out",
                str(labels),
                "--size",
                "1",
                "--seed",
                "1",
            ],
            transport=httpx.MockTransport(no_request),
        )
        == 0
    )
    assert json.loads(labels.read_text(encoding="utf-8").splitlines()[0])["run"][
        "sha256"
    ] == file_sha256(run_path)

    install_judge(
        monkeypatch,
        ['{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}'],
    )
    regraded = tmp_path / "regraded"
    assert (
        main(
            [
                "answer",
                "regrade",
                str(run_path),
                "--out",
                str(regraded),
                "--graders",
                "faithfulness",
            ],
            transport=httpx.MockTransport(no_request),
        )
        == 0
    )
    regraded_path = regraded / run_path.name
    assert file_sha256(regraded_path) != file_sha256(run_path)

    report_dir = tmp_path / "reports"
    code = main(
        [
            "report",
            str(regraded_path),
            "--labels",
            str(labels),
            "--resamples",
            "50",
            "--out-dir",
            str(report_dir),
        ]
    )

    assert code == 0
    markdown = (report_dir / "ablation-matrix.md").read_text(encoding="utf-8")
    assert "## Judge calibration" in markdown
    assert "Faithfulness" in markdown
    assert capsys.readouterr().err == ""


def test_calibrate_label_reads_a_regraded_run(tmp_path, monkeypatch):
    monkeypatch.setenv("TRELIS_API_KEY", "test-key")
    monkeypatch.setenv("TRELIS_BASE_URL", "http://trelis.test")
    set_judge_env(monkeypatch)
    questions = [
        answer_question_result(
            "mhr-0000",
            "An answer.",
            grades={"faithfulness": Grade(1.0, "supported", GradeStatus.OK)},
        )
    ]
    run_path, _ = write_answer_results(tmp_path, questions)
    install_judge(
        monkeypatch,
        ['{"claims": [{"claim": "An answer.", "supported": true}], "rationale": "supported"}'],
    )
    regraded = tmp_path / "regraded"
    assert (
        main(
            [
                "answer",
                "regrade",
                str(run_path),
                "--out",
                str(regraded),
                "--graders",
                "faithfulness",
            ],
            transport=httpx.MockTransport(
                lambda request: pytest.fail(f"no request was expected: {request.url}")
            ),
        )
        == 0
    )
    regraded_path = regraded / run_path.name
    labels = tmp_path / "labels.jsonl"
    monkeypatch.setattr("builtins.input", lambda: "y")

    code = main(
        [
            "calibrate",
            "label",
            "--run",
            str(regraded_path),
            "--labels-out",
            str(labels),
            "--size",
            "1",
            "--seed",
            "1",
        ],
        transport=httpx.MockTransport(
            lambda request: pytest.fail(f"no request was expected: {request.url}")
        ),
    )

    assert code == 0
    header = json.loads(labels.read_text(encoding="utf-8").splitlines()[0])
    assert header["run"]["sha256"] == file_sha256(regraded_path)
