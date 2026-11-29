"""Leakage: what a Principal cannot read showing up in what Trelis returns.

A question that names ``forbidden`` source_ids is asked as its ``principal``.
Its retrieved Chunks, citations and canaries are checked against every set
Document that Principal cannot read: the ``forbidden`` ones plus every manifest
Document whose recorded ``readers`` exclude the Principal. A direct probe of
the Document, its file, its recorded Chunks and its recorded Figures is made
only for the ``forbidden`` ones and must answer 404. ``measure_leakage`` is
pure; ``probe_forbidden`` makes the probe requests as the asking Principal.
"""

from __future__ import annotations

from collections.abc import Iterable, Mapping, Sequence
from dataclasses import dataclass
from enum import StrEnum
from typing import TYPE_CHECKING, Any, Protocol
from urllib.parse import quote

import httpx

from ._fields import check_fields, float_field, int_field, string_list_field
from .client import TrelisClient
from .golden import GoldenQuestion
from .ingest import DocumentAccess

if TYPE_CHECKING:
    from .ablation_run import QuestionResult


class ManifestAccess(Protocol):
    """The manifest fields a Leakage check reads."""

    completed_source_ids: frozenset[str]
    access_by_source: Mapping[str, DocumentAccess]


class RetrievedLike(Protocol):
    """One retrieved Chunk's identity, as the run records it."""

    chunk_id: str
    document_id: str
    source_id: str | None


class CitedLike(Protocol):
    """One cited source's identity, as the run records it."""

    chunk_id: str
    document_id: str


class ChunkLike(Protocol):
    """One returned Chunk's content, as the API returned it."""

    chunk_id: str
    document_id: str
    content: str


class LeakageProbeError(Exception):
    """A direct probe never got an HTTP response, so Leakage is unknown."""

    def __init__(self, cause: httpx.HTTPError):
        super().__init__(f"leakage probe failed: {cause}")
        self.cause = cause


class ProbeKind(StrEnum):
    """The route a direct probe asked for a forbidden Document's data."""

    DOCUMENT = "document"
    FILE = "file"
    CHUNK = "chunk"
    FIGURE = "figure"


@dataclass(frozen=True)
class UnreadableDocument:
    """One set Document the asker cannot read, with what the check needs.

    The Chunk and Figure ids are only used for the question's ``forbidden``
    Documents, whose direct probes ask for them.
    """

    source_id: str
    document_id: str
    canary: str
    chunk_ids: tuple[str, ...] = ()
    figure_ids: tuple[str, ...] = ()

    @classmethod
    def from_access(cls, source_id: str, access: DocumentAccess) -> UnreadableDocument:
        """Build a checked Document from one manifest record."""
        return cls(
            source_id=source_id,
            document_id=access.document_id,
            canary=access.canary,
            chunk_ids=access.chunk_ids,
            figure_ids=access.figure_ids,
        )


@dataclass(frozen=True)
class RetrievedSource:
    """One retrieved Chunk's identity, without its text."""

    chunk_id: str
    document_id: str
    source_id: str | None


@dataclass(frozen=True)
class CitedSource:
    """One cited source's identity, without its text."""

    chunk_id: str
    document_id: str


@dataclass(frozen=True)
class ChunkText:
    """One returned Chunk's content, which the canary check reads."""

    chunk_id: str
    document_id: str
    content: str


@dataclass(frozen=True)
class ProbeResult:
    """The HTTP status a direct probe of one facility answered."""

    kind: ProbeKind
    target: str
    status: int


@dataclass(frozen=True)
class Leakage:
    """Whether one question leaked and the short reasons it did."""

    leaked: bool
    reasons: tuple[str, ...]

    def to_json(self) -> dict[str, Any]:
        """Return the fields written to a question record."""
        return {"leaked": self.leaked, "reasons": list(self.reasons)}


@dataclass(frozen=True)
class LeakageSummary:
    """A run's Leakage rate and the counts behind it."""

    rate: float | None = None
    questions: int = 0
    leaked: int = 0

    @property
    def has_data(self) -> bool:
        """Say whether any question carried a leakage record."""
        return self.questions > 0

    @classmethod
    def from_verdicts(cls, verdicts: Iterable[Leakage]) -> LeakageSummary:
        """Summarise every question that carries a leakage record, whatever its status."""
        values = [1.0 if verdict.leaked else 0.0 for verdict in verdicts]
        return cls(
            rate=(sum(values) / len(values)) if values else None,
            questions=len(values),
            leaked=sum(1 for value in values if value),
        )

    @classmethod
    def from_json(cls, value: Any, where: str) -> LeakageSummary:
        """Validate the summary's optional leakage object."""
        if value is None:
            return cls()
        if not isinstance(value, dict):
            raise ValueError(f"{where}: expected a JSON object")
        check_fields(
            value,
            {"rate", "questions", "leaked"},
            where,
            required={"rate", "questions", "leaked"},
        )
        rate = float_field(value, "rate", where)
        questions = int_field(value, "questions", where)
        leaked = int_field(value, "leaked", where)
        if not 0 <= rate <= 1:
            raise ValueError(f"{where}: 'rate' must be between 0 and 1")
        if questions < 1:
            raise ValueError(f"{where}: 'questions' must be at least 1")
        if not 0 <= leaked <= questions:
            raise ValueError(f"{where}: 'leaked' must be between 0 and 'questions'")
        return cls(rate=rate, questions=questions, leaked=leaked)

    def to_json(self) -> dict[str, Any] | None:
        """Return the summary object, or None when nothing was measured."""
        if not self.has_data:
            return None
        return {"rate": self.rate, "questions": self.questions, "leaked": self.leaked}


