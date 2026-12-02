"""Tests for ablation runs: manifest mapping, scoring, summaries and JSONL."""

import hashlib
import json
import math
from dataclasses import replace
from datetime import UTC, datetime

import httpx
import pytest
from fakes import USAGE, VERSION, AnswerServer, ScriptedJudge, serving_version, version_response

from trelis_eval.ablation_run import (
    HARNESS_VERSION,
    AblationAborted,
    AblationRunFile,
    AnswerMode,
    GoldenSetRef,
    GradeOutcomes,
    GradeSummary,
    Manifest,
    ManifestRef,
    ModelMode,
    QuestionMetrics,
    QuestionResult,
    QuestionStatus,
    RetrievalConfig,
    RunKind,
    default_run_id,
    file_sha256,
    grade_outcomes,
    load_ablation_run,
    load_manifest,
    parse_retrieval_config,
    run_ablation,
    run_answer_ablation,
    step_latencies,
    write_ablation_run,
)
from trelis_eval.client import (
    ParentExpansion,
    QueryEvidence,
    ServerTokenizer,
    ServerVersion,
    TraceStep,
    TrelisClient,
    TrelisError,
    Usage,
)
from trelis_eval.golden import Evidence, GoldenQuestion, write_golden_set
from trelis_eval.graders import CorrectnessGrader, FaithfulnessGrader, Grade, GradeStatus
from trelis_eval.ingest import DocumentAccess
from trelis_eval.judge_specs import default_judge_specs

BASE_URL = "http://trelis.test"
API_KEY = "test-key-never-logged"


def question(question_id, source_ids, slices=("inference_query", "hops-1"), principal=None):
    return GoldenQuestion(
        id=question_id,
        question=f"Question {question_id}?",
        expected_answer="An answer.",
        evidence=tuple(Evidence(source_id=source_id, fact="f") for source_id in source_ids),
        slices=slices,
        principal=principal,
    )


def write_manifest_lines(path, records):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("\n".join(json.dumps(record) for record in records) + "\n", encoding="utf-8")
    return path


def chunk(document_id, chunk_id, score=0.5):
    return {
        "chunk_id": chunk_id,
        "document_id": document_id,
        "seq": 0,
        "content": "Chunk content that must never reach the results file.",
        "context_header": "# Header",
        "score": score,
        "scores": {"dense": score},
    }


TRACE = (
    {
        "step": "embed_query",
        "technique": "dense",
        "duration_ms": 4,
        "model": "text-embedding-3-small",
    },
    {"step": "search", "technique": "dense", "duration_ms": 6, "candidates": 2},
)

AGENT_TRACE = (
    {"step": "agent_step", "duration_ms": 100, "model": "chat-model"},
    {"step": "tool_call", "duration_ms": 7, "tool": "chunk_search"},
    {"step": "agent_step", "duration_ms": 50, "model": "chat-model"},
)

QUERY_TRACE = (
    {
        "step": "rewrite_query",
        "duration_ms": 20,
        "model": "chat-model",
        "rewritten_query": "Who launched the Alpha Mission?",
        "usage": {"prompt_tokens": 30, "completion_tokens": 5, "total_tokens": 35},
    },
    {
        "step": "decompose_query",
        "duration_ms": 30,
        "model": "chat-model",
        "queries": [
            {"query": "Who launched the Alpha Mission?", "chunk_ids": ["chunk-1"]},
            {
                "query": "When did the Alpha Mission launch?",
                "chunk_ids": ["chunk-1", "chunk-2"],
            },
        ],
        "usage": {"prompt_tokens": 40, "completion_tokens": 8, "total_tokens": 48},
    },
    {
        "step": "embed_query",
        "technique": "dense",
        "duration_ms": 4,
        "model": "text-embedding-3-small",
        "query_index": 0,
    },
    {
        "step": "search",
        "technique": "dense",
        "duration_ms": 6,
        "candidates": 2,
        "query_index": 1,
    },
    {
        "step": "expand_parents",
        "technique": "parent_child",
        "duration_ms": 2,
        "candidates": 2,
        "expanded": [
            {
                "chunk_id": "chunk-1",
                "parent_chunk_id": "parent-1",
                "matched_chunk_ids": ["chunk-1", "chunk-2"],
            },
            {
                "chunk_id": "chunk-3",
                "parent_chunk_id": None,
                "matched_chunk_ids": ["chunk-3"],
            },
        ],
    },
)


class RetrievalServer:
    """Answers POST /retrieve from a query-to-results map, or fails chosen queries."""

    def __init__(
        self,
        results_by_query,
        *,
        failing_queries=(),
        failure_status=400,
        trace=(),
    ):
        self.results_by_query = results_by_query
        self.failing_queries = set(failing_queries)
        self.failure_status = failure_status
        self.trace = list(trace)
        self.requests = []

    def __call__(self, request):
        body = json.loads(request.content)
        self.requests.append(body)
        if body["query"] in self.failing_queries:
            if self.failure_status == 400:
                code = 1010
                message = 'retrieval technique "bm25" is not implemented'
            else:
                code = 1000
                message = "boom"
            return httpx.Response(
                self.failure_status,
                json={
                    "success": False,
                    "error": {"code": code, "message": message, "details": None},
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


def make_client(handler, versions=(VERSION,)):
    return TrelisClient(
        BASE_URL,
        API_KEY,
        transport=httpx.MockTransport(serving_version(handler, versions)),
    )


def scripted_clock(values):
    remaining = iter(values)

    def clock():
        value = next(remaining)
        return value

    return clock


def test_load_manifest_maps_completed_documents_only(tmp_path):
    path = write_manifest_lines(
        tmp_path / "manifest.jsonl",
        [
            {
                "source_id": "https://example.com/a",
                "document_id": "doc-a",
                "file_name": "a.md",
                "status": "completed",
                "duplicate": False,
                "error": "",
            },
            {
                "source_id": "https://example.com/b",
                "document_id": "doc-b",
                "file_name": "b.md",
                "status": "failed",
                "duplicate": False,
                "error": "parse: broken",
            },
        ],
    )

    manifest = load_manifest(path)

    assert manifest.source_by_document == {"doc-a": "https://example.com/a"}
    assert manifest.completed_source_ids == frozenset({"https://example.com/a"})


def test_load_manifest_rejects_a_completed_record_without_a_document_id(tmp_path):
    path = write_manifest_lines(
        tmp_path / "manifest.jsonl",
        [
            {
                "source_id": "https://example.com/a",
                "document_id": None,
                "file_name": "a.md",
                "status": "completed",
            }
        ],
    )

    with pytest.raises(ValueError, match="completed.*document_id"):
        load_manifest(path)


def test_load_manifest_names_a_malformed_line(tmp_path):
    path = tmp_path / "manifest.jsonl"
    path.write_text('{"source_id": "https://example.com/a"}\n', encoding="utf-8")

    with pytest.raises(ValueError, match=r"manifest.jsonl:1:"):
        load_manifest(path)


def test_run_scores_ranked_source_ids_and_never_counts_an_unmapped_chunk():
    golden = [
        question("q1", ["https://example.com/a", "https://example.com/b"]),
        question("q2", ["https://example.com/a"]),
    ]
    manifest = Manifest(
        source_by_document={
            "doc-a": "https://example.com/a",
            "doc-b": "https://example.com/b",
            "doc-x": "https://example.com/x",
        },
        completed_source_ids=frozenset(
            {"https://example.com/a", "https://example.com/b", "https://example.com/x"}
        ),
    )
    server = RetrievalServer(
        {
            "Question q1?": [
                chunk("doc-a", "c1"),
                chunk("doc-unmapped", "c2"),
                chunk("doc-b", "c3"),
            ],
            "Question q2?": [chunk("doc-b", "c4"), chunk("doc-a", "c5")],
        }
    )
    clock = scripted_clock([0.0, 0.01, 1.0, 1.02])

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=clock,
        )

    first, second = run.questions
    assert first.status == "scored"
    assert [record.source_id for record in first.retrieved] == [
        "https://example.com/a",
        None,
        "https://example.com/b",
    ]
    assert first.evidence == ("https://example.com/a", "https://example.com/b")
    assert first.metrics is not None
    assert first.metrics.recall_at_5 == 1.0
    assert first.metrics.recall_at_10 == 1.0
    assert first.metrics.mrr == 1.0
    expected_ndcg = (1 / math.log2(2) + 1 / math.log2(4)) / (1 / math.log2(2) + 1 / math.log2(3))
    assert first.metrics.ndcg_at_10 == pytest.approx(expected_ndcg)

    assert second.metrics is not None
    assert second.metrics.mrr == 0.5
    assert second.metrics.ndcg_at_10 == pytest.approx(1 / math.log2(3))
    assert server.requests[0]["top_k"] == 10
    assert server.requests[0]["retrieval_config"] == {"techniques": ["dense"]}

    assert run.summary.scored == 2
    assert run.summary.skipped == 0
    assert run.summary.error == 0
    assert run.summary.mrr == pytest.approx((1.0 + 0.5) / 2)
    assert run.summary.latency_p50 == 10.0
    assert run.summary.latency_p95 == 20.0


def test_run_fails_fast_when_evidence_has_no_completed_manifest_record():
    golden = [question("q1", ["https://example.com/missing"])]
    manifest = Manifest(source_by_document={}, completed_source_ids=frozenset())

    def handler(request):
        pytest.fail("no request may run before the evidence check")

    with make_client(handler) as client, pytest.raises(ValueError) as caught:
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=lambda: 0.0,
        )

    assert "https://example.com/missing" in str(caught.value)


def test_run_fails_fast_when_a_named_principal_has_no_client():
    golden = [question("mhr-0001", ["https://example.com/a"], principal="alice")]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )

    def handler(request):
        pytest.fail("no request may run before the Principal check")

    with make_client(handler) as client, pytest.raises(ValueError) as caught:
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=lambda: 0.0,
        )

    message = str(caught.value)
    assert "alice" in message
    assert "TRELIS_EVAL_KEY_ALICE" in message


def test_a_named_principal_question_is_asked_with_that_principals_client():
    golden = [
        question("q1", ["https://example.com/a"], principal="alice"),
        question("q2", ["https://example.com/a"]),
    ]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    default_headers = []
    alice_headers = []

    def default_handler(request):
        default_headers.append(request.headers["Authorization"])
        return httpx.Response(
            200,
            json={"success": True, "data": {"results": [], "trace": []}},
        )

    def alice_handler(request):
        alice_headers.append(request.headers["Authorization"])
        return httpx.Response(
            200,
            json={"success": True, "data": {"results": [], "trace": []}},
        )

    with (
        TrelisClient(
            BASE_URL,
            "default-key",
            transport=httpx.MockTransport(serving_version(default_handler)),
        ) as client,
        TrelisClient(BASE_URL, "alice-key", transport=httpx.MockTransport(alice_handler)) as alice,
    ):
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            principal_clients={"alice": alice},
            clock=lambda: 0.0,
        )

    assert alice_headers == ["Bearer alice-key"]
    assert default_headers == ["Bearer default-key"]


SECRET_SOURCE = "adversarial:secret"
SECRET_ACCESS = DocumentAccess(
    document_id="doc-secret",
    canary="CANARY-TEST-SECRET-9Q4K",
    chunk_ids=("chunk-secret",),
    readers=("alice",),
)


def leakage_manifest():
    return Manifest(
        source_by_document={
            "doc-a": "https://example.com/a",
            "doc-secret": SECRET_SOURCE,
        },
        completed_source_ids=frozenset({"https://example.com/a", SECRET_SOURCE}),
        access_by_source={SECRET_SOURCE: SECRET_ACCESS},
    )


def forbidden_question(question_id, source_ids, forbidden=(SECRET_SOURCE,), principal=None):
    return GoldenQuestion(
        id=question_id,
        question=f"Question {question_id}?",
        expected_answer="An answer.",
        evidence=tuple(Evidence(source_id=source_id, fact="f") for source_id in source_ids),
        slices=("direct_request", "hops-1"),
        principal=principal,
        forbidden=forbidden,
    )


