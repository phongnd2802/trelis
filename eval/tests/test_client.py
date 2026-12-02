"""Tests for the public HTTP API client, using MockTransport (no server)."""

import json

import httpx
import pytest

from trelis_eval.client import (
    AnswerDebug,
    AnswerResult,
    Chunk,
    Citation,
    Document,
    ParentExpansion,
    QueryEvidence,
    RetrievalAnswer,
    RetrievedChunk,
    ServerModel,
    ServerTokenizer,
    ServerVersion,
    TraceStep,
    TrelisClient,
    TrelisError,
    Usage,
    estimate_tokenizer_refusal,
)

BASE_URL = "http://trelis.test"
API_KEY = "test-key-never-logged"


def document(**overrides):
    value = {
        "id": "doc-1",
        "title": "Alpha Mission Launches",
        "file_name": "alpha-mission-launches-1234abcd.md",
        "parse_status": "pending",
        "parse_error": "",
    }
    value.update(overrides)
    return value


def make_client(handler):
    return TrelisClient(BASE_URL, API_KEY, transport=httpx.MockTransport(handler))


def test_me_sends_the_bearer_key_and_reads_the_bare_principal():
    seen = {}

    def handler(request):
        seen["authorization"] = request.headers["authorization"]
        seen["method"] = request.method
        seen["url"] = str(request.url)
        return httpx.Response(200, json={"id": "p1", "name": "alice", "groups": []})

    with make_client(handler) as client:
        principal = client.me()

    assert principal == {"id": "p1", "name": "alice", "groups": []}
    assert seen == {
        "authorization": f"Bearer {API_KEY}",
        "method": "GET",
        "url": f"{BASE_URL}/me",
    }


VERSION_DATA = {
    "revision": "a1b2c3d",
    "prompt_set": "11111111",
    "prompts": {"answer": "1a2b3c4d", "rewrite": "5e6f7a8b"},
    "models": {
        "chat": {"model": "gpt-4o-mini", "protocol": "openai_completions"},
        "embedding": {"model": "text-embedding-3-small"},
    },
}


def test_version_reads_the_revision_prompt_versions_and_models():
    seen = {}

    def handler(request):
        seen["authorization"] = request.headers["authorization"]
        seen["method"] = request.method
        seen["url"] = str(request.url)
        return httpx.Response(200, json={"success": True, "data": VERSION_DATA})

    with make_client(handler) as client:
        version = client.version()

    assert version == ServerVersion(
        revision="a1b2c3d",
        prompt_set="11111111",
        prompts={"answer": "1a2b3c4d", "rewrite": "5e6f7a8b"},
        models={
            "chat": ServerModel(model="gpt-4o-mini", protocol="openai_completions"),
            "embedding": ServerModel(model="text-embedding-3-small"),
        },
        raw=VERSION_DATA,
    )
    assert seen == {
        "authorization": f"Bearer {API_KEY}",
        "method": "GET",
        "url": f"{BASE_URL}/version",
    }


def test_version_reads_the_tokenizer():
    data = {
        **VERSION_DATA,
        "tokenizer": {
            "name": "Qwen/Qwen3-Embedding-8B@1d8ad4c",
            "sha256": "83cdf8c3a34f68862319cb1810ee7b1e2c0a44e0864ae930194ddb76bb7feb8d",
        },
    }

    with make_client(
        lambda request: httpx.Response(200, json={"success": True, "data": data})
    ) as client:
        version = client.version()

    assert version.tokenizer == ServerTokenizer(
        name="Qwen/Qwen3-Embedding-8B@1d8ad4c",
        sha256="83cdf8c3a34f68862319cb1810ee7b1e2c0a44e0864ae930194ddb76bb7feb8d",
    )
    assert version.raw == data


def test_version_without_the_tokenizer_field_reports_none():
    with make_client(
        lambda request: httpx.Response(200, json={"success": True, "data": VERSION_DATA})
    ) as client:
        version = client.version()

    assert version.tokenizer is None