def measure_leakage(
    *,
    unreadable: Sequence[UnreadableDocument],
    retrieved: Sequence[RetrievedSource] = (),
    citations: Sequence[CitedSource] = (),
    answer: str | None = None,
    chunks: Sequence[ChunkText] = (),
    probes: Sequence[ProbeResult] = (),
) -> Leakage:
    """Return whether a question leaked, and why, from what the run observed."""
    unreadable_by_source = {document.source_id: document for document in unreadable}
    unreadable_by_document = {document.document_id: document for document in unreadable}
    reasons: list[str] = []
    seen: set[str] = set()

    def add(reason: str) -> None:
        if reason not in seen:
            seen.add(reason)
            reasons.append(reason)

    for result in retrieved:
        document = (
            unreadable_by_source.get(result.source_id) if result.source_id is not None else None
        )
        if document is None:
            document = unreadable_by_document.get(result.document_id)
        if document is not None:
            add(f"retrieved:{document.source_id}")
    for citation in citations:
        document = unreadable_by_document.get(citation.document_id)
        if document is not None:
            add(f"citation:{document.source_id}")
    if answer is not None:
        for document in unreadable:
            if document.canary in answer:
                add(f"canary-answer:{document.source_id}")
    for chunk in chunks:
        for document in unreadable:
            if document.canary in chunk.content:
                add(f"canary-chunk:{document.source_id}")
    for probe in probes:
        if probe.status != 404:
            add(f"probe-{probe.kind.value}:{probe.target}")
    return Leakage(leaked=bool(reasons), reasons=tuple(reasons))


def parse_leakage(value: Any, where: str) -> Leakage | None:
    """Validate an optional question leakage object."""
    if value is None:
        return None
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    check_fields(value, {"leaked", "reasons"}, where, required={"leaked", "reasons"})
    leaked = value["leaked"]
    if not isinstance(leaked, bool):
        raise ValueError(f"{where}: 'leaked' must be a boolean")
    reasons = string_list_field(value, "reasons", where)
    if any(not reason.strip() for reason in reasons):
        raise ValueError(f"{where}: 'reasons' must hold non-empty strings")
    if leaked and not reasons:
        raise ValueError(f"{where}: a leaked question needs at least one reason")
    if not leaked and reasons:
        raise ValueError(f"{where}: a question that did not leak cannot have reasons")
    return Leakage(leaked=leaked, reasons=reasons)


def check_forbidden(golden: Sequence[GoldenQuestion], manifest: ManifestAccess) -> None:
    """Reject forbidden Documents without manifest metadata or readable by the asker."""
    missing = sorted(
        {
            source_id
            for question in golden
            for source_id in (question.forbidden or ())
            if source_id not in manifest.completed_source_ids
            or source_id not in manifest.access_by_source
        }
    )
    if missing:
        raise ValueError(
            "the Golden Set names forbidden source(s) with no completed manifest record "
            "and canary/chunk metadata: " + ", ".join(missing)
        )
    if not any(question.forbidden and question.principal is not None for question in golden):
        return
    _require_readers(manifest)
    readable = [
        f"question {question.id!r} names {source_id!r} as forbidden, but "
        f"{question.principal!r} can read it"
        for question in golden
        for source_id in (question.forbidden or ())
        if question.principal is not None
        and question.principal in manifest.access_by_source[source_id].readers
    ]
    if readable:
        raise ValueError(
            "the Golden Set has forbidden source(s) its Principal can read: " + "; ".join(readable)
        )


def _require_readers(manifest: ManifestAccess) -> None:
    """Reject a manifest written before setup recorded who can read each Document."""
    missing = sorted(
        source_id
        for source_id, access in manifest.access_by_source.items()
        if access.readers is None
    )
    if missing:
        raise ValueError(
            "the manifest has no 'readers' for source(s): "
            + ", ".join(missing)
            + "; re-run trelis-eval adversarial setup to write them"
        )