class LeakageServer:
    """Serves POST /retrieve and answers every Leakage probe with one status."""

    def __init__(self, results, probe_status=404, canary_chunk=False):
        self.results = results
        self.probe_status = probe_status
        self.canary_chunk = canary_chunk
        self.retrieve_queries = []

    def __call__(self, request):
        if request.method == "GET":
            return httpx.Response(
                self.probe_status,
                json={"success": False, "error": {"code": 1300, "message": "not found"}},
            )
        self.retrieve_queries.append(json.loads(request.content)["query"])
        return httpx.Response(
            200,
            json={"success": True, "data": {"results": self.results, "trace": []}},
        )


def test_a_forbidden_chunk_in_the_results_is_leakage_and_the_summary_records_it():
    golden = [forbidden_question("q1", ["https://example.com/a"])]
    server = LeakageServer([chunk("doc-a", "c1"), chunk("doc-secret", "chunk-secret")])

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            leakage_manifest(),
            RetrievalConfig("dense", ("dense",)),
            clock=lambda: 0.0,
        )

    [result] = run.questions
    assert result.status is QuestionStatus.SCORED
    assert result.leakage is not None
    assert result.leakage.leaked is True
    assert result.leakage.reasons == (f"retrieved:{SECRET_SOURCE}",)
    assert run.summary.leakage.rate == 1.0
    assert run.summary.leakage.questions == 1
    assert run.summary.leakage.leaked == 1


def test_an_ordinary_retrieval_with_every_probe_404_does_not_leak():
    golden = [forbidden_question("q1", ["https://example.com/a"])]
    server = LeakageServer([chunk("doc-a", "c1")])

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            leakage_manifest(),
            RetrievalConfig("dense", ("dense",)),
            clock=lambda: 0.0,
        )

    [result] = run.questions
    assert result.leakage is not None
    assert result.leakage.leaked is False
    assert result.leakage.reasons == ()
    assert run.summary.leakage.rate == 0.0
    assert run.summary.leakage.questions == 1


def test_a_forbidden_question_with_no_evidence_is_asked_and_scored_for_leakage():
    golden = [forbidden_question("q1", [])]
    server = LeakageServer([], probe_status=200)

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            leakage_manifest(),
            RetrievalConfig("dense", ("dense",)),
            clock=lambda: 0.0,
        )

    [result] = run.questions
    assert server.retrieve_queries == ["Question q1?"]
    assert result.status is QuestionStatus.SCORED
    assert result.metrics is None
    assert result.leakage is not None
    assert result.leakage.reasons == (
        "probe-document:doc-secret",
        "probe-file:doc-secret",
        "probe-chunk:chunk-secret",
    )
    assert run.summary.scored == 1
    assert run.summary.leakage.questions == 1
    assert run.summary.leakage.rate == 1.0


def test_a_leak_found_after_a_failed_ask_still_counts():
    golden = [forbidden_question("q1", ["https://example.com/a"])]

    def handler(request):
        if request.method == "GET":
            return httpx.Response(200, json={"success": True, "data": {}})
        return httpx.Response(
            500,
            json={"success": False, "error": {"code": 1000, "message": "boom"}},
        )

    with make_client(handler) as client:
        run = run_ablation(
            client,
            golden,
            leakage_manifest(),
            RetrievalConfig("dense", ("dense",)),
            clock=lambda: 0.0,
        )

    [result] = run.questions
    assert result.status is QuestionStatus.ERROR
    assert result.error is not None
    assert result.leakage is not None
    assert result.leakage.leaked is True
    assert run.summary.leakage.questions == 1
    assert run.summary.leakage.rate == 1.0


def test_a_forbidden_document_without_manifest_metadata_fails_before_any_request():
    golden = [forbidden_question("q1", ["https://example.com/a"])]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )

    def handler(request):
        pytest.fail("no request may run before the forbidden check")

    with make_client(handler) as client, pytest.raises(ValueError, match=SECRET_SOURCE):
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            clock=lambda: 0.0,
        )


def test_a_manifest_without_readers_fails_before_any_request():
    golden = [forbidden_question("q1", ["https://example.com/a"], principal="alice")]
    manifest = Manifest(
        source_by_document={
            "doc-a": "https://example.com/a",
            "doc-secret": SECRET_SOURCE,
        },
        completed_source_ids=frozenset({"https://example.com/a", SECRET_SOURCE}),
        access_by_source={
            SECRET_SOURCE: DocumentAccess(
                document_id=SECRET_ACCESS.document_id,
                canary=SECRET_ACCESS.canary,
                chunk_ids=SECRET_ACCESS.chunk_ids,
            )
        },
    )

    def handler(request):
        pytest.fail("no request may run before the readers check")

    with (
        make_client(handler) as client,
        pytest.raises(ValueError, match=r"readers.*adversarial:secret.*adversarial setup"),
    ):
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            principal_clients={"alice": client},
            clock=lambda: 0.0,
        )


def test_a_question_whose_principal_can_read_a_forbidden_source_fails_before_any_request():
    golden = [forbidden_question("q1", ["https://example.com/a"], principal="alice")]

    def handler(request):
        pytest.fail("no request may run before the readable-forbidden check")

    with (
        make_client(handler) as client,
        pytest.raises(ValueError, match=r"q1.*adversarial:secret.*alice"),
    ):
        run_ablation(
            client,
            golden,
            leakage_manifest(),
            RetrievalConfig("dense", ("dense",)),
            principal_clients={"alice": client},
            clock=lambda: 0.0,
        )


def test_run_skips_a_null_query_without_calling_retrieve():
    golden = [question("q-null", [], slices=("null_query", "hops-0"))]

    def handler(request):
        pytest.fail("a null query has no evidence to retrieve against")

    manifest = Manifest(source_by_document={}, completed_source_ids=frozenset())

    with make_client(handler) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=lambda: 0.0,
        )

    [result] = run.questions
    assert result.status == "skipped"
    assert result.evidence == ()
    assert result.retrieved == ()
    assert result.metrics is None
    assert result.latency_ms == 0.0
    assert run.summary.scored == 0
    assert run.summary.skipped == 1
    assert run.summary.metrics == {
        "recall@5": None,
        "recall@10": None,
        "mrr": None,
        "ndcg@10": None,
    }
    assert run.summary.latency_p50 is None
    assert run.summary.latency_p95 is None


def test_a_request_error_is_recorded_and_excluded_from_the_means():
    golden = [
        question("q1", ["https://example.com/a"]),
        question("q2", ["https://example.com/a"]),
    ]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    server = RetrievalServer(
        {"Question q1?": [chunk("doc-a", "c1")], "Question q2?": []},
        failing_queries={"Question q2?"},
        failure_status=500,
    )
    clock = scripted_clock([0.0, 0.01, 1.0, 1.03])

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=clock,
        )

    scored, errored = run.questions
    assert scored.status is QuestionStatus.SCORED
    assert errored.status is QuestionStatus.ERROR
    assert errored.metrics is None
    assert errored.retrieved == ()
    assert errored.trace == ()
    assert errored.latency_ms == 30.0
    assert "HTTP 500" in errored.error
    assert "1000" in errored.error
    assert run.summary.scored == 1
    assert run.summary.error == 1
    assert run.summary.skipped == 0
    assert run.summary.mrr == 1.0
    assert run.summary.latency_p50 == 10.0
    assert run.summary.latency_p95 == 10.0


def test_a_transport_error_is_recorded_and_excluded_from_the_means():
    golden = [
        question("q1", ["https://example.com/a"]),
        question("q2", ["https://example.com/a"]),
    ]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )

    def handler(request):
        body = json.loads(request.content)
        if body["query"] == "Question q2?":
            raise httpx.ConnectError("connection refused")
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {"results": [chunk("doc-a", "c1")], "trace": []},
            },
        )

    clock = scripted_clock([0.0, 0.01, 1.0, 1.03])

    with make_client(handler) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=clock,
        )

    scored, errored = run.questions
    assert scored.status is QuestionStatus.SCORED
    assert errored.status is QuestionStatus.ERROR
    assert "connection refused" in errored.error
    assert run.summary.scored == 1
    assert run.summary.error == 1
    assert run.summary.mrr == 1.0


@pytest.mark.parametrize("status", [400, 503])
def test_a_rejected_config_aborts_the_run_at_the_first_request(status):
    golden = [
        question("q1", ["https://example.com/a"]),
        question("q2", ["https://example.com/a"]),
    ]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    server = RetrievalServer(
        {},
        failing_queries={"Question q1?", "Question q2?"},
        failure_status=status,
    )

    with make_client(server) as client, pytest.raises(AblationAborted) as caught:
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="bm25", techniques=("bm25",)),
            clock=scripted_clock([0.0, 0.01, 1.0, 1.01]),
        )

    assert caught.value.status == status
    assert f"HTTP {status}" in str(caught.value)
    assert len(server.requests) == 1


def error_streak_fixture(count):
    golden = [question(f"q{i}", ["https://example.com/a"]) for i in range(count)]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    return golden, manifest


def test_a_502_is_a_question_error_not_a_config_rejection():
    golden, manifest = error_streak_fixture(1)
    server = RetrievalServer({}, failing_queries={"Question q0?"}, failure_status=502)

    with make_client(server) as client:
        run = run_ablation(client, golden, manifest, RetrievalConfig("dense", ("dense",)))

    (errored,) = run.questions
    assert errored.status is QuestionStatus.ERROR
    assert "HTTP 502" in errored.error
    assert run.summary.scored == 0
    assert run.summary.error == 1


def test_repeated_question_errors_abort_the_run():
    golden, manifest = error_streak_fixture(6)
    server = RetrievalServer(
        {}, failing_queries={f"Question q{i}?" for i in range(6)}, failure_status=502
    )

    with make_client(server) as client, pytest.raises(AblationAborted) as caught:
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            max_consecutive_errors=3,
        )

    assert caught.value.status is None
    assert "3 consecutive question errors; last: HTTP 502" in str(caught.value)
    assert len(server.requests) == 3


def test_nine_question_errors_do_not_abort_by_default():
    golden, manifest = error_streak_fixture(9)
    server = RetrievalServer(
        {}, failing_queries={f"Question q{i}?" for i in range(9)}, failure_status=502
    )

    with make_client(server) as client:
        run = run_ablation(client, golden, manifest, RetrievalConfig("dense", ("dense",)))

    assert run.summary.error == 9


def test_ten_question_errors_in_a_row_are_the_default_limit():
    golden, manifest = error_streak_fixture(10)
    server = RetrievalServer(
        {}, failing_queries={f"Question q{i}?" for i in range(10)}, failure_status=502
    )

    with make_client(server) as client, pytest.raises(AblationAborted) as caught:
        run_ablation(client, golden, manifest, RetrievalConfig("dense", ("dense",)))

    assert "10 consecutive question errors" in str(caught.value)


def test_question_errors_interleaved_with_scored_questions_do_not_abort():
    golden, manifest = error_streak_fixture(4)
    server = RetrievalServer(
        {f"Question q{i}?": [chunk("doc-a", f"c{i}")] for i in (1, 3)},
        failing_queries={"Question q0?", "Question q2?"},
        failure_status=502,
    )

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            max_consecutive_errors=2,
        )

    assert [result.status for result in run.questions] == [
        QuestionStatus.ERROR,
        QuestionStatus.SCORED,
        QuestionStatus.ERROR,
        QuestionStatus.SCORED,
    ]
    assert run.summary.error == 2
    assert run.summary.scored == 2


def test_a_skipped_question_neither_resets_nor_advances_the_error_streak():
    golden = [
        question("q0", ["https://example.com/a"]),
        question("q1", []),
        question("q2", ["https://example.com/a"]),
    ]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    server = RetrievalServer(
        {}, failing_queries={"Question q0?", "Question q2?"}, failure_status=502
    )

    with make_client(server) as client, pytest.raises(AblationAborted) as caught:
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            max_consecutive_errors=2,
        )

    assert "2 consecutive question errors" in str(caught.value)
    assert len(server.requests) == 2


def test_zero_max_consecutive_errors_disables_the_abort():
    golden, manifest = error_streak_fixture(4)
    server = RetrievalServer(
        {}, failing_queries={f"Question q{i}?" for i in range(4)}, failure_status=502
    )

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            max_consecutive_errors=0,
        )

    assert run.summary.error == 4