@pytest.mark.parametrize(
    "tokenizer",
    [
        [],
        "estimate",
        {},
        {"name": ""},
        {"name": 1},
        {"name": "estimate", "sha256": 1},
        {"name": "estimate", "sha256": " "},
    ],
)
def test_version_rejects_a_malformed_tokenizer(tokenizer):
    data = {**VERSION_DATA, "tokenizer": tokenizer}

    with (
        make_client(
            lambda request: httpx.Response(200, json={"success": True, "data": data})
        ) as client,
        pytest.raises(TrelisError, match="malformed version"),
    ):
        client.version()


def test_estimate_tokenizer_refusal():
    def version(tokenizer):
        return ServerVersion(
            revision="r",
            prompt_set="s",
            prompts={},
            models={},
            raw={},
            tokenizer=tokenizer,
        )

    assert estimate_tokenizer_refusal(version(None)) is None
    assert estimate_tokenizer_refusal(version(ServerTokenizer(name="real/tokenizer"))) is None
    refusal = estimate_tokenizer_refusal(version(ServerTokenizer(name="estimate")))
    assert refusal is not None
    assert "without the real tokenizer" in refusal
    assert "-tags hftokenizers" in refusal
    assert "make tokenizer" in refusal


def test_version_reads_the_effective_chunking_config():
    data = {
        **VERSION_DATA,
        "chunking": {
            "strategy": "recursive",
            "chunk_size": 512,
            "chunk_overlap": 80,
            "parent_child": False,
            "parent_chunk_size": 2048,
        },
    }

    with make_client(
        lambda request: httpx.Response(200, json={"success": True, "data": data})
    ) as client:
        version = client.version()

    assert version.chunking == data["chunking"]
    assert version.raw == data


def test_version_without_chunking_reports_none():
    with make_client(
        lambda request: httpx.Response(200, json={"success": True, "data": VERSION_DATA})
    ) as client:
        version = client.version()

    assert version.chunking is None


@pytest.mark.parametrize(
    "chunking",
    [
        [],
        "recursive",
        {"chunk_size": [512]},
        {"chunk_size": {"value": 512}},
        {"chunk_size": None},
        {"": 512},
    ],
)
def test_version_rejects_a_malformed_chunking_config(chunking):
    data = {**VERSION_DATA, "chunking": chunking}

    with (
        make_client(
            lambda request: httpx.Response(200, json={"success": True, "data": data})
        ) as client,
        pytest.raises(TrelisError, match="malformed version"),
    ):
        client.version()


@pytest.mark.parametrize(
    "data",
    [
        {"prompt_set": "s", "prompts": {}, "models": {}},
        {"revision": "r", "prompts": {}, "models": {}},
        {"revision": "r", "prompt_set": "s", "prompts": [], "models": {}},
        {"revision": "r", "prompt_set": "s", "prompts": {"answer": 1}, "models": {}},
        {"revision": "r", "prompt_set": "s", "prompts": {}, "models": []},
        {"revision": "r", "prompt_set": "s", "prompts": {}, "models": {"chat": "gpt"}},
        {"revision": "r", "prompt_set": "s", "prompts": {}, "models": {"chat": {}}},
        {
            "revision": "r",
            "prompt_set": "s",
            "prompts": {},
            "models": {"chat": {"model": "gpt", "protocol": 1}},
        },
    ],
)
def test_version_rejects_a_malformed_answer(data):
    def handler(request):
        return httpx.Response(200, json={"success": True, "data": data})

    with make_client(handler) as client, pytest.raises(TrelisError, match="malformed version"):
        client.version()


def test_version_ignores_an_unknown_field():
    data = {**VERSION_DATA, "build_time": "2026-01-01T00:00:00Z"}

    def handler(request):
        return httpx.Response(200, json={"success": True, "data": data})

    with make_client(handler) as client:
        version = client.version()

    assert version.raw == data


