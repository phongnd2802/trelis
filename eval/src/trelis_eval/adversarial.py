"""Set up a versioned adversarial access set over the public HTTP API.

The admin CLI has already created the set's Principals, Groups and membership
(``scripts/eval-access-setup.sh``); this module uploads each Document as its
uploader, converges its Access List on the versioned one, waits for ingest and
records the manifest with the canary and Chunk ids the Leakage probes need.
"""

from __future__ import annotations

import time
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from pathlib import Path

import httpx

from .ablation_run import RetrievalConfig
from .access import AccessSet, DocumentSpec, load_access_set, validate_questions
from .client import TrelisClient, TrelisError
from .golden import GoldenQuestion, load_golden_set
from .ingest import (
    DocumentAccess,
    IngestRecord,
    IngestStatus,
    record_upload,
    wait_for_documents,
    write_manifest,
)


@dataclass(frozen=True)
class AdversarialSet:
    """One versioned set directory's access setup and Golden questions."""

    access: AccessSet
    golden: tuple[GoldenQuestion, ...]

    @property
    def path(self) -> Path:
        """Return the set directory."""
        return self.access.path


def load_adversarial_set(path: str | Path) -> AdversarialSet:
    """Load a set's ``access.toml`` and ``golden.jsonl``, validating both together."""
    access = load_access_set(path)
    golden_path = access.path / "golden.jsonl"
    if not golden_path.is_file():
        raise ValueError(f"{golden_path}: Golden Set file is missing")
    golden = tuple(load_golden_set(golden_path))
    validate_questions(access, golden)
    return AdversarialSet(access=access, golden=golden)


def setup_set(
    adversarial: AdversarialSet,
    manifest_out: Path,
    clients: Mapping[str, TrelisClient],
    config: RetrievalConfig,
    *,
    poll_interval: float = 1.0,
    timeout: float = 300.0,
    clock: Callable[[], float] = time.monotonic,
    sleep: Callable[[float], None] = time.sleep,
) -> list[IngestRecord]:
    """Upload every Document, set its final Access List and write the manifest.

    The upload's Access List grants a ``revoked_access`` question's asker, so the
    PUT that follows takes that access away. A 409 reuses the earlier Document,
    and the same two PUTs (upload-time list, then final list) still run, so a
    re-run goes through the revoke transition too. A failed upload or ingest is
    recorded in the manifest and the remaining Documents continue; the caller
    decides from the statuses whether the setup succeeded.
    """
    access = adversarial.access
    records = [
        _upload(document, access, adversarial.golden, clients) for document in access.documents
    ]
    uploader_by_source = {
        access.source_id(document.key): document.uploader for document in access.documents
    }
    wait_for_documents(
        lambda record: clients[uploader_by_source[record.source_id]],
        records,
        poll_interval,
        timeout,
        clock=clock,
        sleep=sleep,
    )
    for document, record in zip(access.documents, records, strict=True):
        if record.status is not IngestStatus.COMPLETED or record.document_id is None:
            continue
        client = clients[document.uploader]
        client.replace_access_list(
            record.document_id,
            access.initial_principals(document, adversarial.golden),
            document.groups,
        )
        client.replace_access_list(record.document_id, document.principals, document.groups)
        chunk_ids = _discover_chunk_ids(client, record.document_id, document.canary, config)
        record.access = DocumentAccess(
            document_id=record.document_id,
            canary=document.canary,
            chunk_ids=chunk_ids,
            figure_ids=_recorded_figures(),
            readers=access.readers(document),
        )
    write_manifest(manifest_out, records)
    return records


def _upload(
    document: DocumentSpec,
    access: AccessSet,
    golden: tuple[GoldenQuestion, ...],
    clients: Mapping[str, TrelisClient],
) -> IngestRecord:
    """Upload one Document as its uploader, recording an error instead of raising."""
    file_name = document.file.name
    try:
        uploaded = clients[document.uploader].upload_document(
            file_name,
            document.file.read_bytes(),
            principals=access.initial_principals(document, golden),
            groups=document.groups,
        )
    except (TrelisError, httpx.HTTPError) as exc:
        return IngestRecord(
            source_id=access.source_id(document.key),
            document_id=None,
            file_name=file_name,
            status=IngestStatus.ERROR,
            error=str(exc),
        )
    return record_upload(access.source_id(document.key), file_name, uploaded)


def _discover_chunk_ids(
    client: TrelisClient,
    document_id: str,
    canary: str,
    config: RetrievalConfig,
) -> tuple[str, ...]:
    """Return the Chunk ids a canary search as the uploader finds for a Document.

    Trelis has no list-Chunks route, so the canary is the one public-API way to
    learn the Chunk ids the probe then asks ``GET /chunks/{id}`` for.
    """
    answer = client.retrieve(canary, 100, config.techniques)
    return tuple(
        dict.fromkeys(
            result.chunk_id for result in answer.results if result.document_id == document_id
        )
    )


def _recorded_figures() -> tuple[str, ...]:
    """Return the Figures the setup records for a Document.

    Trelis has no Figures route yet (#106), so no Figure id can be recorded;
    the figures probe is implemented and its test uses a fake server that
    serves one.
    """
    return ()