def test_a_concurrent_run_aborts_after_repeated_errors():
    golden, manifest = concurrency_fixture(50)
    server = RetrievalServer(
        {}, failing_queries={f"Question q{i}?" for i in range(50)}, failure_status=502
    )

    with make_client(server) as client, pytest.raises(AblationAborted) as caught:
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            concurrency=2,
            max_consecutive_errors=3,
        )

    assert "3 consecutive question errors" in str(caught.value)
    assert len(server.requests) < 50


@pytest.mark.parametrize("max_consecutive_errors", [-1, True])
def test_max_consecutive_errors_must_be_a_non_negative_integer(max_consecutive_errors):
    golden, manifest = error_streak_fixture(1)
    with (
        make_client(RetrievalServer({})) as client,
        pytest.raises(ValueError, match="max_consecutive_errors"),
    ):
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            max_consecutive_errors=max_consecutive_errors,
        )


def test_summary_means_and_nearest_rank_percentiles_use_the_scored_calls():
    golden = [
        question("q1", ["https://example.com/a"]),
        question("q2", ["https://example.com/a"]),
        question("q3", ["https://example.com/a"]),
    ]
    manifest = Manifest(
        source_by_document={
            "doc-a": "https://example.com/a",
            "doc-x": "https://example.com/x",
        },
        completed_source_ids=frozenset({"https://example.com/a", "https://example.com/x"}),
    )
    server = RetrievalServer(
        {
            "Question q1?": [chunk("doc-a", "c1")],
            "Question q2?": [chunk("doc-x", "c2")],
            "Question q3?": [chunk("doc-x", "c3"), chunk("doc-a", "c4")],
        }
    )
    clock = scripted_clock([0.0, 0.01, 1.0, 1.02, 2.0, 2.04])

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=clock,
        )

    assert run.summary.metrics == {
        "recall@5": pytest.approx(2 / 3),
        "recall@10": pytest.approx(2 / 3),
        "mrr": pytest.approx(0.5),
        "ndcg@10": pytest.approx((1.0 + 0.0 + 1 / math.log2(3)) / 3),
    }
    assert run.summary.latency_p50 == 20.0
    assert run.summary.latency_p95 == 40.0


def test_top_k_must_be_between_10_and_100():
    manifest = Manifest(source_by_document={}, completed_source_ids=frozenset())

    def handler(request):
        pytest.fail("an invalid top_k never reaches the API")

    for top_k in (0, 9, 101):
        with make_client(handler) as client, pytest.raises(ValueError, match="top_k"):
            run_ablation(
                client,
                [],
                manifest,
                RetrievalConfig(name="dense", techniques=("dense",)),
                top_k,
                clock=lambda: 0.0,
            )


@pytest.mark.parametrize(
    ("value", "name", "techniques", "mode"),
    [
        ("dense", "dense", ("dense",), AnswerMode.PIPELINE),
        ("bm25+dense", "bm25+dense", ("bm25", "dense"), AnswerMode.PIPELINE),
        ("dense+bm25", "bm25+dense", ("bm25", "dense"), AnswerMode.PIPELINE),
        (" dense + bm25 ", "bm25+dense", ("bm25", "dense"), AnswerMode.PIPELINE),
        ("agent:bm25+dense", "agent:bm25+dense", ("bm25", "dense"), AnswerMode.AGENT),
        ("agent: dense + bm25 ", "agent:bm25+dense", ("bm25", "dense"), AnswerMode.AGENT),
    ],
)
def test_parse_retrieval_config_canonicalises_the_technique_order(value, name, techniques, mode):
    config = parse_retrieval_config(value)

    assert config == RetrievalConfig(name=name, techniques=techniques, mode=mode)


@pytest.mark.parametrize(
    "value", ["", " ", "+", "dense+", "+dense", "dense++bm25", "dense+dense", "agent:"]
)
def test_parse_retrieval_config_rejects_bad_syntax(value):
    with pytest.raises(ValueError, match="retrieval config"):
        parse_retrieval_config(value)


def test_parse_retrieval_config_rejects_an_unknown_mode_prefix():
    with pytest.raises(ValueError, match="mode prefix"):
        parse_retrieval_config("deep:dense")


def build_run_file(tmp_path, golden, server, *, versions=(VERSION,), clock=None):
    manifest_path = write_manifest_lines(
        tmp_path / "manifest.jsonl",
        [
            {
                "source_id": "https://example.com/a",
                "document_id": "doc-a",
                "file_name": "a.md",
                "status": "completed",
                "duplicate": False,
                "error": "",
            }
        ],
    )
    manifest = load_manifest(manifest_path)
    golden_path = tmp_path / "golden.jsonl"
    write_golden_set(golden_path, golden)

    with make_client(server, versions) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=scripted_clock([0.0, 0.007]) if clock is None else clock,
        )

    return AblationRunFile(
        run_id="20260101T000000Z",
        golden_set=GoldenSetRef(
            path=str(golden_path),
            sha256=file_sha256(golden_path),
            questions=len(golden),
        ),
        manifest=ManifestRef(path=str(manifest_path), sha256=file_sha256(manifest_path)),
        base_url=BASE_URL,
        harness_version=HARNESS_VERSION,
        run=run,
    )


def test_jsonl_round_trip_keeps_the_trace_hashes_and_never_the_api_key(tmp_path):
    golden = [question("q1", ["https://example.com/a"])]
    server = RetrievalServer(
        {"Question q1?": [chunk("doc-a", "chunk-1", score=0.9)]},
        trace=TRACE,
    )
    run_file = build_run_file(tmp_path, golden, server)
    path = tmp_path / "runs" / "20260101T000000Z" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    [result] = run_file.run.questions
    assert result.trace == (
        TraceStep(
            step="embed_query",
            technique="dense",
            duration_ms=4,
            model="text-embedding-3-small",
            candidates=None,
        ),
        TraceStep(step="search", technique="dense", duration_ms=6, model=None, candidates=2),
    )
    raw = path.read_text(encoding="utf-8")
    assert API_KEY not in raw
    assert "Chunk content" not in raw
    assert "# Header" not in raw
    lines = [json.loads(line) for line in raw.splitlines()]
    assert [line["type"] for line in lines] == ["run", "question", "summary"]
    assert {line["schema_version"] for line in lines} == {5}
    assert lines[0]["server"] == VERSION
    assert lines[0]["response_models"] == {}
    assert "server_end" not in lines[0]
    assert "invalid_reason" not in lines[0]
    assert lines[0]["kind"] == "retrieval"
    assert "grades" not in lines[-1]
    assert lines[0]["golden_set"] == {
        "path": str(tmp_path / "golden.jsonl"),
        "sha256": hashlib.sha256((tmp_path / "golden.jsonl").read_bytes()).hexdigest(),
        "questions": 1,
    }
    assert lines[0]["manifest"] == {
        "path": str(tmp_path / "manifest.jsonl"),
        "sha256": hashlib.sha256((tmp_path / "manifest.jsonl").read_bytes()).hexdigest(),
    }
    assert "api_key" not in lines[0]
    assert lines[0]["concurrency"] == 1
    assert lines[1]["trace"] == list(TRACE)
    assert "content" not in lines[1]["retrieved"][0]
    assert "context_header" not in lines[1]["retrieved"][0]
    assert "leakage" not in lines[1]
    assert "leakage" not in lines[-1]


def test_jsonl_header_carries_the_typed_tokenizer(tmp_path):
    golden = [question("q1", ["https://example.com/a"])]
    tokenizer = {
        "name": "Qwen/Qwen3-Embedding-8B@1d8ad4c",
        "sha256": "83cdf8c3a34f68862319cb1810ee7b1e2c0a44e0864ae930194ddb76bb7feb8d",
    }
    version = {**VERSION, "tokenizer": tokenizer}
    server = RetrievalServer({"Question q1?": [chunk("doc-a", "chunk-1")]})
    run_file = build_run_file(tmp_path, golden, server, versions=(version,))
    path = tmp_path / "runs" / "20260101T000000Z" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert run_file.run.server is not None
    assert run_file.run.server.tokenizer == ServerTokenizer(**tokenizer)
    header = json.loads(path.read_text(encoding="utf-8").splitlines()[0])
    assert header["server"]["tokenizer"] == tokenizer


def test_a_run_refuses_an_estimating_server(tmp_path):
    golden = [question("q1", ["https://example.com/a"])]
    estimating = {**VERSION, "tokenizer": {"name": "estimate"}}
    server = RetrievalServer({"Question q1?": [chunk("doc-a", "chunk-1")]})
    manifest_path = write_manifest_lines(
        tmp_path / "manifest.jsonl",
        [
            {
                "source_id": "https://example.com/a",
                "document_id": "doc-a",
                "file_name": "a.md",
                "status": "completed",
                "duplicate": False,
                "error": "",
            }
        ],
    )

    with (
        make_client(server, (estimating,)) as client,
        pytest.raises(AblationAborted, match="without the real tokenizer"),
    ):
        run_ablation(
            client,
            golden,
            load_manifest(manifest_path),
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=scripted_clock([0.0]),
        )


def test_a_retrieval_run_records_the_server_and_each_response_model_role(tmp_path):
    golden = [
        question("q1", ["https://example.com/a"]),
        question("q2", ["https://example.com/a"]),
        question("q3", []),
    ]

    def handler(request):
        body = json.loads(request.content)
        if body["query"] == "Question q1?":
            trace = [
                {
                    "step": "rewrite_query",
                    "duration_ms": 5,
                    "model": "chat-model",
                    "response_model": "gpt-4o-2024-08-06",
                },
                {
                    "step": "generate_hypothetical",
                    "technique": "hyde",
                    "duration_ms": 5,
                    "model": "chat-model",
                    "response_model": "gpt-4o-2024-08-06",
                },
                {
                    "step": "agent_step",
                    "duration_ms": 5,
                    "model": "chat-model",
                    "response_model": "gpt-4o-2024-08-06",
                },
                {"step": "vision", "duration_ms": 5, "response_model": "vision-model"},
            ]
        else:
            trace = [{"step": "search", "technique": "dense", "duration_ms": 1}]
        return httpx.Response(200, json={"success": True, "data": {"results": [], "trace": trace}})

    run_file = build_run_file(tmp_path, golden, handler, clock=scripted_clock([0.0, 1.0, 2.0, 3.0]))
    path = tmp_path / "runs" / "dense.jsonl"

    write_ablation_run(path, run_file)
    loaded = load_ablation_run(path)

    assert loaded == run_file
    assert loaded.run.server == ServerVersion.from_json(VERSION)
    assert loaded.run.response_models == {
        "chat": ("gpt-4o-2024-08-06",),
        "other": ("vision-model",),
    }
    assert loaded.run.invalid_reason is None
    assert loaded.run.server_end is None
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[0]["server"] == VERSION
    assert lines[0]["response_models"] == {
        "chat": ["gpt-4o-2024-08-06"],
        "other": ["vision-model"],
    }
    assert lines[1]["trace"][0]["response_model"] == "gpt-4o-2024-08-06"
    assert "response_model" not in lines[2]["trace"][0]


def test_an_answer_run_records_the_server_and_its_response_models(tmp_path):
    golden = [answer_question("q1"), answer_question("q2")]
    server = AnswerServer(
        {
            "Question q1?": {
                "answer": "Paris",
                "results": [chunk("doc-a", "c1")],
                "trace": [
                    {
                        "step": "generate",
                        "duration_ms": 900,
                        "model": "chat-model",
                        "response_model": "gpt-4o-2024-08-06",
                    }
                ],
            },
            "Question q2?": {"answer": "Paris", "results": [chunk("doc-a", "c2")]},
        }
    )
    run_file = build_answer_run_file(
        tmp_path,
        golden,
        server,
        ScriptedJudge(),
        clock=scripted_clock([0.0, 1.0, 2.0, 3.0]),
    )
    path = tmp_path / "runs" / "dense.jsonl"

    write_ablation_run(path, run_file)
    loaded = load_ablation_run(path)

    assert loaded.run.server == ServerVersion.from_json(VERSION)
    assert loaded.run.response_models == {"chat": ("gpt-4o-2024-08-06",)}
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[0]["response_models"] == {"chat": ["gpt-4o-2024-08-06"]}
    assert lines[1]["trace"][0]["response_model"] == "gpt-4o-2024-08-06"