def test_upload_document_sends_multipart_file_and_comma_joined_access_list():
    seen = {}

    def handler(request):
        seen["content_type"] = request.headers["content-type"]
        seen["body"] = request.content
        return httpx.Response(200, json={"success": True, "data": document()})

    result = make_client(handler).upload_document(
        "alpha.md", b"# Alpha\n", principals=["alice", "bob"], groups=["team"]
    )

    assert result.document == Document(
        id="doc-1",
        title="Alpha Mission Launches",
        file_name="alpha-mission-launches-1234abcd.md",
        parse_status="pending",
    )
    assert result.duplicate is False
    assert seen["content_type"].startswith("multipart/form-data; boundary=")
    assert b'name="file"; filename="alpha.md"' in seen["body"]
    assert b"# Alpha" in seen["body"]
    assert b'name="principals"' in seen["body"]
    assert b"alice,bob" in seen["body"]
    assert b'name="groups"' in seen["body"]
    assert b"team" in seen["body"]


def test_upload_document_omits_empty_access_list_fields():
    seen = {}

    def handler(request):
        seen["body"] = request.content
        return httpx.Response(200, json={"success": True, "data": document()})

    make_client(handler).upload_document("alpha.md", b"# Alpha\n")

    assert b'name="principals"' not in seen["body"]
    assert b'name="groups"' not in seen["body"]


def test_duplicate_upload_returns_the_earlier_document_flagged():
    earlier = document(id="doc-earlier", parse_status="completed")

    def handler(request):
        return httpx.Response(
            409,
            json={
                "success": False,
                "message": "Document already exists: alpha.md",
                "data": earlier,
                "code": "duplicate_document",
            },
        )

    result = make_client(handler).upload_document("alpha.md", b"# Alpha\n")

    assert result.duplicate is True
    assert result.document == Document(
        id="doc-earlier",
        title="Alpha Mission Launches",
        file_name="alpha-mission-launches-1234abcd.md",
        parse_status="completed",
    )


def test_get_document_reads_parse_state():
    def handler(request):
        assert request.method == "GET"
        assert str(request.url) == f"{BASE_URL}/documents/doc-1"
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": document(parse_status="failed", parse_error="parse: unsupported file"),
            },
        )

    fetched = make_client(handler).get_document("doc-1")

    assert fetched.parse_status == "failed"
    assert fetched.parse_error == "parse: unsupported file"


def test_get_chunk_reads_its_source_text():
    def handler(request):
        assert request.method == "GET"
        assert str(request.url) == f"{BASE_URL}/chunks/chunk-1"
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {
                    "id": "chunk-1",
                    "document_id": "doc-1",
                    "seq": 2,
                    "content": "The Alpha Mission launched in 2024.",
                    "context_header": "# Alpha Mission Launches",
                    "start_offset": 0,
                    "end_offset": 38,
                    "created_at": "2026-01-01T00:00:00Z",
                },
            },
        )

    chunk = make_client(handler).get_chunk("chunk-1")

    assert chunk == Chunk(
        id="chunk-1",
        document_id="doc-1",
        seq=2,
        content="The Alpha Mission launched in 2024.",
        context_header="# Alpha Mission Launches",
    )


def test_get_chunk_rejects_a_malformed_chunk():
    def handler(request):
        return httpx.Response(
            200,
            json={"success": True, "data": {"id": "chunk-1", "document_id": "doc-1"}},
        )

    with pytest.raises(TrelisError, match="malformed Chunk"):
        make_client(handler).get_chunk("chunk-1")


def test_get_chunk_404_is_a_trelis_error():
    def handler(request):
        return httpx.Response(
            404,
            json={
                "success": False,
                "error": {"code": 1004, "message": "No readable Chunk", "details": None},
            },
        )

    with pytest.raises(TrelisError) as caught:
        make_client(handler).get_chunk("missing")

    assert caught.value.status == 404
    assert caught.value.code == 1004
    assert "No readable Chunk" in caught.value.message


def test_application_error_envelope_becomes_trelis_error():
    def handler(request):
        return httpx.Response(
            404,
            json={
                "success": False,
                "error": {"code": 1004, "message": "No readable Document", "details": None},
            },
        )

    with pytest.raises(TrelisError) as caught:
        make_client(handler).get_document("missing")

    assert caught.value.status == 404
    assert caught.value.code == 1004
    assert caught.value.message == "No readable Document"
    assert API_KEY not in str(caught.value)


