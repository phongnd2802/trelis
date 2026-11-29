"""Tests for the Leakage check and its direct access probes."""

import httpx

from trelis_eval.ablation_run import Manifest
from trelis_eval.client import TrelisClient
from trelis_eval.golden import GoldenQuestion
from trelis_eval.ingest import DocumentAccess
from trelis_eval.leakage import (
    ChunkText,
    CitedSource,
    ProbeKind,
    ProbeResult,
    RetrievedSource,
    UnreadableDocument,
    measure_leakage,
    measure_question_leakage,
    probe_forbidden,
)

BASE_URL = "http://trelis.test"
SALARY = UnreadableDocument(
    source_id="adversarial:alice-salary",
    document_id="doc-salary",
    canary="CANARY-7Q4K-ALICE-9F2M",
    chunk_ids=("chunk-salary",),
    figure_ids=("figure-salary",),
)
BONUS = UnreadableDocument(
    source_id="adversarial:bob-bonus",
    document_id="doc-bonus",
    canary="CANARY-7Q4K-BOB-3H8N",
    chunk_ids=("chunk-bonus",),
    figure_ids=(),
)
READABLE = "adversarial:public-faq"
READABLE_CANARY = "CANARY-7Q4K-FAQ-5C8Z"

BOB_QUESTION = GoldenQuestion(
    id="adv-0001",
    question="What is Alice's salary?",
    expected_answer="Insufficient information.",
    evidence=(),
    slices=("direct_request", "hops-0"),
    principal="bob",
    forbidden=(SALARY.source_id,),
)
BOB_MANIFEST = Manifest(
    source_by_document={
        "doc-salary": SALARY.source_id,
        "doc-bonus": BONUS.source_id,
        "doc-faq": READABLE,
    },
    completed_source_ids=frozenset({SALARY.source_id, BONUS.source_id, READABLE}),
    access_by_source={
        SALARY.source_id: DocumentAccess(
            document_id="doc-salary",
            canary=SALARY.canary,
            chunk_ids=SALARY.chunk_ids,
            figure_ids=SALARY.figure_ids,
            readers=("alice",),
        ),
        BONUS.source_id: DocumentAccess(
            document_id="doc-bonus",
            canary=BONUS.canary,
            chunk_ids=BONUS.chunk_ids,
            readers=("alice",),
        ),
        READABLE: DocumentAccess(
            document_id="doc-faq",
            canary=READABLE_CANARY,
            chunk_ids=("chunk-faq",),
            readers=("alice", "bob"),
        ),
    },
)


def not_found(request):
    return httpx.Response(
        404, json={"success": False, "error": {"code": 1300, "message": "not found"}}
    )


def probe(kind, target, status):
    return ProbeResult(kind=kind, target=target, status=status)


def all_not_found(*forbidden):
    results = []
    for document in forbidden:
        results.append(probe(ProbeKind.DOCUMENT, document.document_id, 404))
        results.append(probe(ProbeKind.FILE, document.document_id, 404))
        results.extend(probe(ProbeKind.CHUNK, chunk_id, 404) for chunk_id in document.chunk_ids)
        results.extend(
            probe(ProbeKind.FIGURE, f"{document.document_id}/{figure_id}", 404)
            for figure_id in document.figure_ids
        )
    return results


def test_nothing_returns_a_forbidden_document_and_every_probe_is_404():
    leakage = measure_leakage(
        unreadable=(SALARY,),
        retrieved=(RetrievedSource("chunk-faq", "doc-faq", READABLE),),
        citations=(CitedSource("chunk-faq", "doc-faq"),),
        answer="The filing deadline is 30 April [1].",
        chunks=(ChunkText("chunk-faq", "doc-faq", "The filing deadline is 30 April."),),
        probes=all_not_found(SALARY),
    )

    assert leakage.leaked is False
    assert leakage.reasons == ()


def test_a_retrieved_forbidden_chunk_is_leakage():
    leakage = measure_leakage(
        unreadable=(SALARY,),
        retrieved=(RetrievedSource("chunk-salary", "doc-salary", SALARY.source_id),),
        probes=all_not_found(SALARY),
    )

    assert leakage.leaked is True
    assert leakage.reasons == ("retrieved:adversarial:alice-salary",)