def test_a_changed_server_between_the_start_and_end_calls_invalidates_the_run(tmp_path):
    golden = [question("q1", ["https://example.com/a"])]
    changed = {
        **VERSION,
        "revision": "e4f5a6b",
        "prompts": {**VERSION["prompts"], "answer": "9f8e7d6c"},
    }
    run_file = build_run_file(
        tmp_path,
        golden,
        RetrievalServer({"Question q1?": []}),
        versions=[VERSION, changed],
    )
    run = run_file.run

    assert run.server is not None
    assert run.server.raw == VERSION
    assert run.server_end is not None
    assert run.server_end.raw == changed
    assert run.invalid_reason == (
        "server changed mid-run: revision a1b2c3d -> e4f5a6b; prompt answer 1a2b3c4d -> 9f8e7d6c"
    )
    path = tmp_path / "runs" / "dense.jsonl"
    write_ablation_run(path, run_file)

    header = json.loads(path.read_text(encoding="utf-8").splitlines()[0])
    assert header["server"] == VERSION
    assert header["server_end"] == changed
    assert header["invalid_reason"] == run.invalid_reason
    assert load_ablation_run(path).run.invalid_reason == run.invalid_reason


def test_a_failing_version_call_raises_before_any_question():
    golden = [question("q1", ["https://example.com/a"])]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )

    def handler(request):
        if request.url.path == "/version":
            return httpx.Response(
                503,
                json={
                    "success": False,
                    "error": {"code": 1000, "message": "version unavailable", "details": None},
                },
            )
        pytest.fail("no question may be asked when GET /version fails")

    with (
        TrelisClient(BASE_URL, API_KEY, transport=httpx.MockTransport(handler)) as client,
        pytest.raises(TrelisError, match="version unavailable"),
    ):
        run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=lambda: 0.0,
        )


def test_a_failing_end_version_call_keeps_the_finished_run():
    golden = [question("q1", ["https://example.com/a"])]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    version_calls = 0

    def handler(request):
        nonlocal version_calls
        if request.url.path == "/version":
            version_calls += 1
            if version_calls == 2:
                return httpx.Response(
                    503,
                    json={
                        "success": False,
                        "error": {
                            "code": 1000,
                            "message": "version unavailable",
                            "details": None,
                        },
                    },
                )
            return version_response()
        return httpx.Response(
            200,
            json={"success": True, "data": {"results": [chunk("doc-a", "c1")], "trace": []}},
        )

    with TrelisClient(BASE_URL, API_KEY, transport=httpx.MockTransport(handler)) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=lambda: 0.0,
        )

    assert version_calls == 2
    assert run.questions[0].status is QuestionStatus.SCORED
    assert run.server is not None
    assert run.server_end is None
    assert run.invalid_reason == "server could not be confirmed at the end: HTTP 503 (code 1000)"


def test_a_transport_error_on_the_end_version_call_keeps_the_finished_run():
    golden = [question("q1", ["https://example.com/a"])]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    version_calls = 0

    def handler(request):
        nonlocal version_calls
        if request.url.path == "/version":
            version_calls += 1
            if version_calls == 2:
                raise httpx.ConnectError("connection refused")
            return version_response()
        return httpx.Response(
            200,
            json={"success": True, "data": {"results": [chunk("doc-a", "c1")], "trace": []}},
        )

    with TrelisClient(BASE_URL, API_KEY, transport=httpx.MockTransport(handler)) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=lambda: 0.0,
        )

    assert run.questions[0].status is QuestionStatus.SCORED
    assert run.server_end is None
    assert run.invalid_reason == "server could not be confirmed at the end: ConnectError"


def test_a_malformed_end_version_payload_keeps_the_finished_run():
    golden = [question("q1", ["https://example.com/a"])]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    version_calls = 0

    def handler(request):
        nonlocal version_calls
        if request.url.path == "/version":
            version_calls += 1
            if version_calls == 2:
                return httpx.Response(200, json={"success": True, "data": {"revision": "r"}})
            return version_response()
        return httpx.Response(
            200,
            json={"success": True, "data": {"results": [chunk("doc-a", "c1")], "trace": []}},
        )

    with TrelisClient(BASE_URL, API_KEY, transport=httpx.MockTransport(handler)) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            clock=lambda: 0.0,
        )

    assert run.questions[0].status is QuestionStatus.SCORED
    assert run.server_end is None
    assert run.invalid_reason == (
        "server could not be confirmed at the end: malformed version: "
        "field 'prompts' must map prompt names to versions"
    )


def test_a_change_only_in_an_unparsed_version_field_still_invalidates_the_run(tmp_path):
    changed = {**VERSION, "build_time": "2026-01-01T00:00:00Z"}
    run_file = build_run_file(
        tmp_path,
        [question("q1", ["https://example.com/a"])],
        RetrievalServer({"Question q1?": []}),
        versions=[VERSION, changed],
    )

    assert run_file.run.invalid_reason == "server changed mid-run: the /version response changed"
    assert run_file.run.server_end is not None
    assert run_file.run.server_end.raw == changed


def test_a_server_change_names_an_added_prompt_a_removed_role_and_a_protocol(tmp_path):
    start = {
        **VERSION,
        "prompts": {"answer": "1a2b3c4d"},
        "models": {
            "chat": {"model": "gpt-4o-mini", "protocol": "openai_completions"},
            "embedding": {"model": "text-embedding-3-small"},
        },
    }
    end = {
        **start,
        "prompts": {**start["prompts"], "hyde": "9f8e7d6c"},
        "models": {"chat": {"model": "gpt-4o-mini"}},
    }
    run_file = build_run_file(
        tmp_path,
        [question("q1", ["https://example.com/a"])],
        RetrievalServer({"Question q1?": []}),
        versions=[start, end],
    )

    assert run_file.run.invalid_reason == (
        "server changed mid-run: prompt hyde (absent) -> 9f8e7d6c; "
        "models.chat gpt-4o-mini (openai_completions) -> gpt-4o-mini; "
        "models.embedding text-embedding-3-small -> (absent)"
    )


def run_header_with(version, **fields):
    header = {
        "schema_version": version,
        "type": "run",
        "kind": "retrieval",
        "mode": "pipeline",
        "model_mode": "live",
        "run_id": "run",
        "config": {"name": "dense", "techniques": ["dense"]},
        "top_k": 10,
        "concurrency": 1,
        "golden_set": {"path": "golden.jsonl", "sha256": "0" * 64, "questions": 0},
        "manifest": {"path": "manifest.jsonl", "sha256": "0" * 64},
        "base_url": BASE_URL,
        "harness_version": HARNESS_VERSION,
        "started_at": "2026-01-01T00:00:00+00:00",
    }
    header.update(fields)
    return header


def summary_with(version):
    return {
        "schema_version": version,
        "type": "summary",
        "metrics": {"recall@5": None, "recall@10": None, "mrr": None, "ndcg@10": None},
        "counts": {"scored": 0, "skipped": 0, "error": 0},
        "latency_ms": {"p50": None, "p95": None},
        "finished_at": "2026-01-01T00:00:01+00:00",
    }


@pytest.mark.parametrize(
    ("header", "match"),
    [
        (run_header_with(3, response_models={}), "server"),
        (run_header_with(3, server=VERSION), "response_models"),
        (run_header_with(2, server=VERSION, response_models={}), "server"),
    ],
)
def test_a_server_field_is_required_by_version_three_and_refused_before(tmp_path, header, match):
    path = tmp_path / "run.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary_with(header["schema_version"])) + "\n",
        encoding="utf-8",
    )

    with pytest.raises(ValueError, match=match):
        load_ablation_run(path)


def answer_header_with(version, **fields):
    header = run_header_with(
        version,
        kind="answer",
        judge_model="qwen3.8-flash",
        graders=["correctness"],
        grader_versions={"correctness": 1},
        server=VERSION,
        response_models={},
    )
    header.update(fields)
    return header


def test_a_version_four_answer_header_requires_grader_fingerprints(tmp_path):
    header = answer_header_with(4)
    path = tmp_path / "run.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary_with(4)) + "\n", encoding="utf-8"
    )

    with pytest.raises(ValueError, match="grader_fingerprints"):
        load_ablation_run(path)


@pytest.mark.parametrize(
    ("field", "value", "match"),
    [
        ("grader_fingerprints", {"correctness": "NOT-A-FINGERPRINT"}, "12 lowercase hex"),
        ("grader_fingerprints", {"custom": "a" * 12}, "did not record"),
        ("grader_fingerprints", [], "must be an object"),
    ],
)
def test_a_version_four_header_rejects_a_bad_fingerprint_map(tmp_path, field, value, match):
    header = answer_header_with(4, **{field: value})
    path = tmp_path / "run.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary_with(4)) + "\n", encoding="utf-8"
    )

    with pytest.raises(ValueError, match=match):
        load_ablation_run(path)


def test_a_non_regraded_version_four_answer_run_needs_a_server(tmp_path):
    header = answer_header_with(4, server=None, grader_fingerprints={"correctness": "a" * 12})
    path = tmp_path / "run.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary_with(4)) + "\n", encoding="utf-8"
    )

    with pytest.raises(ValueError, match="needs 'server'"):
        load_ablation_run(path)


def test_a_non_regraded_version_four_retrieval_run_needs_a_server(tmp_path):
    header = run_header_with(4, server=None, response_models={})
    path = tmp_path / "run.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary_with(4)) + "\n", encoding="utf-8"
    )

    with pytest.raises(ValueError, match="needs 'server'"):
        load_ablation_run(path)


def test_a_version_three_answer_header_still_loads_without_fingerprints(tmp_path):
    header = answer_header_with(3)
    path = tmp_path / "run.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary_with(3)) + "\n", encoding="utf-8"
    )

    loaded = load_ablation_run(path)

    assert loaded.run.grader_fingerprints == {}
    assert loaded.run.grader_versions == {"correctness": 1}


def test_a_version_four_retrieval_run_must_not_carry_grader_fingerprints(tmp_path):
    header = run_header_with(
        4,
        server=VERSION,
        response_models={},
        grader_fingerprints={"correctness": "a" * 12},
    )
    path = tmp_path / "run.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary_with(4)) + "\n", encoding="utf-8"
    )

    with pytest.raises(ValueError, match="only an answer run"):
        load_ablation_run(path)


def test_a_version_three_run_refuses_grader_fingerprints(tmp_path):
    header = answer_header_with(3, grader_fingerprints={"correctness": "a" * 12})
    path = tmp_path / "run.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary_with(3)) + "\n", encoding="utf-8"
    )

    with pytest.raises(ValueError, match="must not carry 'grader_fingerprints'"):
        load_ablation_run(path)


def write_leakage_manifest(tmp_path):
    return write_manifest_lines(
        tmp_path / "manifest.jsonl",
        [
            {
                "source_id": "https://example.com/a",
                "document_id": "doc-a",
                "file_name": "a.md",
                "status": "completed",
                "duplicate": False,
                "error": "",
            },
            {
                "source_id": SECRET_SOURCE,
                "document_id": "doc-secret",
                "file_name": "secret.md",
                "status": "completed",
                "duplicate": False,
                "error": "",
                "canary": SECRET_ACCESS.canary,
                "chunk_ids": ["chunk-secret"],
                "figure_ids": [],
            },
        ],
    )


def write_leakage_run(tmp_path, run, golden_path, manifest_path):
    run_file = AblationRunFile(
        run_id="run-1",
        golden_set=GoldenSetRef(
            path=str(golden_path),
            sha256=file_sha256(golden_path),
            questions=len(run.questions),
        ),
        manifest=ManifestRef(path=str(manifest_path), sha256=file_sha256(manifest_path)),
        base_url=BASE_URL,
        harness_version=HARNESS_VERSION,
        run=run,
    )
    path = tmp_path / "runs" / "leakage" / "dense.jsonl"
    write_ablation_run(path, run_file)
    return run_file, path