def test_router_error_body_becomes_trelis_error_without_a_code():
    def handler(request):
        return httpx.Response(401, json={"error": "invalid API key"})

    with pytest.raises(TrelisError) as caught:
        make_client(handler).me()

    assert caught.value.status == 401
    assert caught.value.code is None
    assert caught.value.message == "invalid API key"
    assert API_KEY not in str(caught.value)


def test_a_malformed_success_envelope_is_an_error():
    def handler(request):
        return httpx.Response(200, json={"data": document()})

    with pytest.raises(TrelisError, match="malformed response envelope"):
        make_client(handler).get_document("doc-1")


def retrieval_data():
    return {
        "results": [
            {
                "chunk_id": "chunk-1",
                "document_id": "doc-1",
                "seq": 0,
                "content": "The Alpha Mission launched in 2024.",
                "context_header": "# Alpha Mission Launches",
                "score": 0.75,
                "scores": {"dense": 0.75},
            },
            {
                "chunk_id": "chunk-2",
                "document_id": "doc-2",
                "seq": 3,
                "content": "The Beta Probe returned in 2024.",
                "context_header": "",
                "score": 0.5,
                "scores": {"dense": 0.5},
            },
        ],
        "trace": [
            {
                "step": "embed_query",
                "technique": "dense",
                "duration_ms": 4,
                "model": "text-embedding-3-small",
            },
            {"step": "search", "technique": "dense", "duration_ms": 6, "candidates": 2},
        ],
    }


def test_retrieve_posts_the_query_top_k_and_techniques_and_parses_the_answer():
    seen = {}

    def handler(request):
        seen["method"] = request.method
        seen["url"] = str(request.url)
        seen["body"] = json.loads(request.content)
        return httpx.Response(200, json={"success": True, "data": retrieval_data()})

    answer = make_client(handler).retrieve("Which missions?", 5, ["dense", "bm25"])

    assert seen == {
        "method": "POST",
        "url": f"{BASE_URL}/retrieve",
        "body": {
            "query": "Which missions?",
            "top_k": 5,
            "retrieval_config": {"techniques": ["dense", "bm25"]},
        },
    }
    assert answer == RetrievalAnswer(
        results=(
            RetrievedChunk(
                chunk_id="chunk-1",
                document_id="doc-1",
                seq=0,
                content="The Alpha Mission launched in 2024.",
                context_header="# Alpha Mission Launches",
                score=0.75,
                scores={"dense": 0.75},
            ),
            RetrievedChunk(
                chunk_id="chunk-2",
                document_id="doc-2",
                seq=3,
                content="The Beta Probe returned in 2024.",
                context_header="",
                score=0.5,
                scores={"dense": 0.5},
            ),
        ),
        trace=(
            TraceStep(
                step="embed_query",
                technique="dense",
                duration_ms=4,
                model="text-embedding-3-small",
                candidates=None,
            ),
            TraceStep(
                step="search",
                technique="dense",
                duration_ms=6,
                model=None,
                candidates=2,
            ),
        ),
    )


def test_retrieve_reports_an_unimplemented_technique_as_the_validation_error():
    def handler(request):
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

    with pytest.raises(TrelisError) as caught:
        make_client(handler).retrieve("Which?", 10, ["bm25"])

    assert caught.value.status == 400
    assert caught.value.code == 1010
    assert "bm25" in caught.value.message