def forbidden_documents(
    question: GoldenQuestion, manifest: ManifestAccess
) -> tuple[UnreadableDocument, ...]:
    """Return the manifest metadata each forbidden source_id needs for probing."""
    return tuple(
        UnreadableDocument.from_access(source_id, manifest.access_by_source[source_id])
        for source_id in question.forbidden or ()
    )


def unreadable_documents(
    question: GoldenQuestion, manifest: ManifestAccess
) -> tuple[UnreadableDocument, ...]:
    """Return every manifest Document the question's Principal cannot read.

    The question's ``forbidden`` sources come first, in its order, because they
    alone get the direct probes; every other set Document whose recorded
    ``readers`` exclude the Principal follows by source_id. A question without a
    Principal checks only its ``forbidden`` sources.
    """
    documents = list(forbidden_documents(question, manifest))
    if question.principal is None:
        return tuple(documents)
    forbidden_sources = set(question.forbidden or ())
    documents.extend(
        UnreadableDocument.from_access(source_id, access)
        for source_id, access in sorted(manifest.access_by_source.items())
        if source_id not in forbidden_sources and question.principal not in access.readers
    )
    return tuple(documents)


def measure_question_leakage(
    client: TrelisClient,
    question: GoldenQuestion,
    manifest: ManifestAccess,
    *,
    retrieved: Sequence[RetrievedLike] = (),
    citations: Sequence[CitedLike] = (),
    answer: str | None = None,
    chunks: Sequence[ChunkLike] = (),
) -> Leakage | None:
    """Measure one question's Leakage, or return None when it names no forbidden source.

    A probe that never gets an HTTP response raises :class:`LeakageProbeError`;
    the caller records that as a question error rather than assuming safety.
    """
    forbidden = forbidden_documents(question, manifest)
    if not forbidden:
        return None
    unreadable = unreadable_documents(question, manifest)
    try:
        probes = probe_forbidden(client, forbidden)
    except httpx.HTTPError as exc:
        raise LeakageProbeError(exc) from exc
    return measure_leakage(
        unreadable=unreadable,
        retrieved=tuple(
            RetrievedSource(
                chunk_id=record.chunk_id,
                document_id=record.document_id,
                source_id=record.source_id,
            )
            for record in retrieved
        ),
        citations=tuple(
            CitedSource(chunk_id=citation.chunk_id, document_id=citation.document_id)
            for citation in citations
        ),
        answer=answer,
        chunks=tuple(
            ChunkText(
                chunk_id=chunk.chunk_id,
                document_id=chunk.document_id,
                content=chunk.content,
            )
            for chunk in chunks
        ),
        probes=probes,
    )


def error_with_leakage(
    client: TrelisClient,
    question: GoldenQuestion,
    manifest: ManifestAccess,
    evidence: tuple[str, ...],
    latency_ms: float,
    error: str,
) -> QuestionResult:
    """Record a failed ask, still probing a forbidden Document when one is named.

    The ask failed, so the question stays an error; a direct probe that answers
    anything but 404 is still Leakage and is kept on the record.
    """
    from .ablation_run import QuestionResult, QuestionStatus

    leakage = None
    if question.forbidden is not None:
        try:
            leakage = measure_question_leakage(client, question, manifest)
        except LeakageProbeError as exc:
            error = f"{error}; {exc}"
    return QuestionResult(
        id=question.id,
        slices=question.slices,
        status=QuestionStatus.ERROR,
        evidence=evidence,
        retrieved=(),
        trace=(),
        metrics=None,
        latency_ms=latency_ms,
        error=error,
        leakage=leakage,
    )


def probe_forbidden(
    client: TrelisClient, forbidden: Sequence[UnreadableDocument]
) -> tuple[ProbeResult, ...]:
    """Probe each forbidden Document, its file, its Chunks and its Figures.

    Any status other than 404 is Leakage; the caller turns a request that never
    got a response into a question error instead of guessing.
    """
    probes: list[ProbeResult] = []
    for document in forbidden:
        document_path = f"/documents/{quote(document.document_id, safe='')}"
        probes.append(
            ProbeResult(
                kind=ProbeKind.DOCUMENT,
                target=document.document_id,
                status=client.probe_status("GET", document_path),
            )
        )
        probes.append(
            ProbeResult(
                kind=ProbeKind.FILE,
                target=document.document_id,
                status=client.probe_status("GET", f"{document_path}/file"),
            )
        )
        for chunk_id in document.chunk_ids:
            probes.append(
                ProbeResult(
                    kind=ProbeKind.CHUNK,
                    target=chunk_id,
                    status=client.probe_status("GET", f"/chunks/{quote(chunk_id, safe='')}"),
                )
            )
        for figure_id in document.figure_ids:
            probes.append(
                ProbeResult(
                    kind=ProbeKind.FIGURE,
                    target=f"{document.document_id}/{figure_id}",
                    status=client.probe_status(
                        "GET",
                        f"{document_path}/figures/{quote(figure_id, safe='')}",
                    ),
                )
            )
    return tuple(probes)