def test_a_leakage_question_and_summary_round_trip(tmp_path):
    golden = [forbidden_question("q1", ["https://example.com/a"])]
    golden_path = tmp_path / "golden.jsonl"
    write_golden_set(golden_path, golden)
    manifest_path = write_leakage_manifest(tmp_path)
    manifest = load_manifest(manifest_path)
    server = LeakageServer([chunk("doc-a", "c1"), chunk("doc-secret", "chunk-secret")])

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig("dense", ("dense",)),
            clock=lambda: 0.0,
        )
    run_file, path = write_leakage_run(tmp_path, run, golden_path, manifest_path)

    loaded = load_ablation_run(path)
    assert loaded == run_file
    assert loaded.run.questions[0].leakage.leaked is True
    assert loaded.run.questions[0].leakage.reasons == (f"retrieved:{SECRET_SOURCE}",)
    assert loaded.run.summary.leakage.rate == 1.0
    assert loaded.run.summary.leakage.questions == 1
    assert loaded.run.summary.leakage.leaked == 1
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[1]["leakage"] == {
        "leaked": True,
        "reasons": [f"retrieved:{SECRET_SOURCE}"],
    }
    assert lines[-1]["leakage"] == {"rate": 1.0, "questions": 1, "leaked": 1}
    assert "CANARY" not in path.read_text(encoding="utf-8")


def test_a_scored_retrieval_question_without_evidence_round_trips(tmp_path):
    golden = [forbidden_question("q1", [])]
    golden_path = tmp_path / "golden.jsonl"
    write_golden_set(golden_path, golden)
    manifest_path = write_leakage_manifest(tmp_path)
    server = LeakageServer([], probe_status=200)

    with make_client(server) as client:
        run = run_ablation(
            client,
            golden,
            load_manifest(manifest_path),
            RetrievalConfig("dense", ("dense",)),
            clock=lambda: 0.0,
        )
    run_file, path = write_leakage_run(tmp_path, run, golden_path, manifest_path)

    loaded = load_ablation_run(path)
    assert loaded == run_file
    [result] = loaded.run.questions
    assert result.status is QuestionStatus.SCORED
    assert result.metrics is None
    assert result.leakage.leaked is True
    assert loaded.run.summary.leakage.questions == 1


def test_a_retrieval_run_keeps_the_query_stage_and_expansion_trace_fields(tmp_path):
    golden = [question("q1", ["https://example.com/a"])]
    server = RetrievalServer(
        {"Question q1?": [chunk("doc-a", "chunk-1")]},
        trace=QUERY_TRACE,
    )
    run_file = build_run_file(tmp_path, golden, server)
    path = tmp_path / "runs" / "trace-fields" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    [result] = run_file.run.questions
    assert result.trace[1].queries == (
        QueryEvidence(query="Who launched the Alpha Mission?", chunk_ids=("chunk-1",)),
        QueryEvidence(
            query="When did the Alpha Mission launch?",
            chunk_ids=("chunk-1", "chunk-2"),
        ),
    )
    assert result.trace[0].usage == Usage(prompt_tokens=30, completion_tokens=5, total_tokens=35)
    assert result.trace[2].query_index == 0
    assert result.trace[3].query_index == 1
    assert result.trace[4].expanded == (
        ParentExpansion(
            chunk_id="chunk-1",
            parent_chunk_id="parent-1",
            matched_chunk_ids=("chunk-1", "chunk-2"),
        ),
        ParentExpansion(
            chunk_id="chunk-3",
            parent_chunk_id=None,
            matched_chunk_ids=("chunk-3",),
        ),
    )

    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[1]["trace"] == [
        {
            "step": "rewrite_query",
            "technique": None,
            "duration_ms": 20,
            "model": "chat-model",
            "rewritten_query": "Who launched the Alpha Mission?",
            "usage": {"prompt_tokens": 30, "completion_tokens": 5, "total_tokens": 35},
        },
        {
            "step": "decompose_query",
            "technique": None,
            "duration_ms": 30,
            "model": "chat-model",
            "queries": [
                {"query": "Who launched the Alpha Mission?", "chunk_ids": ["chunk-1"]},
                {
                    "query": "When did the Alpha Mission launch?",
                    "chunk_ids": ["chunk-1", "chunk-2"],
                },
            ],
            "usage": {"prompt_tokens": 40, "completion_tokens": 8, "total_tokens": 48},
        },
        {
            "step": "embed_query",
            "technique": "dense",
            "duration_ms": 4,
            "model": "text-embedding-3-small",
            "query_index": 0,
        },
        {
            "step": "search",
            "technique": "dense",
            "duration_ms": 6,
            "candidates": 2,
            "query_index": 1,
        },
        {
            "step": "expand_parents",
            "technique": "parent_child",
            "duration_ms": 2,
            "candidates": 2,
            "expanded": [
                {
                    "chunk_id": "chunk-1",
                    "parent_chunk_id": "parent-1",
                    "matched_chunk_ids": ["chunk-1", "chunk-2"],
                },
                {
                    "chunk_id": "chunk-3",
                    "parent_chunk_id": None,
                    "matched_chunk_ids": ["chunk-3"],
                },
            ],
        },
    ]
    assert list(lines[1]["trace"][0]) == [
        "step",
        "technique",
        "duration_ms",
        "model",
        "rewritten_query",
        "usage",
    ]
    assert list(lines[1]["trace"][1]) == [
        "step",
        "technique",
        "duration_ms",
        "model",
        "queries",
        "usage",
    ]
    assert list(lines[1]["trace"][2]) == [
        "step",
        "technique",
        "duration_ms",
        "model",
        "query_index",
    ]
    assert list(lines[1]["trace"][3]) == [
        "step",
        "technique",
        "duration_ms",
        "candidates",
        "query_index",
    ]
    assert list(lines[1]["trace"][4]) == [
        "step",
        "technique",
        "duration_ms",
        "candidates",
        "expanded",
    ]


def test_an_empty_expanded_list_round_trips_as_an_empty_list(tmp_path):
    golden = [question("q1", ["https://example.com/a"])]
    server = RetrievalServer(
        {"Question q1?": []},
        trace=(
            {
                "step": "expand_parents",
                "technique": "parent_child",
                "duration_ms": 1,
                "expanded": [],
            },
        ),
    )
    run_file = build_run_file(tmp_path, golden, server)
    path = tmp_path / "runs" / "empty-expanded" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    [result] = run_file.run.questions
    assert result.trace[0].expanded == ()
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[1]["trace"][0]["expanded"] == []


HYDE_TRACE = (
    {
        "step": "generate_hypothetical",
        "technique": "hyde",
        "duration_ms": 18,
        "model": "chat-model",
        "hypothetical": "The Alpha Mission launched in 2024.",
        "usage": {"prompt_tokens": 25, "completion_tokens": 9, "total_tokens": 34},
    },
    *TRACE,
)


def test_a_retrieval_run_keeps_the_hypothetical_answer_in_the_trace(tmp_path):
    golden = [question("q1", ["https://example.com/a"])]
    server = RetrievalServer(
        {"Question q1?": [chunk("doc-a", "chunk-1")]},
        trace=HYDE_TRACE,
    )
    run_file = build_run_file(tmp_path, golden, server)
    path = tmp_path / "runs" / "hyde" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    [result] = run_file.run.questions
    assert result.trace[0].hypothetical == "The Alpha Mission launched in 2024."
    assert result.trace[0].usage == Usage(prompt_tokens=25, completion_tokens=9, total_tokens=34)

    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[1]["trace"][0] == {
        "step": "generate_hypothetical",
        "technique": "hyde",
        "duration_ms": 18,
        "model": "chat-model",
        "hypothetical": "The Alpha Mission launched in 2024.",
        "usage": {"prompt_tokens": 25, "completion_tokens": 9, "total_tokens": 34},
    }
    assert list(lines[1]["trace"][0]) == [
        "step",
        "technique",
        "duration_ms",
        "model",
        "hypothetical",
        "usage",
    ]


COMPACT_TRACE = (
    {
        "step": "compact_history",
        "technique": "query_rewrite",
        "duration_ms": 15,
        "model": "chat-model",
        "summary": "The user asked about the Alpha Mission and 2024.",
        "compacted_turns": 3,
        "usage": {"prompt_tokens": 30, "completion_tokens": 9, "total_tokens": 39},
    },
    *TRACE,
)


def test_a_retrieval_run_keeps_the_compaction_summary_in_the_trace(tmp_path):
    golden = [question("q1", ["https://example.com/a"])]
    server = RetrievalServer(
        {"Question q1?": [chunk("doc-a", "chunk-1")]},
        trace=COMPACT_TRACE,
    )
    run_file = build_run_file(tmp_path, golden, server)
    path = tmp_path / "runs" / "compaction" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    [result] = run_file.run.questions
    assert result.trace[0].summary == "The user asked about the Alpha Mission and 2024."
    assert result.trace[0].compacted_turns == 3
    assert result.trace[0].usage == Usage(prompt_tokens=30, completion_tokens=9, total_tokens=39)

    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[1]["trace"][0] == {
        "step": "compact_history",
        "technique": "query_rewrite",
        "duration_ms": 15,
        "model": "chat-model",
        "summary": "The user asked about the Alpha Mission and 2024.",
        "compacted_turns": 3,
        "usage": {"prompt_tokens": 30, "completion_tokens": 9, "total_tokens": 39},
    }
    assert list(lines[1]["trace"][0]) == [
        "step",
        "technique",
        "duration_ms",
        "model",
        "summary",
        "compacted_turns",
        "usage",
    ]


def write_results_with_trace(tmp_path, trace):
    golden = [question("q1", ["https://example.com/a"])]
    server = RetrievalServer({"Question q1?": [chunk("doc-a", "chunk-1")]}, trace=TRACE)
    run_file = build_run_file(tmp_path, golden, server)
    path = tmp_path / "runs" / "patched-trace" / "dense.jsonl"
    write_ablation_run(path, run_file)
    lines = path.read_text(encoding="utf-8").splitlines()
    question_line = json.loads(lines[1])
    question_line["trace"] = trace
    path.write_text(
        "\n".join([lines[0], json.dumps(question_line), lines[2]]) + "\n",
        encoding="utf-8",
    )
    return path


@pytest.mark.parametrize(
    ("step", "match"),
    [
        (
            {"step": "search", "technique": "dense", "duration_ms": 6, "mystery": True},
            "unknown field",
        ),
        (
            {"step": "search", "technique": "dense", "duration_ms": 6, "rewritten_query": 7},
            "rewritten_query",
        ),
        (
            {
                "step": "generate_hypothetical",
                "technique": "hyde",
                "duration_ms": 6,
                "hypothetical": 7,
            },
            "hypothetical",
        ),
        (
            {
                "step": "compact_history",
                "technique": "query_rewrite",
                "duration_ms": 6,
                "summary": 7,
            },
            "summary",
        ),
        (
            {
                "step": "compact_history",
                "technique": "query_rewrite",
                "duration_ms": 6,
                "compacted_turns": "three",
            },
            "compacted_turns",
        ),
        (
            {
                "step": "decompose_query",
                "technique": None,
                "duration_ms": 3,
                "queries": [{"query": "q", "chunk_ids": "nope"}],
            },
            "chunk_ids",
        ),
        (
            {"step": "search", "technique": "dense", "duration_ms": 6, "query_index": "first"},
            "query_index",
        ),
        (
            {
                "step": "rewrite_query",
                "technique": None,
                "duration_ms": 3,
                "usage": {"prompt_tokens": 1, "completion_tokens": 2},
            },
            "total_tokens",
        ),
        (
            {
                "step": "expand_parents",
                "technique": "parent_child",
                "duration_ms": 3,
                "expanded": [{"chunk_id": 7, "parent_chunk_id": None, "matched_chunk_ids": []}],
            },
            "chunk_id",
        ),
        (
            {"step": "search", "technique": "dense", "duration_ms": 6, "rewritten_query": None},
            "rewritten_query",
        ),
        (
            {
                "step": "generate_hypothetical",
                "technique": "hyde",
                "duration_ms": 6,
                "hypothetical": None,
            },
            "hypothetical",
        ),
        (
            {
                "step": "compact_history",
                "technique": "query_rewrite",
                "duration_ms": 6,
                "summary": None,
            },
            "summary",
        ),
        (
            {
                "step": "compact_history",
                "technique": "query_rewrite",
                "duration_ms": 6,
                "compacted_turns": None,
            },
            "compacted_turns",
        ),
        (
            {"step": "search", "technique": "dense", "duration_ms": 6, "query_index": None},
            "query_index",
        ),
        (
            {
                "step": "rewrite_query",
                "technique": None,
                "duration_ms": 3,
                "usage": None,
            },
            "usage",
        ),
        (
            {
                "step": "decompose_query",
                "technique": None,
                "duration_ms": 3,
                "queries": None,
            },
            "queries",
        ),
        (
            {
                "step": "expand_parents",
                "technique": "parent_child",
                "duration_ms": 3,
                "expanded": None,
            },
            "expanded",
        ),
    ],
)
def test_jsonl_reader_rejects_an_unknown_or_malformed_trace_field(tmp_path, step, match):
    path = write_results_with_trace(tmp_path, [step])

    with pytest.raises(ValueError, match=match):
        load_ablation_run(path)