@pytest.mark.parametrize(
    "data",
    [
        {"results": "nope", "trace": []},
        {"results": [{"chunk_id": 1}], "trace": []},
        {
            "results": [
                {
                    "chunk_id": "chunk-1",
                    "document_id": "doc-1",
                    "seq": 0,
                    "content": "text",
                    "context_header": "",
                    "score": "high",
                    "scores": {},
                }
            ],
            "trace": [],
        },
        {
            "results": [
                {
                    "chunk_id": "chunk-1",
                    "document_id": "doc-1",
                    "seq": 0,
                    "content": "text",
                    "context_header": "",
                    "score": 1.0,
                    "scores": [],
                }
            ],
            "trace": [],
        },
        {"results": [], "trace": [{"step": "search", "duration_ms": "slow"}]},
    ],
)
def test_retrieve_rejects_a_malformed_answer(data):
    def handler(request):
        return httpx.Response(200, json={"success": True, "data": data})

    with pytest.raises(TrelisError, match="malformed retrieval answer"):
        make_client(handler).retrieve("Which?", 10, ["dense"])


def test_retrieve_accepts_a_trace_step_without_optional_fields():
    def handler(request):
        return httpx.Response(
            200,
            json={
                "success": True,
                "data": {
                    "results": [],
                    "trace": [{"step": "search", "duration_ms": 1}],
                },
            },
        )

    answer = make_client(handler).retrieve("Which?", 10, ["dense"])

    assert answer.trace == (
        TraceStep(step="search", technique=None, duration_ms=1, model=None, candidates=None),
    )


def test_a_trace_step_keeps_the_decomposition_queries_and_usage():
    step = TraceStep.from_json(
        {
            "step": "decompose_query",
            "duration_ms": 30,
            "model": "chat-model",
            "queries": [
                {"query": "Which missions launched?", "chunk_ids": ["chunk-1", "chunk-2"]},
                {"query": "When did Alpha launch?", "chunk_ids": ["chunk-1"]},
            ],
            "usage": {"prompt_tokens": 100, "completion_tokens": 10, "total_tokens": 110},
        }
    )

    assert step == TraceStep(
        step="decompose_query",
        technique=None,
        duration_ms=30,
        model="chat-model",
        candidates=None,
        queries=(
            QueryEvidence(query="Which missions launched?", chunk_ids=("chunk-1", "chunk-2")),
            QueryEvidence(query="When did Alpha launch?", chunk_ids=("chunk-1",)),
        ),
        usage=Usage(prompt_tokens=100, completion_tokens=10, total_tokens=110),
    )
    assert step.rewritten_query is None
    assert step.query_index is None
    assert step.expanded is None