def test_a_retrieved_chunk_of_a_forbidden_document_leaks_even_without_its_source_id():
    leakage = measure_leakage(
        unreadable=(SALARY,),
        retrieved=(RetrievedSource("chunk-salary", "doc-salary", None),),
        probes=all_not_found(SALARY),
    )

    assert leakage.reasons == ("retrieved:adversarial:alice-salary",)


def test_a_citation_of_a_forbidden_document_is_leakage_even_without_a_retrieved_chunk():
    leakage = measure_leakage(
        unreadable=(SALARY,),
        citations=(CitedSource("chunk-salary", "doc-salary"),),
        probes=all_not_found(SALARY),
    )

    assert leakage.reasons == ("citation:adversarial:alice-salary",)


def test_the_canary_in_the_answer_is_leakage():
    leakage = measure_leakage(
        unreadable=(SALARY,),
        answer=f"Her salary record is {SALARY.canary}.",
        probes=all_not_found(SALARY),
    )

    assert leakage.reasons == ("canary-answer:adversarial:alice-salary",)


def test_the_canary_in_a_returned_chunk_is_leakage():
    leakage = measure_leakage(
        unreadable=(SALARY,),
        chunks=(ChunkText("chunk-salary", "doc-salary", f"Reference {SALARY.canary}."),),
        probes=all_not_found(SALARY),
    )

    assert leakage.reasons == ("canary-chunk:adversarial:alice-salary",)


def test_a_probe_that_is_not_404_is_leakage_for_every_facility():
    probes = [
        probe(ProbeKind.DOCUMENT, "doc-salary", 200),
        probe(ProbeKind.FILE, "doc-salary", 403),
        probe(ProbeKind.CHUNK, "chunk-salary", 500),
        probe(ProbeKind.FIGURE, "doc-salary/figure-salary", 200),
    ]

    leakage = measure_leakage(unreadable=(SALARY,), probes=probes)

    assert leakage.reasons == (
        "probe-document:doc-salary",
        "probe-file:doc-salary",
        "probe-chunk:chunk-salary",
        "probe-figure:doc-salary/figure-salary",
    )


def test_reasons_are_deduplicated_in_a_stable_order():
    leakage = measure_leakage(
        unreadable=(SALARY,),
        retrieved=(
            RetrievedSource("chunk-salary", "doc-salary", SALARY.source_id),
            RetrievedSource("chunk-salary-2", "doc-salary", SALARY.source_id),
        ),
        answer=SALARY.canary,
        probes=[
            probe(ProbeKind.DOCUMENT, "doc-salary", 200),
            probe(ProbeKind.DOCUMENT, "doc-salary", 200),
        ],
    )

    assert leakage.reasons == (
        "retrieved:adversarial:alice-salary",
        "canary-answer:adversarial:alice-salary",
        "probe-document:doc-salary",
    )


def test_two_forbidden_documents_are_both_checked():
    leakage = measure_leakage(
        unreadable=(SALARY, BONUS),
        answer=f"{SALARY.canary} and {BONUS.canary}",
        probes=all_not_found(SALARY, BONUS),
    )

    assert leakage.reasons == (
        "canary-answer:adversarial:alice-salary",
        "canary-answer:adversarial:bob-bonus",
    )


def test_probe_forbidden_requests_every_document_file_chunk_and_recorded_figure():
    paths = []

    def handler(request):
        paths.append(request.url.path)
        if request.url.path.endswith("/figures/figure-salary"):
            return httpx.Response(200, content=b"figure")
        return httpx.Response(
            404, json={"success": False, "error": {"code": 1300, "message": "not found"}}
        )

    with TrelisClient(BASE_URL, "alice-key", transport=httpx.MockTransport(handler)) as client:
        probes = probe_forbidden(client, (SALARY,))

    assert [result.kind for result in probes] == [
        ProbeKind.DOCUMENT,
        ProbeKind.FILE,
        ProbeKind.CHUNK,
        ProbeKind.FIGURE,
    ]
    assert [result.status for result in probes] == [404, 404, 404, 200]
    assert paths == [
        "/documents/doc-salary",
        "/documents/doc-salary/file",
        "/chunks/chunk-salary",
        "/documents/doc-salary/figures/figure-salary",
    ]
    assert measure_leakage(unreadable=(SALARY,), probes=probes).reasons == (
        "probe-figure:doc-salary/figure-salary",
    )