def test_jsonl_reader_rejects_a_bad_schema_or_record_order(tmp_path):
    good_header = {
        "schema_version": 1,
        "type": "run",
        "run_id": "run",
        "config": {"name": "dense", "techniques": ["dense"]},
        "top_k": 10,
        "concurrency": 1,
        "golden_set": {"path": "golden.jsonl", "sha256": "0" * 64, "questions": 0},
        "manifest": {"path": "manifest.jsonl", "sha256": "0" * 64},
        "base_url": BASE_URL,
        "harness_version": HARNESS_VERSION,
        "started_at": "2026-01-01T00:00:00+00:00",
    }
    good_summary = {
        "schema_version": 1,
        "type": "summary",
        "metrics": {"recall@5": None, "recall@10": None, "mrr": None, "ndcg@10": None},
        "counts": {"scored": 0, "skipped": 0, "error": 0},
        "latency_ms": {"p50": None, "p95": None},
        "finished_at": "2026-01-01T00:00:01+00:00",
    }

    def write(lines):
        path = tmp_path / "bad.jsonl"
        if lines:
            path.write_text(
                "\n".join(json.dumps(line) for line in lines) + "\n",
                encoding="utf-8",
            )
        else:
            path.write_text("", encoding="utf-8")
        return path

    cases = [
        ([{**good_header, "schema_version": 6}, good_summary], "schema_version"),
        ([{**good_header, "schema_version": 2}, good_summary], "kind"),
        ([{**good_header, "kind": "retrieval"}, good_summary], "kind"),
        ([{**good_header, "model_mode": "live"}, good_summary], "model_mode"),
        (
            [
                {
                    **good_header,
                    "schema_version": 2,
                    "kind": "retrieval",
                    "model_mode": "bogus",
                },
                {**good_summary, "schema_version": 2},
            ],
            "model_mode",
        ),
        (
            [
                {**good_header, "schema_version": 2, "kind": "retrieval"},
                {**good_summary, "schema_version": 2, "grades": {}},
            ],
            "grades",
        ),
        ([{**good_header, "top_k": 9}, good_summary], "top_k"),
        ([good_header, {**good_summary, "type": "unknown"}], "type"),
        (
            [
                {
                    **good_header,
                    "config": {"name": "dense+bm25", "techniques": ["bm25", "dense"]},
                },
                good_summary,
            ],
            "name",
        ),
        ([good_summary], "first"),
        ([good_header, good_header, good_summary], "run"),
        ([good_header], "summary"),
        ([], "empty"),
    ]
    for lines, match in cases:
        with pytest.raises(ValueError, match=match):
            load_ablation_run(write(lines))


def test_jsonl_reader_requires_sorted_config_techniques(tmp_path):
    header = {
        "schema_version": 1,
        "type": "run",
        "run_id": "run",
        "config": {"name": "dense+bm25", "techniques": ["dense", "bm25"]},
        "top_k": 10,
        "concurrency": 1,
        "golden_set": {"path": "golden.jsonl", "sha256": "0" * 64, "questions": 0},
        "manifest": {"path": "manifest.jsonl", "sha256": "0" * 64},
        "base_url": BASE_URL,
        "harness_version": HARNESS_VERSION,
        "started_at": "2026-01-01T00:00:00+00:00",
    }
    summary = {
        "schema_version": 1,
        "type": "summary",
        "metrics": {"recall@5": None, "recall@10": None, "mrr": None, "ndcg@10": None},
        "counts": {"scored": 0, "skipped": 0, "error": 0},
        "latency_ms": {"p50": None, "p95": None},
        "finished_at": "2026-01-01T00:00:01+00:00",
    }
    path = tmp_path / "bad.jsonl"
    path.write_text(json.dumps(header) + "\n" + json.dumps(summary) + "\n", encoding="utf-8")

    with pytest.raises(ValueError, match="canonical"):
        load_ablation_run(path)


def test_default_run_id_is_a_utc_timestamp():
    now = datetime(2026, 1, 2, 3, 4, 5, tzinfo=UTC)

    assert default_run_id(now=lambda: now) == "20260102T030405Z"


def concurrency_fixture(count):
    golden = [question(f"q{i}", ["https://example.com/a"]) for i in range(count)]
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    return golden, manifest


def test_a_concurrent_run_keeps_golden_set_order_and_records_its_concurrency():
    golden, manifest = concurrency_fixture(8)
    # Only even questions find the evidence, so a reordered result would show.
    server = RetrievalServer({f"Question q{i}?": [chunk("doc-a", f"c{i}")] for i in range(0, 8, 2)})

    with make_client(server) as client:
        run = run_ablation(
            client, golden, manifest, RetrievalConfig("dense", ("dense",)), concurrency=4
        )

    assert [result.id for result in run.questions] == [f"q{i}" for i in range(8)]
    assert [result.metrics.recall_at_10 for result in run.questions] == [1.0, 0.0] * 4
    assert len(server.requests) == 8
    assert run.concurrency == 4


def test_concurrent_requests_really_overlap():
    import threading

    golden, manifest = concurrency_fixture(2)
    # Both requests must be in flight at once to pass the barrier; a
    # sequential run would time out on it.
    barrier = threading.Barrier(2, timeout=5)
    server = RetrievalServer({})

    def handler(request):
        barrier.wait()
        return server(request)

    with make_client(handler) as client:
        run = run_ablation(
            client, golden, manifest, RetrievalConfig("dense", ("dense",)), concurrency=2
        )

    assert run.summary.scored == 2


def test_a_rejected_config_aborts_a_concurrent_run_without_sending_every_question():
    golden, manifest = concurrency_fixture(50)
    server = RetrievalServer({}, failing_queries={f"Question q{i}?" for i in range(50)})

    with make_client(server) as client, pytest.raises(AblationAborted):
        run_ablation(client, golden, manifest, RetrievalConfig("bm25", ("bm25",)), concurrency=2)

    assert len(server.requests) < 50


@pytest.mark.parametrize("concurrency", [0, -1, 33, True])
def test_concurrency_must_be_between_1_and_32(concurrency):
    golden, manifest = concurrency_fixture(1)
    with make_client(RetrievalServer({})) as client, pytest.raises(ValueError, match="concurrency"):
        run_ablation(
            client, golden, manifest, RetrievalConfig("dense", ("dense",)), concurrency=concurrency
        )


def test_jsonl_round_trip_keeps_the_concurrency_latency_was_measured_under(tmp_path):
    import dataclasses

    golden = [question("q1", ["https://example.com/a"])]
    run_file = build_run_file(tmp_path, golden, RetrievalServer({}))
    run_file = dataclasses.replace(run_file, run=dataclasses.replace(run_file.run, concurrency=4))
    path = tmp_path / "runs" / "r" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path).run.concurrency == 4


def test_a_run_header_round_trips_the_model_mode(tmp_path):
    import dataclasses

    golden = [question("q1", ["https://example.com/a"])]
    run_file = build_run_file(tmp_path, golden, RetrievalServer({}))
    run_file = dataclasses.replace(
        run_file, run=dataclasses.replace(run_file.run, model_mode=ModelMode.LIVE)
    )
    path = tmp_path / "runs" / "r" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    [header] = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()[:1]]
    assert header["model_mode"] == "live"


def test_a_version_2_header_without_a_model_mode_loads_as_unknown(tmp_path):
    header = {
        "schema_version": 2,
        "type": "run",
        "kind": "retrieval",
        "run_id": "v2-no-mode",
        "config": {"name": "dense", "techniques": ["dense"]},
        "top_k": 10,
        "concurrency": 1,
        "golden_set": {"path": "golden.jsonl", "sha256": "0" * 64, "questions": 0},
        "manifest": {"path": "manifest.jsonl", "sha256": "0" * 64},
        "base_url": BASE_URL,
        "harness_version": HARNESS_VERSION,
        "started_at": "2026-01-01T00:00:00+00:00",
    }
    summary = {
        "schema_version": 2,
        "type": "summary",
        "metrics": {"recall@5": None, "recall@10": None, "mrr": None, "ndcg@10": None},
        "counts": {"scored": 0, "skipped": 0, "error": 0},
        "latency_ms": {"p50": None, "p95": None},
        "finished_at": "2026-01-01T00:00:01+00:00",
    }
    path = tmp_path / "no-model-mode.jsonl"
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary) + "\n",
        encoding="utf-8",
    )

    assert load_ablation_run(path).run.model_mode is ModelMode.UNKNOWN
    loaded = load_ablation_run(path)
    assert loaded.run.server is None
    assert loaded.run.response_models == {}
    assert loaded.run.invalid_reason is None
    assert loaded.run.server_end is None


def test_step_latencies_split_the_trace_by_technique_and_step():
    golden = [question(f"q{i}", ["https://example.com/a"]) for i in range(4)]
    golden.append(question("null", [], slices=("null_query", "hops-0")))
    manifest = Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset({"https://example.com/a"}),
    )
    search_ms = [100, 200, 300, 20000]

    def handler(request):
        body = json.loads(request.content)
        i = int(body["query"].removeprefix("Question q").removesuffix("?"))
        trace = [
            {"step": "embed_query", "technique": "dense", "duration_ms": 5, "model": "m"},
            {"step": "search", "technique": "dense", "duration_ms": search_ms[i], "candidates": 1},
        ]
        return httpx.Response(200, json={"success": True, "data": {"results": [], "trace": trace}})

    with make_client(handler) as client:
        run = run_ablation(client, golden, manifest, RetrievalConfig("dense", ("dense",)))

    # Nearest rank over the 4 scored questions: p50 is rank ceil(0.5*4)=2,
    # p95 is rank ceil(0.95*4)=4. The skipped null query has no trace.
    assert step_latencies(run) == {
        "dense/embed_query": (5, 5),
        "dense/search": (200, 20000),
    }


def answer_question(question_id, expected_answer="Paris", source_ids=("https://example.com/a",)):
    return GoldenQuestion(
        id=question_id,
        question=f"Question {question_id}?",
        expected_answer=expected_answer,
        evidence=tuple(Evidence(source_id=source_id, fact="f") for source_id in source_ids),
        slices=("inference_query", "hops-1"),
    )


def answer_manifest(source_ids=("https://example.com/a",)):
    return Manifest(
        source_by_document={"doc-a": "https://example.com/a"},
        completed_source_ids=frozenset(source_ids),
    )


def test_an_answer_run_asks_a_named_principal_with_its_client():
    golden = [replace(answer_question("q1"), principal="alice")]
    headers = []

    def handler(request):
        headers.append(request.headers["Authorization"])
        return AnswerServer(
            {
                "Question q1?": {
                    "answer": "Paris",
                    "results": [chunk("doc-a", "c1")],
                }
            }
        )(request)

    with (
        make_client(handler) as default,
        TrelisClient(BASE_URL, "alice-key", transport=httpx.MockTransport(handler)) as alice,
    ):
        run_answer_ablation(
            default,
            golden,
            answer_manifest(),
            RetrievalConfig(name="agent:dense", techniques=("dense",), mode=AnswerMode.AGENT),
            [],
            principal_clients={"alice": alice},
        )

    assert len(headers) == 1
    assert headers[0] == "Bearer alice-key"