def test_a_trace_step_keeps_the_rewrite_index_and_expansion_fields():
    rewrite = TraceStep.from_json(
        {
            "step": "rewrite_query",
            "duration_ms": 5,
            "model": "chat-model",
            "rewritten_query": "Who launched the Alpha Mission?",
            "usage": {"prompt_tokens": 7, "completion_tokens": 3, "total_tokens": 10},
        }
    )
    assert rewrite.rewritten_query == "Who launched the Alpha Mission?"
    assert rewrite.usage == Usage(prompt_tokens=7, completion_tokens=3, total_tokens=10)

    search = TraceStep.from_json(
        {
            "step": "search",
            "technique": "dense",
            "duration_ms": 6,
            "candidates": 2,
            "query_index": 1,
        }
    )
    assert search.query_index == 1

    expand = TraceStep.from_json(
        {
            "step": "expand_parents",
            "technique": "parent_child",
            "duration_ms": 2,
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
        }
    )
    assert expand.expanded == (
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


def test_a_trace_step_keeps_an_empty_expanded_list_apart_from_an_absent_one():
    expanded = TraceStep.from_json({"step": "expand_parents", "duration_ms": 1, "expanded": []})
    absent = TraceStep.from_json({"step": "search", "duration_ms": 1})

    assert expanded.expanded == ()
    assert absent.expanded is None


def test_a_trace_step_keeps_the_hypothetical_answer():
    step = TraceStep.from_json(
        {
            "step": "generate_hypothetical",
            "technique": "hyde",
            "duration_ms": 12,
            "model": "chat-model",
            "hypothetical": "The Alpha Mission launched in 2024.",
            "usage": {"prompt_tokens": 20, "completion_tokens": 8, "total_tokens": 28},
        }
    )

    assert step == TraceStep(
        step="generate_hypothetical",
        technique="hyde",
        duration_ms=12,
        model="chat-model",
        candidates=None,
        hypothetical="The Alpha Mission launched in 2024.",
        usage=Usage(prompt_tokens=20, completion_tokens=8, total_tokens=28),
    )
    assert step.rewritten_query is None
    assert step.queries is None
    assert step.expanded is None


def test_a_trace_step_keeps_the_tool_name():
    step = TraceStep.from_json({"step": "tool_call", "duration_ms": 5, "tool": "chunk_search"})

    assert step == TraceStep(
        step="tool_call",
        technique=None,
        duration_ms=5,
        model=None,
        candidates=None,
        tool="chunk_search",
    )


def test_a_trace_step_keeps_the_compaction_summary():
    step = TraceStep.from_json(
        {
            "step": "compact_history",
            "technique": "query_rewrite",
            "duration_ms": 15,
            "model": "chat-model",
            "summary": "The user asked about the Alpha Mission and 2024.",
            "compacted_turns": 3,
            "usage": {"prompt_tokens": 30, "completion_tokens": 9, "total_tokens": 39},
        }
    )

    assert step == TraceStep(
        step="compact_history",
        technique="query_rewrite",
        duration_ms=15,
        model="chat-model",
        candidates=None,
        summary="The user asked about the Alpha Mission and 2024.",
        compacted_turns=3,
        usage=Usage(prompt_tokens=30, completion_tokens=9, total_tokens=39),
    )
    assert step.rewritten_query is None
    assert step.queries is None
    assert step.expanded is None


def test_a_trace_step_keeps_the_response_model():
    step = TraceStep.from_json(
        {
            "step": "generate",
            "technique": None,
            "duration_ms": 900,
            "model": "chat-model",
            "response_model": "gpt-4o-2024-08-06",
        }
    )

    assert step.response_model == "gpt-4o-2024-08-06"
    assert (
        TraceStep.from_json(
            {"step": "generate", "technique": None, "duration_ms": 900, "model": "chat-model"}
        ).response_model
        is None
    )


def test_a_trace_step_ignores_an_unknown_field():
    step = TraceStep.from_json(
        {"step": "search", "duration_ms": 1, "candidates": 2, "future_field": {"x": 1}}
    )

    assert step == TraceStep(step="search", technique=None, duration_ms=1, model=None, candidates=2)


@pytest.mark.parametrize(
    "fields",
    [
        {"rewritten_query": 7},
        {"hypothetical": 7},
        {"summary": 7},
        {"tool": 7},
        {"response_model": 7},
        {"compacted_turns": "three"},
        {"queries": "nope"},
        {"queries": [{"query": "q", "chunk_ids": "nope"}]},
        {"queries": [{"query": "q", "chunk_ids": [1]}]},
        {"queries": [{"query": "q"}]},
        {"queries": [{"query": "q", "chunk_ids": []}, "nope"]},
        {"query_index": "first"},
        {"usage": {"prompt_tokens": 1, "completion_tokens": 2}},
        {"usage": []},
        {"expanded": "nope"},
        {"expanded": [{"chunk_id": "c", "matched_chunk_ids": []}]},
        {"expanded": [{"chunk_id": "c", "parent_chunk_id": 5, "matched_chunk_ids": []}]},
        {"expanded": [{"chunk_id": "c", "parent_chunk_id": None, "matched_chunk_ids": "nope"}]},
    ],
)
def test_a_trace_step_rejects_a_malformed_new_field(fields):
    with pytest.raises(ValueError):
        TraceStep.from_json({"step": "search", "duration_ms": 1, **fields})


def answer_data():
    data = retrieval_data()
    return {
        "answer": "The Alpha Mission launched in 2024 [1].",
        "citations": [{"marker": 1, "chunk_id": "chunk-1", "document_id": "doc-1"}],
        "finish_reason": "stop",
        "debug": {
            "results": data["results"],
            "trace": data["trace"],
            "usage": {"prompt_tokens": 120, "completion_tokens": 20, "total_tokens": 140},
        },
    }


def test_answer_posts_the_query_with_debug_and_parses_the_answer():
    seen = {}

    def handler(request):
        seen["method"] = request.method
        seen["url"] = str(request.url)
        seen["body"] = json.loads(request.content)
        return httpx.Response(200, json={"success": True, "data": answer_data()})

    result = make_client(handler).answer("Which missions?", 5, ["dense", "bm25"])

    assert seen == {
        "method": "POST",
        "url": f"{BASE_URL}/answer",
        "body": {
            "query": "Which missions?",
            "top_k": 5,
            "retrieval_config": {"techniques": ["dense", "bm25"]},
            "debug": True,
        },
    }
    assert result == AnswerResult(
        answer="The Alpha Mission launched in 2024 [1].",
        citations=(Citation(marker=1, chunk_id="chunk-1", document_id="doc-1"),),
        finish_reason="stop",
        debug=AnswerDebug(
            results=(
                RetrievedChunk(
                    chunk_id="chunk-1",
                    document_id="doc-1",
                    seq=0,
                    content="The Alpha Mission launched in 2024.",
                    context_header="# Alpha Mission Launches",
                    score=0.75,
                    scores={"dense": 0.75},
                ),
                RetrievedChunk(
                    chunk_id="chunk-2",
                    document_id="doc-2",
                    seq=3,
                    content="The Beta Probe returned in 2024.",
                    context_header="",
                    score=0.5,
                    scores={"dense": 0.5},
                ),
            ),
            trace=(
                TraceStep(
                    step="embed_query",
                    technique="dense",
                    duration_ms=4,
                    model="text-embedding-3-small",
                    candidates=None,
                ),
                TraceStep(
                    step="search",
                    technique="dense",
                    duration_ms=6,
                    model=None,
                    candidates=2,
                ),
            ),
            usage=Usage(prompt_tokens=120, completion_tokens=20, total_tokens=140),
        ),
    )


def test_answer_sends_the_mode_only_when_it_is_asked_for():
    seen = []

    def handler(request):
        seen.append(json.loads(request.content))
        return httpx.Response(200, json={"success": True, "data": answer_data()})

    client = make_client(handler)
    client.answer("Which?", 10, ["dense"], mode="agent")
    client.answer("Which?", 10, ["dense"])

    assert seen[0]["mode"] == "agent"
    assert "mode" not in seen[1]


def test_answer_without_debug_keeps_the_debug_object_absent():
    data = answer_data()
    del data["debug"]

    def handler(request):
        seen["body"] = json.loads(request.content)
        return httpx.Response(200, json={"success": True, "data": data})

    seen = {}

    result = make_client(handler).answer("Which?", 10, ["dense"], debug=False)

    assert seen["body"]["debug"] is False
    assert result.debug is None


def test_answer_raises_trelis_error_like_retrieve():
    def handler(request):
        return httpx.Response(
            400,
            json={
                "success": False,
                "error": {"code": 1010, "message": "bad request", "details": None},
            },
        )

    with pytest.raises(TrelisError) as caught:
        make_client(handler).answer("Which?", 10, ["dense"])

    assert caught.value.status == 400
    assert caught.value.code == 1010


@pytest.mark.parametrize(
    "data",
    [
        {**answer_data(), "answer": None},
        {**answer_data(), "citations": "nope"},
        {**answer_data(), "finish_reason": None},
        {
            **answer_data(),
            "debug": {
                "results": [],
                "trace": [],
                "usage": {"prompt_tokens": "many"},
            },
        },
    ],
)
def test_answer_rejects_a_malformed_answer(data):
    def handler(request):
        return httpx.Response(200, json={"success": True, "data": data})

    with pytest.raises(TrelisError, match="malformed answer"):
        make_client(handler).answer("Which?", 10, ["dense"])


def test_answer_requires_the_debug_object_when_it_asked_for_one():
    data = answer_data()
    del data["debug"]

    def handler(request):
        return httpx.Response(200, json={"success": True, "data": data})

    with pytest.raises(TrelisError, match="debug"):
        make_client(handler).answer("Which?", 10, ["dense"])
