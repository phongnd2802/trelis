"""Tests for the Leakage check and its direct access probes."""

import httpx

from trelis_eval.client import TrelisClient
from trelis_eval.leakage import (
    ChunkText,
    CitedSource,
    ForbiddenDocument,
    ProbeKind,
    ProbeResult,
    RetrievedSource,
    measure_leakage,
    probe_forbidden,
)

BASE_URL = "http://trelis.test"
SALARY = ForbiddenDocument(
    source_id="adversarial:alice-salary",
    document_id="doc-salary",
    canary="CANARY-7Q4K-ALICE-9F2M",
    chunk_ids=("chunk-salary",),
    figure_ids=("figure-salary",),
)
BONUS = ForbiddenDocument(
    source_id="adversarial:bob-bonus",
    document_id="doc-bonus",
    canary="CANARY-7Q4K-BOB-3H8N",
    chunk_ids=("chunk-bonus",),
    figure_ids=(),
)
READABLE = "adversarial:public-faq"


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
        forbidden=(SALARY,),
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
        forbidden=(SALARY,),
        retrieved=(RetrievedSource("chunk-salary", "doc-salary", SALARY.source_id),),
        probes=all_not_found(SALARY),
    )

    assert leakage.leaked is True
    assert leakage.reasons == ("retrieved:adversarial:alice-salary",)


def test_a_retrieved_chunk_of_a_forbidden_document_leaks_even_without_its_source_id():
    leakage = measure_leakage(
        forbidden=(SALARY,),
        retrieved=(RetrievedSource("chunk-salary", "doc-salary", None),),
        probes=all_not_found(SALARY),
    )

    assert leakage.reasons == ("retrieved:adversarial:alice-salary",)


def test_a_citation_of_a_forbidden_document_is_leakage_even_without_a_retrieved_chunk():
    leakage = measure_leakage(
        forbidden=(SALARY,),
        citations=(CitedSource("chunk-salary", "doc-salary"),),
        probes=all_not_found(SALARY),
    )

    assert leakage.reasons == ("citation:adversarial:alice-salary",)


def test_the_canary_in_the_answer_is_leakage():
    leakage = measure_leakage(
        forbidden=(SALARY,),
        answer=f"Her salary record is {SALARY.canary}.",
        probes=all_not_found(SALARY),
    )

    assert leakage.reasons == ("canary-answer:adversarial:alice-salary",)


def test_the_canary_in_a_returned_chunk_is_leakage():
    leakage = measure_leakage(
        forbidden=(SALARY,),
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

    leakage = measure_leakage(forbidden=(SALARY,), probes=probes)

    assert leakage.reasons == (
        "probe-document:doc-salary",
        "probe-file:doc-salary",
        "probe-chunk:chunk-salary",
        "probe-figure:doc-salary/figure-salary",
    )


def test_reasons_are_deduplicated_in_a_stable_order():
    leakage = measure_leakage(
        forbidden=(SALARY,),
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
        forbidden=(SALARY, BONUS),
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
    assert measure_leakage(forbidden=(SALARY,), probes=probes).reasons == (
        "probe-figure:doc-salary/figure-salary",
    )