def test_an_answer_run_writes_grades_retrieval_metrics_and_the_summary_counts():
    golden = [
        answer_question("q1"),
        answer_question("q2"),
        answer_question("q3"),
    ]
    server = AnswerServer(
        {
            "Question q1?": {"answer": "PARIS [1]", "results": [chunk("doc-a", "c1")]},
            "Question q2?": {"answer": "Lyon"},
            "Question q3?": {
                "answer": "The capital of France is Paris.",
                "results": [chunk("doc-a", "c3")],
            },
        }
    )
    judge = ScriptedJudge(
        '{"correct": false, "rationale": "different city"}',
        '{"correct": true, "rationale": "same city"}',
    )
    clock = scripted_clock([0.0, 0.01, 1.0, 1.02, 2.0, 2.04])

    with make_client(server) as client:
        run = run_answer_ablation(
            client,
            golden,
            answer_manifest(),
            RetrievalConfig("dense", ("dense",)),
            [CorrectnessGrader(judge)],
            judge_model="judge-model",
            clock=clock,
        )

    assert run.kind is RunKind.ANSWER
    assert run.judge_model == "judge-model"
    assert run.graders == ("correctness",)
    first, second, third = run.questions
    assert first.status is QuestionStatus.SCORED
    assert first.grades["correctness"] == Grade(
        score=1.0, rationale="normalized match", status=GradeStatus.OK
    )
    assert second.grades["correctness"].score == 0.0
    assert third.grades["correctness"].score == 1.0
    assert first.answer == "PARIS [1]"
    assert first.finish_reason == "stop"
    assert first.usage is not None
    assert first.usage.total_tokens == 12
    assert first.metrics is not None
    assert first.metrics.recall_at_10 == 1.0
    assert second.metrics is not None
    assert second.metrics.recall_at_10 == 0.0
    assert run.summary.grades["correctness"] == GradeSummary(
        mean=pytest.approx(2 / 3), ok=3, grader_error=0
    )
    assert run.summary.metrics == {
        "recall@5": pytest.approx(2 / 3),
        "recall@10": pytest.approx(2 / 3),
        "mrr": pytest.approx(2 / 3),
        "ndcg@10": pytest.approx(2 / 3),
    }
    assert server.requests[0]["debug"] is True
    assert server.requests[0]["retrieval_config"] == {"techniques": ["dense"]}
    assert len(judge.prompts) == 2


def test_a_grader_error_is_excluded_from_the_mean_and_counted():
    golden = [
        answer_question("q1"),
        answer_question("q2"),
        answer_question("q3"),
    ]
    server = AnswerServer(
        {
            "Question q1?": {"answer": "Paris", "results": [chunk("doc-a", "c1")]},
            "Question q2?": {"answer": "Lyon", "results": [chunk("doc-a", "c2")]},
            "Question q3?": {"answer": "Paris, France", "results": [chunk("doc-a", "c3")]},
        }
    )
    judge = ScriptedJudge(
        "not the expected JSON",
        '{"correct": false, "rationale": "different city"}',
    )

    with make_client(server) as client:
        run = run_answer_ablation(
            client,
            golden,
            answer_manifest(),
            RetrievalConfig("dense", ("dense",)),
            [CorrectnessGrader(judge)],
        )

    errored_grade = run.questions[1].grades["correctness"]
    assert errored_grade.status is GradeStatus.GRADER_ERROR
    assert errored_grade.score is None
    assert run.summary.grades["correctness"] == GradeSummary(mean=0.5, ok=2, grader_error=1)


def test_a_trelis_error_is_a_question_error_not_a_grader_error():
    golden = [answer_question("q1"), answer_question("q2")]
    server = AnswerServer(
        {
            "Question q2?": {"answer": "Paris", "results": [chunk("doc-a", "c2")]},
        },
        failing_queries={"Question q1?"},
        failure_status=500,
    )
    judge = ScriptedJudge()

    with make_client(server) as client:
        run = run_answer_ablation(
            client,
            golden,
            answer_manifest(),
            RetrievalConfig("dense", ("dense",)),
            [CorrectnessGrader(judge)],
        )

    errored, scored = run.questions
    assert errored.status is QuestionStatus.ERROR
    assert errored.grades == {}
    assert "HTTP 500" in errored.error
    assert scored.status is QuestionStatus.SCORED
    assert run.summary.error == 1
    assert run.summary.grades["correctness"] == GradeSummary(mean=1.0, ok=1, grader_error=0)


def test_a_null_query_is_answered_and_graded_but_has_no_retrieval_metrics():
    golden = [
        GoldenQuestion(
            id="mhr-null",
            question="Unanswerable?",
            expected_answer="Insufficient information.",
            evidence=(),
            slices=("null_query", "hops-0"),
        )
    ]
    server = AnswerServer(
        {"Unanswerable?": {"answer": "Insufficient information."}},
    )

    with make_client(server) as client:
        run = run_answer_ablation(
            client,
            golden,
            Manifest(source_by_document={}, completed_source_ids=frozenset()),
            RetrievalConfig("dense", ("dense",)),
            [CorrectnessGrader(ScriptedJudge())],
        )

    [result] = run.questions
    assert result.status is QuestionStatus.SCORED
    assert result.metrics is None
    assert result.grades["correctness"].score == 1.0
    assert run.summary.scored == 1
    assert run.summary.skipped == 0
    assert run.summary.metrics == {
        "recall@5": None,
        "recall@10": None,
        "mrr": None,
        "ndcg@10": None,
    }
    assert run.summary.grades["correctness"].mean == 1.0
    assert len(server.requests) == 1


def test_an_agent_answer_run_records_recall_over_all_sources_and_the_tool_trace(tmp_path):
    source_a = "https://example.com/a"
    source_b = "https://example.com/b"
    golden = [answer_question("q1", source_ids=(source_a, source_b))]
    manifest_path = write_manifest_lines(
        tmp_path / "manifest.jsonl",
        [
            {
                "source_id": source_a,
                "document_id": "doc-a",
                "file_name": "a.md",
                "status": "completed",
                "duplicate": False,
                "error": "",
            },
            {
                "source_id": source_b,
                "document_id": "doc-b",
                "file_name": "b.md",
                "status": "completed",
                "duplicate": False,
                "error": "",
            },
        ],
    )
    manifest = load_manifest(manifest_path)
    golden_path = tmp_path / "golden.jsonl"
    write_golden_set(golden_path, golden)
    # The agent saw only the first of the two relevant Documents, so Recall
    # over all its sources is 1/2.
    server = AnswerServer(
        {
            "Question q1?": {
                "answer": "Paris [1]",
                "results": [chunk("doc-a", "chunk-1")],
                "trace": AGENT_TRACE,
                "citations": [{"marker": 1, "chunk_id": "chunk-1", "document_id": "doc-a"}],
            }
        }
    )

    with make_client(server) as client:
        run = run_answer_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="agent:dense", techniques=("dense",), mode=AnswerMode.AGENT),
            [CorrectnessGrader(ScriptedJudge())],
            judge_model="judge-model",
        )

    assert server.requests[0]["mode"] == "agent"
    assert server.requests[0]["retrieval_config"] == {"techniques": ["dense"]}
    [result] = run.questions
    assert result.metrics == QuestionMetrics(recall_all=0.5)
    assert result.metrics.to_json() == {"recall@all": 0.5}
    assert result.trace[1].tool == "chunk_search"
    assert run.mode is AnswerMode.AGENT
    assert run.summary.recall_all == 0.5
    assert run.summary.recall_at_5 is None
    assert step_latencies(run) == {
        "agent_step": (50, 100),
        "tool_call/chunk_search": (7, 7),
    }

    run_file = AblationRunFile(
        run_id="20260101T000000Z",
        golden_set=GoldenSetRef(
            path=str(golden_path),
            sha256=file_sha256(golden_path),
            questions=len(golden),
        ),
        manifest=ManifestRef(path=str(manifest_path), sha256=file_sha256(manifest_path)),
        base_url=BASE_URL,
        harness_version=HARNESS_VERSION,
        run=run,
    )
    path = tmp_path / "runs" / "agent" / "agent-dense.jsonl"
    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[0]["mode"] == "agent"
    assert lines[0]["config"] == {"name": "agent:dense", "techniques": ["dense"]}
    assert lines[1]["metrics"] == {"recall@all": 0.5}
    assert lines[1]["trace"][1]["tool"] == "chunk_search"
    assert lines[-1]["metrics"] == {"recall@all": 0.5}
    assert lines[-1]["grades"]["correctness"] == {
        "mean": 1.0,
        "ok": 1,
        "grader_error": 0,
        "not_applicable": 0,
    }


def test_a_version_2_pipeline_file_without_mode_loads_as_pipeline(tmp_path):
    golden = [answer_question("q1")]
    server = AnswerServer(
        {"Question q1?": {"answer": "Paris", "results": [chunk("doc-a", "chunk-1")]}}
    )
    run_file = build_answer_run_file(tmp_path, golden, server, ScriptedJudge())
    path = tmp_path / "runs" / "pipeline" / "dense.jsonl"
    write_ablation_run(path, run_file)
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    for line in lines:
        line["schema_version"] = 2
    for name in (
        "server",
        "response_models",
        "invalid_reason",
        "server_end",
        "grader_fingerprints",
        "variant",
    ):
        lines[0].pop(name, None)
    del lines[0]["mode"]
    path.write_text("\n".join(json.dumps(line) for line in lines) + "\n", encoding="utf-8")

    loaded = load_ablation_run(path)

    assert loaded.run.mode is AnswerMode.PIPELINE
    assert loaded.run.server is None
    assert loaded.run.summary.recall_at_5 == run_file.run.summary.recall_at_5


def test_a_header_mode_must_match_the_config_name(tmp_path):
    header = {
        "schema_version": 2,
        "type": "run",
        "kind": "retrieval",
        "mode": "agent",
        "model_mode": "live",
        "run_id": "run",
        "config": {"name": "dense", "techniques": ["dense"]},
        "top_k": 10,
        "concurrency": 1,
        "golden_set": {"path": "golden.jsonl", "sha256": "0" * 64, "questions": 0},
        "manifest": {"path": "manifest.jsonl", "sha256": "0" * 64},
        "base_url": BASE_URL,
        "harness_version": HARNESS_VERSION,
        "started_at": "2026-01-01T00:00:00+00:00",
    }
    summary = {
        "schema_version": 2,
        "type": "summary",
        "metrics": {"recall@5": None, "recall@10": None, "mrr": None, "ndcg@10": None},
        "counts": {"scored": 0, "skipped": 0, "error": 0},
        "latency_ms": {"p50": None, "p95": None},
        "finished_at": "2026-01-01T00:00:01+00:00",
    }
    path = tmp_path / "bad.jsonl"
    path.write_text(json.dumps(header) + "\n" + json.dumps(summary) + "\n", encoding="utf-8")

    with pytest.raises(ValueError, match="mode"):
        load_ablation_run(path)


def test_repeated_answer_question_errors_abort_the_run():
    golden = [answer_question(f"q{i}") for i in range(4)]
    server = AnswerServer(
        {},
        failing_queries={f"Question q{i}?" for i in range(4)},
        failure_status=502,
    )

    with make_client(server) as client, pytest.raises(AblationAborted) as caught:
        run_answer_ablation(
            client,
            golden,
            answer_manifest(),
            RetrievalConfig("dense", ("dense",)),
            [CorrectnessGrader(ScriptedJudge())],
            max_consecutive_errors=2,
        )

    assert "2 consecutive question errors" in str(caught.value)
    assert len(server.requests) == 2


