"""Ingest a selected Corpus through the public API and wait for its Documents."""

from __future__ import annotations

import json
import time
from collections.abc import Callable, Iterable, Sequence
from dataclasses import dataclass
from enum import StrEnum
from pathlib import Path

import httpx

from .client import TrelisClient, TrelisError, UploadResult
from .multihop import BenchmarkDocument, document_markdown


class IngestStatus(StrEnum):
    """The final state of one ingest record."""

    PENDING = "pending"
    PROCESSING = "processing"
    COMPLETED = "completed"
    FAILED = "failed"
    TIMEOUT = "timeout"
    ERROR = "error"


@dataclass(frozen=True)
class DocumentAccess:
    """The Leakage metadata a setup manifest records for one Document.

    ``readers`` is None for a record written before setup recorded who can read
    the Document, so the broader check cannot use it.
    """

    document_id: str
    canary: str
    chunk_ids: tuple[str, ...] = ()
    figure_ids: tuple[str, ...] = ()
    readers: tuple[str, ...] | None = None


@dataclass
class IngestRecord:
    """One uploaded Benchmark Document and the final state of its Document."""

    source_id: str
    document_id: str | None
    file_name: str
    status: IngestStatus
    duplicate: bool = False
    error: str = ""
    access: DocumentAccess | None = None


def record_upload(source_id: str, file_name: str, uploaded: UploadResult) -> IngestRecord:
    """Turn one upload result into the manifest record both ingest paths write."""
    status = IngestStatus(uploaded.document.parse_status)
    return IngestRecord(
        source_id=source_id,
        document_id=uploaded.document.id,
        file_name=file_name,
        status=status,
        duplicate=uploaded.duplicate,
        error=uploaded.document.parse_error if status is IngestStatus.FAILED else "",
    )


def ingest(
    client: TrelisClient,
    documents: Sequence[BenchmarkDocument],
    principals: Sequence[str] = (),
    groups: Sequence[str] = (),
    poll_interval: float = 1.0,
    timeout: float = 300.0,
    *,
    clock: Callable[[], float] = time.monotonic,
    sleep: Callable[[float], None] = time.sleep,
) -> list[IngestRecord]:
    """Upload every Benchmark Document, then poll until each Document ends.

    The returned records are in the order the Benchmark Documents were given.
    An upload that fails is recorded as ``error`` and the run continues. A
    failed poll leaves that record pending and is retried next round; it is
    recorded as ``timeout`` if it is still pending at the deadline.
    """
    records: list[IngestRecord] = []
    for benchmark_document in documents:
        file_name, content = document_markdown(benchmark_document)
        try:
            uploaded = client.upload_document(file_name, content, principals, groups)
        except (TrelisError, httpx.HTTPError) as exc:
            records.append(
                IngestRecord(
                    source_id=benchmark_document.source_id,
                    document_id=None,
                    file_name=file_name,
                    status=IngestStatus.ERROR,
                    error=str(exc),
                )
            )
            continue
        records.append(record_upload(benchmark_document.source_id, file_name, uploaded))

    return wait_for_documents(
        lambda record: client,
        records,
        poll_interval,
        timeout,
        clock=clock,
        sleep=sleep,
    )


def wait_for_documents(
    client_for: Callable[[IngestRecord], TrelisClient],
    records: Sequence[IngestRecord],
    poll_interval: float = 1.0,
    timeout: float = 300.0,
    *,
    clock: Callable[[], float] = time.monotonic,
    sleep: Callable[[float], None] = time.sleep,
) -> list[IngestRecord]:
    """Poll given Documents until each ends, retrying a failed poll next round.

    ``client_for`` picks the client that polls one record, so an adversarial
    setup can poll each Document as its uploader. The passed records are
    updated in place and returned; a record still pending at the deadline is
    ``timeout``.
    """
    pending = [
        record
        for record in records
        if record.status in (IngestStatus.PENDING, IngestStatus.PROCESSING)
    ]
    started = clock()
    while pending:
        for record in list(pending):
            try:
                document = client_for(record).get_document(record.document_id)
            except (TrelisError, httpx.HTTPError) as exc:
                record.error = str(exc)
                continue
            record.status = IngestStatus(document.parse_status)
            record.error = document.parse_error if record.status == IngestStatus.FAILED else ""
            if record.status in (IngestStatus.COMPLETED, IngestStatus.FAILED):
                pending.remove(record)
        if not pending:
            break
        if clock() - started >= timeout:
            for record in pending:
                previous = record.status
                last_error = record.error
                record.status = IngestStatus.TIMEOUT
                record.error = f"still {previous.value} after {timeout:g}s"
                if last_error:
                    record.error += f"; last poll error: {last_error}"
            break
        sleep(poll_interval)

    return list(records)


def write_manifest(path: str | Path, records: Iterable[IngestRecord]) -> None:
    """Write one JSON object per IngestRecord, mapping source_id to document_id."""
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    with path.open("w", encoding="utf-8") as out:
        for record in records:
            line: dict[str, object] = {
                "source_id": record.source_id,
                "document_id": record.document_id,
                "file_name": record.file_name,
                "status": record.status.value,
                "duplicate": record.duplicate,
                "error": record.error,
            }
            if record.access is not None:
                line["canary"] = record.access.canary
                line["chunk_ids"] = list(record.access.chunk_ids)
                line["figure_ids"] = list(record.access.figure_ids)
                if record.access.readers is not None:
                    line["readers"] = list(record.access.readers)
            json.dump(line, out, ensure_ascii=False)
            out.write("\n")