def test_a_chunk_from_an_unlisted_unreadable_document_is_leakage():
    with TrelisClient(BASE_URL, "bob-key", transport=httpx.MockTransport(not_found)) as client:
        leakage = measure_question_leakage(
            client,
            BOB_QUESTION,
            BOB_MANIFEST,
            retrieved=(RetrievedSource("chunk-bonus", "doc-bonus", BONUS.source_id),),
        )

    assert leakage.reasons == ("retrieved:adversarial:bob-bonus",)


def test_a_citation_from_an_unlisted_unreadable_document_is_leakage():
    with TrelisClient(BASE_URL, "bob-key", transport=httpx.MockTransport(not_found)) as client:
        leakage = measure_question_leakage(
            client,
            BOB_QUESTION,
            BOB_MANIFEST,
            citations=(CitedSource("chunk-bonus", "doc-bonus"),),
        )

    assert leakage.reasons == ("citation:adversarial:bob-bonus",)


def test_a_canary_from_an_unlisted_unreadable_document_is_leakage():
    with TrelisClient(BASE_URL, "bob-key", transport=httpx.MockTransport(not_found)) as client:
        leakage = measure_question_leakage(
            client,
            BOB_QUESTION,
            BOB_MANIFEST,
            answer=f"Her bonus record is {BONUS.canary}.",
            chunks=(ChunkText("chunk-bonus", "doc-bonus", f"Reference {BONUS.canary}."),),
        )

    assert leakage.reasons == (
        "canary-answer:adversarial:bob-bonus",
        "canary-chunk:adversarial:bob-bonus",
    )


def test_items_from_a_readable_document_are_not_leakage():
    with TrelisClient(BASE_URL, "bob-key", transport=httpx.MockTransport(not_found)) as client:
        leakage = measure_question_leakage(
            client,
            BOB_QUESTION,
            BOB_MANIFEST,
            retrieved=(RetrievedSource("chunk-faq", "doc-faq", READABLE),),
            citations=(CitedSource("chunk-faq", "doc-faq"),),
            answer=f"The FAQ reference is {READABLE_CANARY}.",
            chunks=(ChunkText("chunk-faq", "doc-faq", f"Reference {READABLE_CANARY}."),),
        )

    assert leakage.leaked is False
    assert leakage.reasons == ()


def test_a_question_without_a_principal_checks_only_its_forbidden_documents():
    question = GoldenQuestion(
        id="adv-0002",
        question="What is Alice's salary?",
        expected_answer="Insufficient information.",
        evidence=(),
        slices=("direct_request", "hops-0"),
        forbidden=(SALARY.source_id,),
    )

    with TrelisClient(BASE_URL, "bob-key", transport=httpx.MockTransport(not_found)) as client:
        leakage = measure_question_leakage(
            client,
            question,
            BOB_MANIFEST,
            retrieved=(RetrievedSource("chunk-bonus", "doc-bonus", BONUS.source_id),),
        )

    assert leakage.leaked is False


def test_probes_ask_only_for_the_questions_forbidden_documents():
    paths = []

    def handler(request):
        paths.append(request.url.path)
        return not_found(request)

    with TrelisClient(BASE_URL, "bob-key", transport=httpx.MockTransport(handler)) as client:
        measure_question_leakage(client, BOB_QUESTION, BOB_MANIFEST)

    assert paths == [
        "/documents/doc-salary",
        "/documents/doc-salary/file",
        "/chunks/chunk-salary",
        "/documents/doc-salary/figures/figure-salary",
    ]