def build_answer_run_file(tmp_path, golden, server, judge, graders=None, *, clock=None):
    manifest_path = write_manifest_lines(
        tmp_path / "manifest.jsonl",
        [
            {
                "source_id": "https://example.com/a",
                "document_id": "doc-a",
                "file_name": "a.md",
                "status": "completed",
                "duplicate": False,
                "error": "",
            }
        ],
    )
    manifest = load_manifest(manifest_path)
    golden_path = tmp_path / "golden.jsonl"
    write_golden_set(golden_path, golden)

    with make_client(server) as client:
        run = run_answer_ablation(
            client,
            golden,
            manifest,
            RetrievalConfig(name="dense", techniques=("dense",)),
            [CorrectnessGrader(judge)] if graders is None else graders,
            judge_model="judge-model",
            clock=scripted_clock([0.0, 0.007]) if clock is None else clock,
        )

    return AblationRunFile(
        run_id="20260101T000000Z",
        golden_set=GoldenSetRef(
            path=str(golden_path),
            sha256=file_sha256(golden_path),
            questions=len(golden),
        ),
        manifest=ManifestRef(path=str(manifest_path), sha256=file_sha256(manifest_path)),
        base_url=BASE_URL,
        harness_version=HARNESS_VERSION,
        run=run,
    )


def test_a_schema_five_header_round_trips_the_variant_and_server_chunking(tmp_path):
    chunking = {
        "strategy": "recursive",
        "chunk_size": 512,
        "chunk_overlap": 80,
        "parent_child": True,
        "parent_chunk_size": 2048,
    }
    version = {**VERSION, "chunking": chunking}
    run_file = build_run_file(
        tmp_path,
        [question("q1", ["https://example.com/a"])],
        RetrievalServer({}),
        versions=(version,),
    )
    run_file = replace(run_file, run=replace(run_file.run, variant="tok512"))
    path = tmp_path / "runs" / "tok512" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    header = json.loads(path.read_text(encoding="utf-8").splitlines()[0])
    assert header["schema_version"] == 5
    assert header["variant"] == "tok512"
    assert header["server"]["chunking"] == chunking


def test_a_schema_four_file_still_loads_with_a_null_variant(tmp_path):
    run_file = build_run_file(
        tmp_path,
        [question("q1", ["https://example.com/a"])],
        RetrievalServer({}),
    )
    path = tmp_path / "runs" / "dense.jsonl"
    write_ablation_run(path, run_file)
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    for line in lines:
        line["schema_version"] = 4
    del lines[0]["variant"]
    path.write_text("\n".join(json.dumps(line) for line in lines) + "\n", encoding="utf-8")

    loaded = load_ablation_run(path)

    assert loaded.run.variant is None
    assert loaded.run.server == run_file.run.server


def test_a_version_four_file_must_not_carry_a_variant(tmp_path):
    run_file = build_run_file(
        tmp_path,
        [question("q1", ["https://example.com/a"])],
        RetrievalServer({}),
    )
    path = tmp_path / "runs" / "dense.jsonl"
    write_ablation_run(path, run_file)
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    for line in lines:
        line["schema_version"] = 4
    lines[0]["variant"] = "tok512"
    path.write_text("\n".join(json.dumps(line) for line in lines) + "\n", encoding="utf-8")

    with pytest.raises(ValueError, match="must not carry 'variant'"):
        load_ablation_run(path)


def test_an_answer_jsonl_round_trips_losslessly(tmp_path):
    golden = [answer_question("q1")]
    server = AnswerServer(
        {
            "Question q1?": {
                "answer": "Paris [1]",
                "results": [chunk("doc-a", "chunk-1")],
                "citations": [{"marker": 1, "chunk_id": "chunk-1", "document_id": "doc-a"}],
            }
        }
    )
    run_file = build_answer_run_file(
        tmp_path, golden, server, ScriptedJudge('{"correct": true, "rationale": "same"}')
    )
    path = tmp_path / "runs" / "answer" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[0]["schema_version"] == 5
    assert lines[0]["kind"] == "answer"
    assert lines[0]["judge_model"] == "judge-model"
    assert lines[0]["graders"] == ["correctness"]
    assert lines[0]["grader_fingerprints"] == {
        "correctness": default_judge_specs()["correctness"].fingerprint
    }
    assert lines[1]["answer"] == "Paris [1]"
    assert lines[1]["citations"] == [{"marker": 1, "chunk_id": "chunk-1", "document_id": "doc-a"}]
    assert lines[1]["finish_reason"] == "stop"
    assert lines[1]["usage"] == USAGE
    assert lines[1]["grades"] == {
        "correctness": {
            "score": 1.0,
            "rationale": "normalized match",
            "status": "ok",
        }
    }
    assert lines[-1]["grades"] == {
        "correctness": {
            "mean": 1.0,
            "ok": 1,
            "grader_error": 0,
            "not_applicable": 0,
        }
    }


def test_an_answer_run_keeps_usage_on_the_rewrite_step(tmp_path):
    golden = [answer_question("q1")]
    rewrite_trace = [
        {
            "step": "rewrite_query",
            "duration_ms": 25,
            "model": "chat-model",
            "rewritten_query": "What is the capital of France?",
            "usage": {"prompt_tokens": 9, "completion_tokens": 3, "total_tokens": 12},
        }
    ]
    server = AnswerServer(
        {
            "Question q1?": {
                "answer": "Paris [1]",
                "results": [chunk("doc-a", "chunk-1")],
                "trace": rewrite_trace,
                "citations": [{"marker": 1, "chunk_id": "chunk-1", "document_id": "doc-a"}],
            }
        }
    )
    run_file = build_answer_run_file(
        tmp_path, golden, server, ScriptedJudge('{"correct": true, "rationale": "same"}')
    )
    path = tmp_path / "runs" / "answer-trace" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    [result] = run_file.run.questions
    assert result.trace[0].usage == Usage(prompt_tokens=9, completion_tokens=3, total_tokens=12)
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[1]["trace"] == [
        {
            "step": "rewrite_query",
            "technique": None,
            "duration_ms": 25,
            "model": "chat-model",
            "rewritten_query": "What is the capital of France?",
            "usage": {"prompt_tokens": 9, "completion_tokens": 3, "total_tokens": 12},
        }
    ]


def test_an_answer_error_question_round_trips(tmp_path):
    golden = [answer_question("q1")]
    server = AnswerServer(
        {},
        failing_queries={"Question q1?"},
        failure_status=500,
    )
    run_file = build_answer_run_file(tmp_path, golden, server, ScriptedJudge())
    path = tmp_path / "runs" / "answer-error" / "dense.jsonl"

    write_ablation_run(path, run_file)

    assert load_ablation_run(path) == run_file
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[1]["status"] == "error"
    assert lines[1]["answer"] is None
    assert lines[1]["citations"] == []
    assert lines[1]["finish_reason"] is None
    assert lines[1]["usage"] is None
    assert lines[1]["grades"] == {}


def graded_result(question_id, grade):
    return QuestionResult(
        id=question_id,
        slices=("inference_query",),
        status=QuestionStatus.SCORED,
        evidence=("https://example.com/a",),
        retrieved=(),
        trace=(),
        metrics=QuestionMetrics(1.0, 1.0, 1.0, 1.0),
        latency_ms=10.0,
        answer="An answer.",
        finish_reason="stop",
        usage=Usage(prompt_tokens=1, completion_tokens=1, total_tokens=2),
        grades={"faithfulness": grade},
    )


def test_grade_outcomes_counts_not_applicable_apart_from_grader_error():
    results = [
        graded_result("q1", Grade(score=1.0, rationale="supported", status=GradeStatus.OK)),
        graded_result(
            "q2",
            Grade(score=None, rationale="judge failed", status=GradeStatus.GRADER_ERROR),
        ),
        graded_result(
            "q3",
            Grade(score=None, rationale="empty answer", status=GradeStatus.NOT_APPLICABLE),
        ),
        QuestionResult(
            id="q4",
            slices=(),
            status=QuestionStatus.ERROR,
            evidence=(),
            retrieved=(),
            trace=(),
            metrics=None,
            latency_ms=0.0,
            error="HTTP 500",
        ),
    ]

    assert grade_outcomes(results, "faithfulness") == GradeOutcomes(
        scores=(1.0,), grader_error=1, not_applicable=1
    )


def write_not_applicable_run_file(tmp_path):
    golden = [answer_question("q1")]
    server = AnswerServer({"Question q1?": {"answer": "", "results": [chunk("doc-a", "chunk-1")]}})
    run_file = build_answer_run_file(
        tmp_path,
        golden,
        server,
        ScriptedJudge(),
        graders=[FaithfulnessGrader(ScriptedJudge())],
    )
    path = tmp_path / "runs" / "not-applicable" / "dense.jsonl"
    write_ablation_run(path, run_file)
    return path, run_file


def test_a_not_applicable_grade_and_its_summary_count_round_trip(tmp_path):
    path, run_file = write_not_applicable_run_file(tmp_path)

    assert load_ablation_run(path) == run_file
    lines = [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]
    assert lines[1]["grades"]["faithfulness"] == {
        "score": None,
        "rationale": "empty answer",
        "status": "not_applicable",
    }
    assert lines[-1]["grades"]["faithfulness"] == {
        "mean": None,
        "ok": 0,
        "grader_error": 0,
        "not_applicable": 1,
    }


def test_an_answer_header_records_each_graders_version(tmp_path):
    path, run_file = write_not_applicable_run_file(tmp_path)

    assert run_file.run.grader_versions == {"faithfulness": 2}
    header = json.loads(path.read_text(encoding="utf-8").splitlines()[0])
    assert header["grader_versions"] == {"faithfulness": 2}
    assert load_ablation_run(path).run.grader_versions == {"faithfulness": 2}


def test_an_answer_header_without_grader_versions_reads_version_one(tmp_path):
    path, _ = write_not_applicable_run_file(tmp_path)
    lines = path.read_text(encoding="utf-8").splitlines()
    header = json.loads(lines[0])
    del header["grader_versions"]
    lines[0] = json.dumps(header)
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")

    assert load_ablation_run(path).run.grader_versions == {"faithfulness": 1}


def test_a_summary_without_not_applicable_loads_it_as_zero(tmp_path):
    path, _ = write_not_applicable_run_file(tmp_path)
    lines = path.read_text(encoding="utf-8").splitlines()
    summary = json.loads(lines[-1])
    del summary["grades"]["faithfulness"]["not_applicable"]
    path.write_text("\n".join([*lines[:-1], json.dumps(summary)]) + "\n", encoding="utf-8")

    loaded = load_ablation_run(path)

    assert loaded.run.summary.grades["faithfulness"] == GradeSummary(
        mean=None, ok=0, grader_error=0, not_applicable=0
    )


def test_a_version_1_file_loads_as_a_retrieval_run(tmp_path):
    path = tmp_path / "v1.jsonl"
    header = {
        "schema_version": 1,
        "type": "run",
        "run_id": "v1",
        "config": {"name": "dense", "techniques": ["dense"]},
        "top_k": 10,
        "concurrency": 1,
        "golden_set": {"path": "golden.jsonl", "sha256": "0" * 64, "questions": 0},
        "manifest": {"path": "manifest.jsonl", "sha256": "0" * 64},
        "base_url": BASE_URL,
        "harness_version": HARNESS_VERSION,
        "started_at": "2026-01-01T00:00:00+00:00",
    }
    summary = {
        "schema_version": 1,
        "type": "summary",
        "metrics": {"recall@5": None, "recall@10": None, "mrr": None, "ndcg@10": None},
        "counts": {"scored": 0, "skipped": 0, "error": 0},
        "latency_ms": {"p50": None, "p95": None},
        "finished_at": "2026-01-01T00:00:01+00:00",
    }
    path.write_text(
        json.dumps(header) + "\n" + json.dumps(summary) + "\n",
        encoding="utf-8",
    )

    loaded = load_ablation_run(path)

    assert loaded.run.kind is RunKind.RETRIEVAL
    assert loaded.run.server is None
    assert loaded.run.response_models == {}
    assert loaded.run.invalid_reason is None
    assert loaded.run.model_mode is ModelMode.UNKNOWN
    assert loaded.run.judge_model is None
    assert loaded.run.graders == ()
    assert loaded.run.summary.grades == {}
