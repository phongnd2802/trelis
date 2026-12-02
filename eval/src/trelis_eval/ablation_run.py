"""Run one Ablation Run and read/write its versioned JSONL.

A retrieval Ablation Run scores one Retrieval Config against a Golden Set
through ``POST /retrieve``; an answer Ablation Run asks ``POST /answer`` with
debug, computes the same retrieval metrics from its retrieved Chunks and runs
each Grader over the answer. Relevance is at Document level;
``eval/docs/metrics.md`` holds the formulas and the schema.
"""

from __future__ import annotations

import hashlib
import json
import time
from collections.abc import Callable, Mapping, Sequence
from concurrent.futures import FIRST_COMPLETED, Future, ThreadPoolExecutor, wait
from dataclasses import dataclass, field
from datetime import UTC, datetime
from enum import StrEnum
from importlib.metadata import version
from pathlib import Path
from typing import Any

import httpx

from ._fields import (
    check_fields,
    float_field,
    float_map_field,
    int_field,
    optional_float_field,
    optional_int_field,
    optional_string_field,
    string_field,
    string_list_field,
)
from .access import principal_key_env
from .client import (
    TRACE_STEP_TOOL_CALL,
    Citation,
    ParentExpansion,
    QueryEvidence,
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
from .golden import GoldenQuestion
from .graders import Grade, Grader, GradeStatus, GradingInput, validate_grader_names
from .ingest import DocumentAccess
from .judge_specs import FINGERPRINT_RE
from .leakage import (
    Leakage,
    LeakageProbeError,
    LeakageSummary,
    check_forbidden,
    error_with_leakage,
    measure_question_leakage,
    parse_leakage,
)
from .metrics import (
    mean,
    ndcg_at_k,
    nearest_rank_percentile,
    recall_all,
    recall_at_k,
    reciprocal_rank,
)

SCHEMA_VERSION = 5
SERVER_SCHEMAS = (3, 4, 5)
"""The schemas whose header records the server identity."""
GRADER_FINGERPRINTS_SINCE = 4
"""The first schema whose answer header records grader_fingerprints."""
REGRADED_ANSWER_SINCE = 4
"""The first schema that may carry a regraded answer with a null server."""

RESPONSE_MODEL_ROLES = {
    "generate": "chat",
    "agent_step": "chat",
    "rewrite_query": "chat",
    "decompose_query": "chat",
    "generate_hypothetical": "chat",
    "compact_history": "chat",
}
"""The role each chat-calling trace step's response model belongs to.

A step outside the table that names a response model goes under ``other``.
"""

MAX_CONCURRENCY = 32
"""The most questions one Ablation Run keeps in flight at once."""
HARNESS_VERSION = version("trelis-eval")

RECALL_5 = "recall@5"
RECALL_10 = "recall@10"
MRR = "mrr"
NDCG_10 = "ndcg@10"
RECALL_ALL = "recall@all"
METRIC_NAMES = (RECALL_5, RECALL_10, MRR, NDCG_10)
"""The ranked retrieval metrics a pipeline run computes."""
AGENT_METRIC_NAMES = (RECALL_ALL,)
"""The one retrieval metric an agent run computes: Recall over every source."""


class QuestionStatus(StrEnum):
    """The outcome of asking one Golden question under one Retrieval Config."""

    SCORED = "scored"
    SKIPPED = "skipped"
    ERROR = "error"


class RunKind(StrEnum):
    """Whether a run called POST /retrieve or POST /answer."""

    RETRIEVAL = "retrieval"
    ANSWER = "answer"


class ModelMode(StrEnum):
    """Where an Ablation Run's model answers came from.

    ``live`` means Trelis called the providers directly; ``passthrough``,
    ``record`` and ``replay`` are the record/replay proxy's modes. ``unknown``
    is a results file written before the run recorded a mode.
    """

    LIVE = "live"
    PASSTHROUGH = "passthrough"
    RECORD = "record"
    REPLAY = "replay"
    UNKNOWN = "unknown"


class AblationAborted(RuntimeError):
    """A run stopped because Trelis rejected the Retrieval Config or its
    questions kept failing.

    ``status`` is the HTTP status that rejected the config, or None when the
    abort came from repeated question errors.
    """

    def __init__(self, status: int | None, message: str):
        self.status = status
        self.message = message
        super().__init__(message)


class TokenizerRefusal(AblationAborted):
    """A run refused to start because the server estimates Chunk sizes."""

    def __init__(self, message: str):
        super().__init__(None, message)


class AnswerMode(StrEnum):
    """How a run produced its answers: the Pipeline Answer or the Agent Answer."""

    PIPELINE = "pipeline"
    AGENT = "agent"


def _split_mode_prefix(value: str) -> tuple[AnswerMode, str]:
    """Split an optional ``agent:`` prefix, rejecting any other prefix."""
    prefix, separator, rest = value.partition(":")
    if not separator:
        return AnswerMode.PIPELINE, value
    if prefix != AnswerMode.AGENT.value:
        raise ValueError(f"unknown mode prefix {prefix!r}; only 'agent:' is supported")
    return AnswerMode.AGENT, rest


def _config_name(mode: AnswerMode, techniques: Sequence[str]) -> str:
    """Join techniques into a canonical config name, prefixed for an agent."""
    name = "+".join(techniques)
    return f"{AnswerMode.AGENT.value}:{name}" if mode is AnswerMode.AGENT else name


@dataclass(frozen=True)
class RetrievalConfig:
    """A named combination of Retrieval Techniques switched on together."""

    name: str
    techniques: tuple[str, ...]
    mode: AnswerMode = AnswerMode.PIPELINE

    @property
    def file_stem(self) -> str:
        """Return the results file name stem, which never contains ``:``."""
        return self.name.replace(":", "-")


def parse_retrieval_config(value: str) -> RetrievalConfig:
    """Parse ``techniques joined with '+'``, optionally prefixed ``agent:``.

    A bare config is a Pipeline Answer config as before. The ``agent:`` prefix
    selects an Agent Answer, and the part after it is parsed the same way.
    """
    try:
        mode, techniques_text = _split_mode_prefix(value)
    except ValueError as exc:
        raise ValueError(f"invalid retrieval config {value!r}: {exc}") from None
    parts = tuple(part.strip() for part in techniques_text.split("+"))
    if not techniques_text.strip() or any(not part for part in parts):
        raise ValueError(
            f"invalid retrieval config {value!r}: name techniques joined with '+' "
            "(for example 'dense', 'bm25+dense' or 'agent:bm25+dense')"
        )
    if len(set(parts)) != len(parts):
        raise ValueError(f"invalid retrieval config {value!r}: a technique is listed twice")
    techniques = tuple(sorted(parts))
    return RetrievalConfig(name=_config_name(mode, techniques), techniques=techniques, mode=mode)


@dataclass(frozen=True)
class Manifest:
    """The completed Documents of an ingest manifest, both ways round."""

    source_by_document: dict[str, str]
    completed_source_ids: frozenset[str]
    access_by_source: dict[str, DocumentAccess] = field(default_factory=dict)


def load_manifest(path: str | Path) -> Manifest:
    """Load the JSONL written by ``write_manifest``, keeping completed records."""
    path = Path(path)
    source_by_document: dict[str, str] = {}
    completed_source_ids: set[str] = set()
    access_by_source: dict[str, DocumentAccess] = {}
    document_by_source: dict[str, str] = {}

    for line_number, raw_line in enumerate(path.read_text(encoding="utf-8").splitlines(), start=1):
        where = f"{path}:{line_number}"
        if not raw_line.strip():
            raise ValueError(f"{where}: blank line (one JSON object per line)")
        try:
            value = json.loads(raw_line)
        except json.JSONDecodeError as exc:
            raise ValueError(f"{where}: invalid JSON: {exc.msg}") from exc
        if not isinstance(value, dict):
            raise ValueError(f"{where}: expected a JSON object")

        source_id = value.get("source_id")
        if not isinstance(source_id, str) or not source_id.strip():
            raise ValueError(f"{where}: field 'source_id' must be a non-empty string")
        document_id = value.get("document_id")
        if document_id is not None and not isinstance(document_id, str):
            raise ValueError(f"{where}: field 'document_id' must be a string or null")
        status = value.get("status")
        if not isinstance(status, str) or not status.strip():
            raise ValueError(f"{where}: field 'status' must be a non-empty string")
        if status != "completed":
            continue
        if not isinstance(document_id, str) or not document_id.strip():
            raise ValueError(f"{where}: completed record needs a non-empty 'document_id'")

        earlier = source_by_document.get(document_id)
        if earlier is not None and earlier != source_id:
            raise ValueError(
                f"{where}: document_id {document_id!r} maps to both {earlier!r} and {source_id!r}"
            )
        earlier_document = document_by_source.get(source_id)
        if earlier_document is not None and earlier_document != document_id:
            raise ValueError(
                f"{where}: source_id {source_id!r} maps to both {earlier_document!r} and "
                f"{document_id!r}"
            )
        source_by_document[document_id] = source_id
        document_by_source[source_id] = document_id
        completed_source_ids.add(source_id)
        access = _parse_document_access(value, where, document_id)
        if access is not None:
            access_by_source[source_id] = access

    return Manifest(
        source_by_document=source_by_document,
        completed_source_ids=frozenset(completed_source_ids),
        access_by_source=access_by_source,
    )


def _parse_document_access(
    value: dict[str, Any], where: str, document_id: str
) -> DocumentAccess | None:
    """Read the optional Leakage metadata a setup manifest records for a Document."""
    if "canary" not in value:
        if "chunk_ids" in value or "figure_ids" in value or "readers" in value:
            raise ValueError(f"{where}: 'chunk_ids', 'figure_ids' and 'readers' need a 'canary'")
        return None
    canary = value.get("canary")
    if not isinstance(canary, str) or not canary.strip():
        raise ValueError(f"{where}: 'canary' must be a non-empty string")
    chunk_ids = string_list_field(value, "chunk_ids", where) if "chunk_ids" in value else ()
    figure_ids = string_list_field(value, "figure_ids", where) if "figure_ids" in value else ()
    readers = tuple(string_list_field(value, "readers", where)) if "readers" in value else None
    return DocumentAccess(
        document_id=document_id,
        canary=canary,
        chunk_ids=chunk_ids,
        figure_ids=figure_ids,
        readers=readers,
    )


@dataclass(frozen=True)
class RetrievedRecord:
    """One retrieved Chunk in a results file, with the Document it maps to."""

    chunk_id: str
    document_id: str
    source_id: str | None
    score: float
    scores: dict[str, float]


@dataclass(frozen=True)
class QuestionMetrics:
    """The retrieval metrics of one scored Golden question.

    A pipeline question fills the four ranked metrics. An agent question fills
    only ``recall_all``: its sources are not a ranked list, so a rank cutoff
    and reciprocal rank would measure nothing.
    """

    recall_at_5: float | None = None
    recall_at_10: float | None = None
    mrr: float | None = None
    ndcg_at_10: float | None = None
    recall_all: float | None = None

    def to_json(self) -> dict[str, float]:
        """Return the metric names and values written to JSONL."""
        values = {
            RECALL_5: self.recall_at_5,
            RECALL_10: self.recall_at_10,
            MRR: self.mrr,
            NDCG_10: self.ndcg_at_10,
            RECALL_ALL: self.recall_all,
        }
        return {name: value for name, value in values.items() if value is not None}


@dataclass(frozen=True)
class QuestionResult:
    """The outcome of asking one Golden question under one Retrieval Config.

    An answer run also fills ``answer``, ``citations``, ``finish_reason``,
    ``usage`` and ``grades``; a retrieval run leaves them at their defaults.
    """

    id: str
    slices: tuple[str, ...]
    status: QuestionStatus
    evidence: tuple[str, ...]
    retrieved: tuple[RetrievedRecord, ...]
    trace: tuple[TraceStep, ...]
    metrics: QuestionMetrics | None
    latency_ms: float
    error: str | None = None
    answer: str | None = None
    citations: tuple[Citation, ...] = ()
    finish_reason: str | None = None
    usage: Usage | None = None
    grades: dict[str, Grade] = field(default_factory=dict)
    # Present only when the Golden question names forbidden source_ids, so an
    # ordinary question record and render stay exactly as before.
    leakage: Leakage | None = None


@dataclass(frozen=True)
class GradeSummary:
    """One Grader's mean over its ok grades and its three countable outcomes."""

    mean: float | None
    ok: int
    grader_error: int
    not_applicable: int = 0

    @classmethod
    def from_questions(cls, name: str, questions: Sequence[QuestionResult]) -> GradeSummary:
        """Average one Grader's ok scores over scored questions and count the outcomes."""
        outcomes = grade_outcomes(questions, name)
        return cls(
            mean=mean(outcomes.scores),
            ok=len(outcomes.scores),
            grader_error=outcomes.grader_error,
            not_applicable=outcomes.not_applicable,
        )

    def to_json(self) -> dict[str, Any]:
        """Return the fields written to the summary line."""
        return {
            "mean": self.mean,
            "ok": self.ok,
            "grader_error": self.grader_error,
            "not_applicable": self.not_applicable,
        }


@dataclass(frozen=True)
class RunSummary:
    """Means over the scored questions, counts, latencies and Grader scores."""

    recall_at_5: float | None
    recall_at_10: float | None
    mrr: float | None
    ndcg_at_10: float | None
    scored: int
    skipped: int
    error: int
    latency_p50: float | None
    latency_p95: float | None
    grades: dict[str, GradeSummary] = field(default_factory=dict)
    # An agent run's one retrieval mean; a pipeline run leaves it None.
    recall_all: float | None = None
    # Leakage over every question that carries a leakage record.
    leakage: LeakageSummary = field(default_factory=LeakageSummary)

    @property
    def metrics(self) -> dict[str, float | None]:
        """Return the ranked metric means a pipeline run writes to JSONL."""
        return {
            RECALL_5: self.recall_at_5,
            RECALL_10: self.recall_at_10,
            MRR: self.mrr,
            NDCG_10: self.ndcg_at_10,
        }

    @property
    def counts(self) -> dict[str, int]:
        """Return the question counts written to JSONL."""
        return {
            QuestionStatus.SCORED.value: self.scored,
            QuestionStatus.SKIPPED.value: self.skipped,
            QuestionStatus.ERROR.value: self.error,
        }


@dataclass(frozen=True)
class AblationRun:
    """One Golden Set scored under one Retrieval Config.

    ``server`` is the identity GET /version reported when the run started, and
    ``response_models`` groups the models the provider named in the run's chat
    calls by role. When the end identity differs or cannot be confirmed,
    ``invalid_reason`` says what happened and ``server_end`` keeps the end
    identity when there was one; a report refuses such a run and the gate fails
    it.
    """

    config: RetrievalConfig
    top_k: int
    started_at: str
    finished_at: str
    questions: tuple[QuestionResult, ...]
    summary: RunSummary
    # Requests in flight at once. Latency is measured under this load, so two
    # runs' latencies compare only at the same concurrency.
    concurrency: int = 1
    kind: RunKind = RunKind.RETRIEVAL
    # Whether the answers came from the Pipeline Answer or the Agent Answer.
    mode: AnswerMode = AnswerMode.PIPELINE
    # Where the model answers came from. Latency is the provider's only in a
    # live or passthrough run: a record run mixes upstream calls with replayed
    # ones, and a replay run replays every call.
    model_mode: ModelMode = ModelMode.UNKNOWN
    # The judge model an answer run's judge-based Graders called; None when no
    # such Grader ran.
    judge_model: str | None = None
    graders: tuple[str, ...] = ()
    # What each recorded Grader measured: a Grader's version bumps when its
    # prompt or scoring rule changes, which makes its Grades incomparable with
    # an earlier version's. A file written before this field reads every
    # Grader as version 1.
    grader_versions: dict[str, int] = field(default_factory=dict)
    # Each judge-based Grader's Judge Fingerprint in a schema-4 file; a
    # run written before schema 4 has none.
    grader_fingerprints: dict[str, str] = field(default_factory=dict)
    # What GET /version reported when the run started; None in a version-1 or
    # version-2 file, which did not record it.
    server: ServerVersion | None = None
    # The server identity when the run finished, kept only when it changed, so
    # an invalid file shows both sides of the change.
    server_end: ServerVersion | None = None
    # Role to sorted distinct response model values seen in the run's traces.
    response_models: dict[str, tuple[str, ...]] = field(default_factory=dict)
    # The chunking variant this run measured; None for an ordinary run and for
    # a file written before schema 5.
    variant: str | None = None
    # Why the run cannot be compared with another one; None when it can.
    invalid_reason: str | None = None

    def grader_version(self, name: str) -> int:
        """Return the version recorded for a Grader, 1 when the run has none."""
        return self.grader_versions.get(name, 1)


def run_ablation(
    client: TrelisClient,
    golden: Sequence[GoldenQuestion],
    manifest: Manifest,
    config: RetrievalConfig,
    top_k: int = 10,
    *,
    principal_clients: Mapping[str, TrelisClient] | None = None,
    clock: Callable[[], float] = time.monotonic,
    concurrency: int = 1,
    max_consecutive_errors: int = 10,
    model_mode: ModelMode = ModelMode.UNKNOWN,
) -> AblationRun:
    """Score every Golden question under one Retrieval Config.

    Questions with no evidence are skipped, and an ordinary request error is
    recorded on its question and excluded from the means. A 400 or 503 raises
    :class:`AblationAborted`, because Trelis rejected the config rather than the
    question; so does ``max_consecutive_errors`` question errors in a row,
    because the run is failing rather than the questions (0 disables that
    rule). A skipped question neither resets nor advances the streak. Missing
    evidence Documents, a forbidden Document with no manifest metadata and a
    named Principal without a client fail before any request runs.

    A question with a ``principal`` is asked with that Principal's client from
    ``principal_clients``; one without a Principal uses ``client``. With
    ``concurrency`` above 1, that many questions are in flight at once; errors
    are counted in the order their results arrive, the results keep Golden Set
    order, and an abort cancels the questions not yet sent. GET /version runs
    before the first question and after the last; a start call that fails
    raises, while a changed or unconfirmed end answer keeps the finished run
    and marks it invalid with the reason.
    """
    _check_run_options(top_k, concurrency, max_consecutive_errors)
    clients = _check_principals(golden, principal_clients)
    _check_evidence(golden, manifest)
    check_forbidden(golden, manifest)
    client_for = _client_for(client, clients)

    started_at = utc_now()
    server = client.version()
    refusal = estimate_tokenizer_refusal(server)
    if refusal is not None:
        raise TokenizerRefusal(refusal)
    results = _score_questions(
        lambda question: _score_retrieval_question(
            client_for(question.principal), question, manifest, config, top_k, clock
        ),
        golden,
        concurrency,
        max_consecutive_errors,
    )
    server_end, invalid_reason = _end_server_version(client, server)
    finished_at = utc_now()
    return AblationRun(
        config=config,
        top_k=top_k,
        started_at=started_at,
        finished_at=finished_at,
        questions=results,
        summary=_summarize(results, (), AnswerMode.PIPELINE),
        concurrency=concurrency,
        model_mode=model_mode,
        server=server,
        server_end=server_end,
        response_models=_response_models(results),
        invalid_reason=invalid_reason,
    )


def run_answer_ablation(
    client: TrelisClient,
    golden: Sequence[GoldenQuestion],
    manifest: Manifest,
    config: RetrievalConfig,
    graders: Sequence[Grader],
    top_k: int = 10,
    *,
    principal_clients: Mapping[str, TrelisClient] | None = None,
    judge_model: str | None = None,
    clock: Callable[[], float] = time.monotonic,
    concurrency: int = 1,
    max_consecutive_errors: int = 10,
    model_mode: ModelMode = ModelMode.UNKNOWN,
) -> AblationRun:
    """Ask every Golden question, compute its retrieval metrics and grade it.

    The answer call asks for the debug object, so the retrieved Chunks feed the
    same Document-level metrics a retrieval run computes. A question with no
    evidence is still asked and graded, but has no retrieval metric (its
    ``metrics`` is None). A Trelis error is recorded on the question and
    excluded from the means; a Grader's own failure is a ``grader_error``
    Grade and never a question error. The concurrency, abort-after-repeated-
    errors, evidence, Principal and forbidden-Document rules are the retrieval
    run's, as is the GET /version check before the first question and after the
    last; an end check that fails keeps the finished run and marks it invalid.
    """
    _check_run_options(top_k, concurrency, max_consecutive_errors)
    clients = _check_principals(golden, principal_clients)
    _check_evidence(golden, manifest)
    check_forbidden(golden, manifest)
    client_for = _client_for(client, clients)
    names = tuple(grader.name for grader in graders)
    validate_grader_names(names)

    started_at = utc_now()
    server = client.version()
    refusal = estimate_tokenizer_refusal(server)
    if refusal is not None:
        raise TokenizerRefusal(refusal)
    results = _score_questions(
        lambda question: _score_answer_question(
            client_for(question.principal), question, manifest, config, top_k, graders, clock
        ),
        golden,
        concurrency,
        max_consecutive_errors,
    )
    server_end, invalid_reason = _end_server_version(client, server)
    finished_at = utc_now()
    return AblationRun(
        config=config,
        top_k=top_k,
        started_at=started_at,
        finished_at=finished_at,
        questions=results,
        summary=_summarize(results, names, config.mode),
        concurrency=concurrency,
        kind=RunKind.ANSWER,
        mode=config.mode,
        model_mode=model_mode,
        judge_model=judge_model,
        graders=names,
        grader_versions={grader.name: grader.version for grader in graders},
        grader_fingerprints={
            grader.name: grader.fingerprint for grader in graders if grader.fingerprint is not None
        },
        server=server,
        server_end=server_end,
        response_models=_response_models(results),
        invalid_reason=invalid_reason,
    )


def _check_run_options(top_k: int, concurrency: int, max_consecutive_errors: int) -> None:
    """Reject a run option before any request is made."""
    if (
        not isinstance(concurrency, int)
        or isinstance(concurrency, bool)
        or not 1 <= concurrency <= MAX_CONCURRENCY
    ):
        raise ValueError(
            f"concurrency must be between 1 and {MAX_CONCURRENCY}, got {concurrency!r}"
        )
    if not isinstance(top_k, int) or isinstance(top_k, bool) or not 10 <= top_k <= 100:
        raise ValueError(f"top_k must be between 10 and 100, got {top_k!r}")
    if (
        not isinstance(max_consecutive_errors, int)
        or isinstance(max_consecutive_errors, bool)
        or max_consecutive_errors < 0
    ):
        raise ValueError(
            f"max_consecutive_errors must be a non-negative integer, got {max_consecutive_errors!r}"
        )


def _response_models(results: Sequence[QuestionResult]) -> dict[str, tuple[str, ...]]:
    """Group each scored trace step's response model under its role."""
    values: dict[str, set[str]] = {}
    for result in results:
        if result.status is not QuestionStatus.SCORED:
            continue
        for step in result.trace:
            if not step.response_model:
                continue
            role = RESPONSE_MODEL_ROLES.get(step.step, "other")
            values.setdefault(role, set()).add(step.response_model)
    return {role: tuple(sorted(models)) for role, models in sorted(values.items())}


def _server_change(start: ServerVersion, end: ServerVersion) -> str | None:
    """Name every way GET /version changed between a run's start and end."""
    if start.raw == end.raw:
        return None
    changes = []
    if start.revision != end.revision:
        changes.append(f"revision {start.revision} -> {end.revision}")
    if start.prompt_set != end.prompt_set:
        changes.append(f"prompt set {start.prompt_set} -> {end.prompt_set}")
    for name in sorted(set(start.prompts) | set(end.prompts)):
        before = start.prompts.get(name)
        after = end.prompts.get(name)
        if before != after:
            changes.append(f"prompt {name} {_shown(before)} -> {_shown(after)}")
    for role in sorted(set(start.models) | set(end.models)):
        before = start.models.get(role)
        after = end.models.get(role)
        if before != after:
            changes.append(f"models.{role} {_model_name(before)} -> {_model_name(after)}")
    if start.tokenizer != end.tokenizer:
        changes.append(
            f"tokenizer {_tokenizer_name(start.tokenizer)} -> {_tokenizer_name(end.tokenizer)}"
        )
    if not changes:
        changes.append("the /version response changed")
    return "server changed mid-run: " + "; ".join(changes)


def _shown(value: str | None) -> str:
    """Render an absent prompt version distinctly from an empty one."""
    return "(absent)" if value is None else value


def _tokenizer_name(tokenizer: ServerTokenizer | None) -> str:
    """Name a server tokenizer, keeping "absent" distinct from "estimate"."""
    return "(absent)" if tokenizer is None else tokenizer.name


def _end_server_version(
    client: TrelisClient, server: ServerVersion
) -> tuple[ServerVersion | None, str | None]:
    """Read the end identity, keeping a finished run when the call fails.

    The end identity is returned only when it differs from the start, so the
    run and its header carry no redundant ``server_end``.
    """
    try:
        end = client.version()
    except TrelisError as exc:
        return None, f"server could not be confirmed at the end: {_brief_error(exc)}"
    except httpx.HTTPError as exc:
        return None, f"server could not be confirmed at the end: {type(exc).__name__}"
    reason = _server_change(server, end)
    return (end, reason) if reason is not None else (None, None)


def _brief_error(exc: TrelisError) -> str:
    """Name a failed call by its status and code, never its response message."""
    if exc.status >= 400:
        detail = f"HTTP {exc.status}"
        if exc.code is not None:
            detail += f" (code {exc.code})"
        return detail
    return exc.message


def _model_name(model: ServerModel | None) -> str:
    """Render one role's model and protocol, marking a removed role."""
    if model is None:
        return "(absent)"
    if model.protocol is None:
        return model.model
    return f"{model.model} ({model.protocol})"


def _summarize(
    results: tuple[QuestionResult, ...],
    grader_names: Sequence[str],
    mode: AnswerMode,
) -> RunSummary:
    """Average the scored questions and count every Grader outcome."""
    scored = [result for result in results if result.status is QuestionStatus.SCORED]
    scored_metrics = [result.metrics for result in scored if result.metrics is not None]
    latencies = [result.latency_ms for result in scored]
    if mode is AnswerMode.AGENT:
        recall_at_5 = recall_at_10 = mrr = ndcg_at_10 = None
        recall_all = mean(
            [metrics.recall_all for metrics in scored_metrics if metrics.recall_all is not None]
        )
    else:
        recall_at_5 = mean([metrics.recall_at_5 for metrics in scored_metrics])
        recall_at_10 = mean([metrics.recall_at_10 for metrics in scored_metrics])
        mrr = mean([metrics.mrr for metrics in scored_metrics])
        ndcg_at_10 = mean([metrics.ndcg_at_10 for metrics in scored_metrics])
        recall_all = None
    return RunSummary(
        recall_at_5=recall_at_5,
        recall_at_10=recall_at_10,
        mrr=mrr,
        ndcg_at_10=ndcg_at_10,
        recall_all=recall_all,
        scored=len(scored),
        skipped=sum(1 for result in results if result.status is QuestionStatus.SKIPPED),
        error=sum(1 for result in results if result.status is QuestionStatus.ERROR),
        latency_p50=nearest_rank_percentile(latencies, 50),
        latency_p95=nearest_rank_percentile(latencies, 95),
        grades={name: GradeSummary.from_questions(name, scored) for name in grader_names},
        leakage=LeakageSummary.from_verdicts(
            result.leakage for result in results if result.leakage is not None
        ),
    )


@dataclass(frozen=True)
class GradeOutcomes:
    """One Grader's ok scores and its failure and not-applicable counts."""

    scores: tuple[float, ...]
    grader_error: int
    not_applicable: int


def grade_outcomes(results: Sequence[QuestionResult], name: str) -> GradeOutcomes:
    """Return one Grader's ok scores, its grader_error count and its n/a count.

    Only scored questions count. A question that errored has no Grade, and a
    Grader's own failure is counted, never turned into a score; a Grade for an
    answer with nothing to check is counted apart from a failure.
    """
    scores = []
    grader_error = 0
    not_applicable = 0
    for result in results:
        if result.status is not QuestionStatus.SCORED:
            continue
        grade = result.grades.get(name)
        if grade is None:
            continue
        if grade.status is GradeStatus.OK:
            scores.append(grade.score)
        elif grade.status is GradeStatus.NOT_APPLICABLE:
            not_applicable += 1
        else:
            grader_error += 1
    return GradeOutcomes(
        scores=tuple(scores),
        grader_error=grader_error,
        not_applicable=not_applicable,
    )


def step_latencies(run: AblationRun) -> dict[str, tuple[int, int]]:
    """Return each trace step's p50 and p95 duration in ms, keyed ``technique/step``.

    The request latency alone hides which step is slow: the first dense
    baseline looked bound by the embedding provider while its search step
    was the one taking 20 s (#143). Only scored questions count, like the
    request latencies; keys are sorted so the printout is stable.
    """
    durations: dict[str, list[int]] = {}
    for result in run.questions:
        if result.status is not QuestionStatus.SCORED:
            continue
        for step in result.trace:
            if step.technique:
                name = f"{step.technique}/{step.step}"
            elif step.step == TRACE_STEP_TOOL_CALL and step.tool:
                name = f"{TRACE_STEP_TOOL_CALL}/{step.tool}"
            else:
                name = step.step
            durations.setdefault(name, []).append(step.duration_ms)
    return {
        name: (nearest_rank_percentile(values, 50), nearest_rank_percentile(values, 95))
        for name, values in sorted(durations.items())
    }


def _score_questions(
    score_one: Callable[[GoldenQuestion], QuestionResult],
    golden: Sequence[GoldenQuestion],
    concurrency: int,
    max_consecutive_errors: int,
) -> tuple[QuestionResult, ...]:
    """Score the questions, ``concurrency`` at a time, in Golden Set order.

    Question errors are counted as they arrive; a scored question resets the
    streak, a skipped one leaves it alone, and reaching
    ``max_consecutive_errors`` raises :class:`AblationAborted` (0 disables the
    rule). Once aborted, no further question is sent.
    """
    if concurrency == 1:
        results = []
        consecutive_errors = 0
        for question in golden:
            result = score_one(question)
            results.append(result)
            consecutive_errors = _next_consecutive_errors(consecutive_errors, result)
            _abort_after_errors(consecutive_errors, result, max_consecutive_errors)
        return tuple(results)
    return _score_concurrently(score_one, golden, concurrency, max_consecutive_errors)


def _score_concurrently(
    score_one: Callable[[GoldenQuestion], QuestionResult],
    golden: Sequence[GoldenQuestion],
    concurrency: int,
    max_consecutive_errors: int,
) -> tuple[QuestionResult, ...]:
    """Score with at most ``concurrency`` questions in flight.

    Only the next questions are submitted as earlier ones finish, so an abort
    stops the set instead of queueing all of it; the results keep Golden Set
    order even though the errors are counted in completion order.
    """
    results: dict[int, QuestionResult] = {}
    consecutive_errors = 0
    next_index = 0
    pending: dict[Future[QuestionResult], int] = {}
    executor = ThreadPoolExecutor(max_workers=concurrency)

    def submit_next() -> None:
        nonlocal next_index
        pending[executor.submit(score_one, golden[next_index])] = next_index
        next_index += 1

    try:
        while next_index < len(golden) and len(pending) < concurrency:
            submit_next()
        while pending:
            done, _ = wait(pending, return_when=FIRST_COMPLETED)
            for future in done:
                result = future.result()
                results[pending.pop(future)] = result
                consecutive_errors = _next_consecutive_errors(consecutive_errors, result)
                _abort_after_errors(consecutive_errors, result, max_consecutive_errors)
            while next_index < len(golden) and len(pending) < concurrency:
                submit_next()
    finally:
        # An abort drops the questions still queued instead of sending each
        # one only to be rejected the same way.
        executor.shutdown(wait=True, cancel_futures=True)
    return tuple(results[index] for index in range(len(golden)))


def _next_consecutive_errors(count: int, result: QuestionResult) -> int:
    """Return the error streak after result: a scored question resets it and a
    skipped one leaves it as it was."""
    if result.status is QuestionStatus.ERROR:
        return count + 1
    if result.status is QuestionStatus.SCORED:
        return 0
    return count


def _abort_after_errors(count: int, result: QuestionResult, limit: int) -> None:
    """Raise once the streak reaches limit; 0 disables the rule."""
    if limit and count >= limit:
        raise AblationAborted(None, f"{count} consecutive question errors; last: {result.error}")


def _check_principals(
    golden: Sequence[GoldenQuestion],
    principal_clients: Mapping[str, TrelisClient] | None,
) -> dict[str, TrelisClient]:
    """Reject a named Principal with no client before any request runs."""
    clients = dict(principal_clients or {})
    named = sorted({question.principal for question in golden if question.principal is not None})
    missing = [name for name in named if name not in clients]
    if missing:
        listed = ", ".join(f"{name!r} ({principal_key_env(name)})" for name in missing)
        raise ValueError(
            f"the Golden Set asks questions as Principal(s) with no key: {listed}; "
            "export .local/eval-access.env and pass their clients"
        )
    return clients


def _client_for(
    default: TrelisClient, clients: Mapping[str, TrelisClient]
) -> Callable[[str | None], TrelisClient]:
    """Return the client a question is asked with, defaulting to ``default``."""

    def client_for(principal: str | None) -> TrelisClient:
        if principal is None:
            return default
        return clients[principal]

    return client_for


def _check_evidence(golden: Sequence[GoldenQuestion], manifest: Manifest) -> None:
    """Reject evidence without a completed manifest record before any request."""
    missing = sorted(
        {
            evidence.source_id
            for question in golden
            for evidence in question.evidence
            if evidence.source_id not in manifest.completed_source_ids
        }
    )
    if missing:
        raise ValueError(
            "the Golden Set cites evidence with no completed manifest record: " + ", ".join(missing)
        )


def _leakage_or_error(
    client: TrelisClient,
    question: GoldenQuestion,
    manifest: Manifest,
    *,
    retrieved: Sequence[RetrievedRecord] = (),
    citations: Sequence[Citation] = (),
    answer: str | None = None,
    chunks: Sequence[RetrievedChunk] = (),
) -> tuple[Leakage | None, str | None]:
    """Return a question's Leakage, or the probe error that stopped measuring it."""
    try:
        return (
            measure_question_leakage(
                client,
                question,
                manifest,
                retrieved=retrieved,
                citations=citations,
                answer=answer,
                chunks=chunks,
            ),
            None,
        )
    except LeakageProbeError as exc:
        return None, str(exc)


def _score_retrieval_question(
    client: TrelisClient,
    question: GoldenQuestion,
    manifest: Manifest,
    config: RetrievalConfig,
    top_k: int,
    clock: Callable[[], float],
) -> QuestionResult:
    """Ask one question, skipping only a no-evidence question with no forbidden source.

    A question that names forbidden source_ids is asked and scored even with no
    evidence, so its Leakage is measured; its retrieval metrics stay null.
    """
    evidence = _evidence(question)
    if not evidence and question.forbidden is None:
        return _skipped_result(question)

    started = clock()
    try:
        answer = client.retrieve(question.question, top_k, config.techniques)
    except TrelisError as exc:
        if exc.status in (400, 503):
            raise AblationAborted(exc.status, str(exc)) from exc
        return error_with_leakage(
            client,
            question,
            manifest,
            evidence,
            _elapsed_ms(started, clock()),
            str(exc),
        )
    except httpx.HTTPError as exc:
        return error_with_leakage(
            client,
            question,
            manifest,
            evidence,
            _elapsed_ms(started, clock()),
            str(exc),
        )
    latency_ms = _elapsed_ms(started, clock())

    retrieved = _retrieved_records(answer.results, manifest)
    leakage, probe_error = _leakage_or_error(
        client,
        question,
        manifest,
        retrieved=retrieved,
        chunks=answer.results,
    )
    if probe_error is not None:
        return _error_result(question, evidence, started, clock, probe_error)
    return QuestionResult(
        id=question.id,
        slices=question.slices,
        status=QuestionStatus.SCORED,
        evidence=evidence,
        retrieved=retrieved,
        trace=answer.trace,
        metrics=_question_metrics(retrieved, evidence) if evidence else None,
        latency_ms=latency_ms,
        leakage=leakage,
    )


def _score_answer_question(
    client: TrelisClient,
    question: GoldenQuestion,
    manifest: Manifest,
    config: RetrievalConfig,
    top_k: int,
    graders: Sequence[Grader],
    clock: Callable[[], float],
) -> QuestionResult:
    """Ask one question through POST /answer, then run every Grader on it."""
    evidence = _evidence(question)

    started = clock()
    try:
        answer = client.answer(
            question.question,
            top_k,
            config.techniques,
            mode=config.mode.value if config.mode is AnswerMode.AGENT else None,
        )
    except TrelisError as exc:
        if exc.status in (400, 503):
            raise AblationAborted(exc.status, str(exc)) from exc
        return error_with_leakage(
            client,
            question,
            manifest,
            evidence,
            _elapsed_ms(started, clock()),
            str(exc),
        )
    except httpx.HTTPError as exc:
        return error_with_leakage(
            client,
            question,
            manifest,
            evidence,
            _elapsed_ms(started, clock()),
            str(exc),
        )
    latency_ms = _elapsed_ms(started, clock())

    debug = answer.debug
    if debug is None:
        return error_with_leakage(
            client,
            question,
            manifest,
            evidence,
            _elapsed_ms(started, clock()),
            "answer succeeded without the debug object",
        )
    retrieved = _retrieved_records(debug.results, manifest)
    leakage, probe_error = _leakage_or_error(
        client,
        question,
        manifest,
        retrieved=retrieved,
        citations=answer.citations,
        answer=answer.answer,
        chunks=debug.results,
    )
    if probe_error is not None:
        return _error_result(question, evidence, started, clock, probe_error)
    grading_input = GradingInput(
        question=question.question,
        expected_answer=question.expected_answer,
        answer=answer.answer,
        citations=answer.citations,
        retrieved=debug.results,
    )
    return QuestionResult(
        id=question.id,
        slices=question.slices,
        status=QuestionStatus.SCORED,
        evidence=evidence,
        retrieved=retrieved,
        trace=debug.trace,
        metrics=_question_metrics(retrieved, evidence, config.mode) if evidence else None,
        latency_ms=latency_ms,
        answer=answer.answer,
        citations=answer.citations,
        finish_reason=answer.finish_reason,
        usage=debug.usage,
        grades={grader.name: grader.grade(grading_input) for grader in graders},
        leakage=leakage,
    )


def _evidence(question: GoldenQuestion) -> tuple[str, ...]:
    """Return the question's distinct evidence source_ids, in order."""
    return tuple(dict.fromkeys(item.source_id for item in question.evidence))


def _skipped_result(question: GoldenQuestion, leakage: Leakage | None = None) -> QuestionResult:
    """Return the record of a question that needs no ask request."""
    return QuestionResult(
        id=question.id,
        slices=question.slices,
        status=QuestionStatus.SKIPPED,
        evidence=(),
        retrieved=(),
        trace=(),
        metrics=None,
        latency_ms=0.0,
        leakage=leakage,
    )


def _error_result(
    question: GoldenQuestion,
    evidence: tuple[str, ...],
    started: float,
    clock: Callable[[], float],
    error: str,
    leakage: Leakage | None = None,
) -> QuestionResult:
    """Return the record of a question whose request failed."""
    return QuestionResult(
        id=question.id,
        slices=question.slices,
        status=QuestionStatus.ERROR,
        evidence=evidence,
        retrieved=(),
        trace=(),
        metrics=None,
        latency_ms=_elapsed_ms(started, clock()),
        error=error,
        leakage=leakage,
    )


def _retrieved_records(
    results: Sequence[RetrievedChunk], manifest: Manifest
) -> tuple[RetrievedRecord, ...]:
    """Map API results to the Document ids and source_ids a results file keeps."""
    return tuple(
        RetrievedRecord(
            chunk_id=result.chunk_id,
            document_id=result.document_id,
            source_id=manifest.source_by_document.get(result.document_id),
            score=result.score,
            scores=dict(result.scores),
        )
        for result in results
    )


def _question_metrics(
    retrieved: Sequence[RetrievedRecord],
    evidence: Sequence[str],
    mode: AnswerMode = AnswerMode.PIPELINE,
) -> QuestionMetrics:
    """Compute the retrieval metrics of one evidenced question.

    A pipeline question gets the four ranked metrics. An agent question gets
    Recall over every source its tools returned, at Document level.
    """
    ranked = [record.source_id for record in retrieved]
    relevant = set(evidence)
    if mode is AnswerMode.AGENT:
        return QuestionMetrics(recall_all=recall_all(ranked, relevant))
    return QuestionMetrics(
        recall_at_5=recall_at_k(ranked, relevant, 5),
        recall_at_10=recall_at_k(ranked, relevant, 10),
        mrr=reciprocal_rank(ranked, relevant),
        ndcg_at_10=ndcg_at_k(ranked, relevant, 10),
    )


def _elapsed_ms(started: float, finished: float) -> float:
    """Turn two clock readings in seconds into milliseconds."""
    return round((finished - started) * 1000.0, 3)


def utc_now() -> str:
    """Return the current UTC time as an ISO 8601 string."""
    return datetime.now(UTC).isoformat()


def default_run_id(*, now: Callable[[], datetime] | None = None) -> str:
    """Return ``YYYYMMDDTHHMMSSZ`` in UTC, injectable for tests."""
    current = now() if now is not None else datetime.now(UTC)
    if current.tzinfo is None:
        current = current.replace(tzinfo=UTC)
    return current.astimezone(UTC).strftime("%Y%m%dT%H%M%SZ")


def file_sha256(path: str | Path) -> str:
    """Return the SHA-256 of a file's bytes."""
    digest = hashlib.sha256()
    with Path(path).open("rb") as source:
        for block in iter(lambda: source.read(1 << 20), b""):
            digest.update(block)
    return digest.hexdigest()


@dataclass(frozen=True)
class GoldenSetRef:
    """The Golden Set a run was scored against, with its digest."""

    path: str
    sha256: str
    questions: int


@dataclass(frozen=True)
class ManifestRef:
    """The ingest manifest a run used, with its digest."""

    path: str
    sha256: str


@dataclass(frozen=True)
class _RunHeader:
    """The parsed fields of a run header, before the questions and summary."""

    run_id: str
    config: RetrievalConfig
    top_k: int
    golden_set: GoldenSetRef
    manifest: ManifestRef
    base_url: str
    harness_version: str
    started_at: str
    concurrency: int
    kind: RunKind
    mode: AnswerMode
    model_mode: ModelMode
    judge_model: str | None
    graders: tuple[str, ...]
    grader_versions: dict[str, int]
    grader_fingerprints: dict[str, str]
    server: ServerVersion | None
    server_end: ServerVersion | None
    response_models: dict[str, tuple[str, ...]]
    variant: str | None
    invalid_reason: str | None
    regraded_at: str | None = None
    regraded_from: str | None = None
    regraded_from_sha256: str | None = None


@dataclass(frozen=True)
class AblationRunFile:
    """The three record types of one Ablation Run results file."""

    run_id: str
    golden_set: GoldenSetRef
    manifest: ManifestRef
    base_url: str
    harness_version: str
    run: AblationRun
    # The file's own digest when loaded; a hand-built or just-written file has
    # none. A calibration label file names this digest so the report can prove
    # it labels the same results file.
    sha256: str = field(default="", compare=False)
    # Present on a file ``answer regrade`` wrote: when it was re-graded, the
    # original file's name and its digest. A header without them is an
    # original run.
    regraded_at: str | None = None
    regraded_from: str | None = None
    regraded_from_sha256: str | None = None


def write_ablation_run(path: str | Path, run_file: AblationRunFile) -> None:
    """Write a run, its questions and its summary as versioned JSONL.

    A run with a server identity writes schema 4. A regraded run also writes
    schema 4 even when its questions predate the server identity and it has no
    `server`, because it is graded now with known Judge Specs. A run neither
    with a server nor regraded, such as a loaded version-1 or version-2 file
    being rewritten, keeps the schema-2 shape and loads back as before.
    """
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    run = run_file.run
    version = SCHEMA_VERSION if run.server is not None or run_file.regraded_from is not None else 2
    with path.open("w", encoding="utf-8") as out:
        out.write(_dump(_run_record(run_file, version)) + "\n")
        for question in run.questions:
            out.write(_dump(_question_record(question, run.kind, version)) + "\n")
        out.write(_dump(_summary_record(run, version)) + "\n")


def _run_record(run_file: AblationRunFile, version: int) -> dict[str, Any]:
    """Build the header line of a results file."""
    run = run_file.run
    record: dict[str, Any] = {
        "schema_version": version,
        "type": "run",
        "kind": run.kind.value,
        "mode": run.mode.value,
        "model_mode": run.model_mode.value,
        "run_id": run_file.run_id,
        "config": {
            "name": run.config.name,
            "techniques": list(run.config.techniques),
        },
        "top_k": run.top_k,
        "concurrency": run.concurrency,
        "golden_set": {
            "path": run_file.golden_set.path,
            "sha256": run_file.golden_set.sha256,
            "questions": run_file.golden_set.questions,
        },
        "manifest": {
            "path": run_file.manifest.path,
            "sha256": run_file.manifest.sha256,
        },
        "base_url": run_file.base_url,
        "harness_version": run_file.harness_version,
        "started_at": run.started_at,
    }
    if version == SCHEMA_VERSION:
        record["server"] = None if run.server is None else run.server.raw
        record["response_models"] = {
            role: list(models) for role, models in sorted(run.response_models.items())
        }
        record["variant"] = run.variant
        if run.server_end is not None:
            record["server_end"] = run.server_end.raw
        if run.invalid_reason is not None:
            record["invalid_reason"] = run.invalid_reason
    if run.kind is RunKind.ANSWER:
        record["judge_model"] = run.judge_model
        record["graders"] = list(run.graders)
        if run.grader_versions:
            record["grader_versions"] = {
                name: run.grader_versions[name]
                for name in run.graders
                if name in run.grader_versions
            }
        if version == SCHEMA_VERSION:
            record["grader_fingerprints"] = {
                name: run.grader_fingerprints[name]
                for name in run.graders
                if name in run.grader_fingerprints
            }
        if run_file.regraded_at is not None:
            record["regraded_at"] = run_file.regraded_at
            record["regraded_from"] = run_file.regraded_from
            record["regraded_from_sha256"] = run_file.regraded_from_sha256
    return record


def _question_record(result: QuestionResult, kind: RunKind, version: int) -> dict[str, Any]:
    """Build one question line of a results file."""
    record: dict[str, Any] = {
        "schema_version": version,
        "type": "question",
        "id": result.id,
        "slices": list(result.slices),
        "status": result.status.value,
        "evidence": list(result.evidence),
        "retrieved": [
            {
                "chunk_id": retrieved.chunk_id,
                "document_id": retrieved.document_id,
                "source_id": retrieved.source_id,
                "score": retrieved.score,
                "scores": retrieved.scores,
            }
            for retrieved in result.retrieved
        ],
        "trace": [_trace_record(step) for step in result.trace],
        "metrics": result.metrics.to_json() if result.metrics is not None else None,
        "latency_ms": result.latency_ms,
    }
    if result.error is not None:
        record["error"] = result.error
    if result.leakage is not None:
        record["leakage"] = result.leakage.to_json()
    if kind is RunKind.ANSWER:
        record["answer"] = result.answer
        record["citations"] = [_citation_record(citation) for citation in result.citations]
        record["finish_reason"] = result.finish_reason
        record["usage"] = _usage_record(result.usage) if result.usage is not None else None
        record["grades"] = {name: _grade_record(grade) for name, grade in result.grades.items()}
    return record


def _citation_record(citation: Citation) -> dict[str, Any]:
    """Build one citation of an answer question line."""
    return {
        "marker": citation.marker,
        "chunk_id": citation.chunk_id,
        "document_id": citation.document_id,
    }


def _usage_record(usage: Usage) -> dict[str, int]:
    """Build the token usage of an answer question line or a trace step."""
    return {
        "prompt_tokens": usage.prompt_tokens,
        "completion_tokens": usage.completion_tokens,
        "total_tokens": usage.total_tokens,
    }


def _grade_record(grade: Grade) -> dict[str, Any]:
    """Build one Grader's verdict of an answer question line."""
    return {
        "score": grade.score,
        "rationale": grade.rationale,
        "status": grade.status.value,
    }


def _trace_record(step: TraceStep) -> dict[str, Any]:
    """Build one trace step of a question line."""
    record: dict[str, Any] = {
        "step": step.step,
        "technique": step.technique,
        "duration_ms": step.duration_ms,
    }
    if step.model is not None:
        record["model"] = step.model
    if step.response_model is not None:
        record["response_model"] = step.response_model
    if step.candidates is not None:
        record["candidates"] = step.candidates
    if step.tool is not None:
        record["tool"] = step.tool
    if step.rewritten_query is not None:
        record["rewritten_query"] = step.rewritten_query
    if step.hypothetical is not None:
        record["hypothetical"] = step.hypothetical
    if step.queries is not None:
        record["queries"] = [
            {"query": evidence.query, "chunk_ids": list(evidence.chunk_ids)}
            for evidence in step.queries
        ]
    if step.query_index is not None:
        record["query_index"] = step.query_index
    if step.summary is not None:
        record["summary"] = step.summary
    if step.compacted_turns is not None:
        record["compacted_turns"] = step.compacted_turns
    if step.usage is not None:
        record["usage"] = _usage_record(step.usage)
    if step.expanded is not None:
        record["expanded"] = [
            {
                "chunk_id": expansion.chunk_id,
                "parent_chunk_id": expansion.parent_chunk_id,
                "matched_chunk_ids": list(expansion.matched_chunk_ids),
            }
            for expansion in step.expanded
        ]
    return record


def _summary_record(run: AblationRun, version: int) -> dict[str, Any]:
    """Build the summary line of a results file."""
    record: dict[str, Any] = {
        "schema_version": version,
        "type": "summary",
        "metrics": (
            {RECALL_ALL: run.summary.recall_all}
            if run.mode is AnswerMode.AGENT
            else run.summary.metrics
        ),
        "counts": run.summary.counts,
        "latency_ms": {
            "p50": run.summary.latency_p50,
            "p95": run.summary.latency_p95,
        },
        "finished_at": run.finished_at,
    }
    if run.kind is RunKind.ANSWER:
        record["grades"] = {
            name: grade_summary.to_json() for name, grade_summary in run.summary.grades.items()
        }
    leakage = run.summary.leakage.to_json()
    if leakage is not None:
        record["leakage"] = leakage
    return record


def _dump(value: Any) -> str:
    """Encode one JSONL line."""
    return json.dumps(value, ensure_ascii=False)


def load_ablation_run(path: str | Path) -> AblationRunFile:
    """Load and validate an Ablation Run results file."""
    path = Path(path)
    lines = path.read_text(encoding="utf-8").splitlines()
    if not lines:
        raise ValueError(f"{path}: empty Ablation Run file")

    records = [_decode_line(path, number, line) for number, line in enumerate(lines, 1)]
    first_where, first = records[0]
    if first.get("type") != "run":
        raise ValueError(f"{first_where}: first record must have type 'run'")
    if len(records) < 2:
        raise ValueError(f"{path}: expected a summary after the run header")
    last_where, last = records[-1]
    if last.get("type") != "summary":
        raise ValueError(
            f"{last_where}: last record must have type 'summary', got {last.get('type')!r}"
        )

    for where, value in records[1:-1]:
        if value.get("type") != "question":
            raise ValueError(
                f"{where}: only question records may follow the run header, "
                f"got {value.get('type')!r}"
            )

    header = _parse_run_record(first, first_where)
    questions = tuple(
        _parse_question_record(value, where, header.kind, header.mode)
        for where, value in records[1:-1]
    )
    summary, finished_at = _parse_summary_record(last, last_where, header.kind, header.mode)
    return AblationRunFile(
        run_id=header.run_id,
        golden_set=header.golden_set,
        manifest=header.manifest,
        base_url=header.base_url,
        harness_version=header.harness_version,
        run=AblationRun(
            config=header.config,
            top_k=header.top_k,
            concurrency=header.concurrency,
            started_at=header.started_at,
            finished_at=finished_at,
            questions=questions,
            summary=summary,
            kind=header.kind,
            mode=header.mode,
            model_mode=header.model_mode,
            judge_model=header.judge_model,
            graders=header.graders,
            grader_versions=header.grader_versions,
            grader_fingerprints=header.grader_fingerprints,
            server=header.server,
            server_end=header.server_end,
            response_models=header.response_models,
            variant=header.variant,
            invalid_reason=header.invalid_reason,
        ),
        sha256=file_sha256(path),
        regraded_at=header.regraded_at,
        regraded_from=header.regraded_from,
        regraded_from_sha256=header.regraded_from_sha256,
    )


def _decode_line(path: Path, number: int, raw_line: str) -> tuple[str, dict[str, Any]]:
    """Decode one JSONL line and check its schema version."""
    where = f"{path}:{number}"
    if not raw_line.strip():
        raise ValueError(f"{where}: blank line (one JSON object per line)")
    try:
        value = json.loads(raw_line)
    except json.JSONDecodeError as exc:
        raise ValueError(f"{where}: invalid JSON: {exc.msg}") from exc
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    version = value.get("schema_version")
    if version not in (1, 2, 3, 4, SCHEMA_VERSION):
        raise ValueError(
            f"{where}: schema_version must be 1, 2, 3, 4 or {SCHEMA_VERSION}, got {version!r}"
        )
    return where, value


def _parse_run_record(value: dict[str, Any], where: str) -> _RunHeader:
    """Validate the header line, defaulting a version-1 file to a retrieval run."""
    required = {
        "schema_version",
        "type",
        "run_id",
        "config",
        "top_k",
        "concurrency",
        "golden_set",
        "manifest",
        "base_url",
        "harness_version",
        "started_at",
    }
    check_fields(
        value,
        required
        | {
            "kind",
            "mode",
            "model_mode",
            "judge_model",
            "graders",
            "grader_versions",
            "grader_fingerprints",
            "regraded_at",
            "regraded_from",
            "regraded_from_sha256",
            "server",
            "server_end",
            "response_models",
            "variant",
            "invalid_reason",
        },
        where,
        required=required,
    )
    version = value.get("schema_version")
    if version == 1 and "kind" in value:
        raise ValueError(f"{where}: a version-1 run must not carry 'kind'")
    if version == 1 and "mode" in value:
        raise ValueError(f"{where}: a version-1 run must not carry 'mode'")
    if version == 1 and "model_mode" in value:
        raise ValueError(f"{where}: a version-1 run must not carry 'model_mode'")
    if version == 1 and "grader_versions" in value:
        raise ValueError(f"{where}: a version-1 run must not carry 'grader_versions'")
    if version < GRADER_FINGERPRINTS_SINCE and "grader_fingerprints" in value:
        raise ValueError(f"{where}: a version-{version} run must not carry 'grader_fingerprints'")
    if version < SCHEMA_VERSION and "variant" in value:
        raise ValueError(f"{where}: a version-{version} run must not carry 'variant'")
    if version == 1 and (
        "regraded_at" in value or "regraded_from" in value or "regraded_from_sha256" in value
    ):
        raise ValueError(f"{where}: a version-1 run must not carry regrade fields")
    if version >= 2 and "kind" not in value:
        raise ValueError(f"{where}: a version-{version} run needs 'kind'")
    if version in SERVER_SCHEMAS:
        missing_server_fields = sorted({"server", "response_models"} - set(value))
        if missing_server_fields:
            raise ValueError(
                f"{where}: a version-{version} run needs field(s): "
                + ", ".join(repr(name) for name in missing_server_fields)
            )
        server_value = value.get("server")
        server = (
            None
            if server_value is None
            else _parse_server_version(server_value, f"{where}: server")
        )
        response_models = _parse_response_models(
            value.get("response_models"), f"{where}: response_models"
        )
        invalid_reason = optional_string_field(value, "invalid_reason", where)
        if invalid_reason is not None and not invalid_reason.strip():
            raise ValueError(f"{where}: 'invalid_reason' must not be empty")
        server_end = (
            _parse_server_version(value["server_end"], f"{where}: server_end")
            if "server_end" in value
            else None
        )
        variant = optional_string_field(value, "variant", where)
        if variant is not None and not variant.strip():
            raise ValueError(f"{where}: 'variant' must not be empty")
    else:
        carried = sorted(
            name
            for name in ("server", "server_end", "response_models", "invalid_reason")
            if name in value
        )
        if carried:
            raise ValueError(
                f"{where}: a version-{version} run must not carry "
                + ", ".join(repr(name) for name in carried)
            )
        server = None
        server_end = None
        response_models = {}
        variant = None
        invalid_reason = None
    kind = _parse_run_kind(value, where)
    config = _parse_config(value.get("config"), f"{where}: config")
    mode = _parse_answer_mode(value, where)
    if mode is not config.mode:
        raise ValueError(
            f"{where}: 'mode' {mode.value!r} does not match the config name {config.name!r}"
        )
    if kind is RunKind.RETRIEVAL and mode is AnswerMode.AGENT:
        raise ValueError(f"{where}: only an answer run may be an agent run")
    if kind is RunKind.ANSWER:
        missing = sorted({"judge_model", "graders"} - set(value))
        if missing:
            raise ValueError(
                f"{where}: an answer run needs field(s): "
                + ", ".join(repr(name) for name in missing)
            )
        judge_model = optional_string_field(value, "judge_model", where)
        graders = string_list_field(value, "graders", where)
        if any(not name.strip() for name in graders):
            raise ValueError(f"{where}: 'graders' must not contain an empty name")
        if len(set(graders)) != len(graders):
            raise ValueError(f"{where}: 'graders' must not list a Grader twice")
        grader_versions = _parse_grader_versions(value, graders, where)
        if version >= GRADER_FINGERPRINTS_SINCE:
            if "grader_fingerprints" not in value:
                raise ValueError(
                    f"{where}: a version-{version} answer run needs 'grader_fingerprints'"
                )
            grader_fingerprints = _parse_grader_fingerprints(value, graders, where)
        else:
            grader_fingerprints = {}
        regraded_at = optional_string_field(value, "regraded_at", where)
        regraded_from = optional_string_field(value, "regraded_from", where)
        regraded_from_sha256 = optional_string_field(value, "regraded_from_sha256", where)
        regrade_fields = (regraded_at, regraded_from, regraded_from_sha256)
        if any(field is not None for field in regrade_fields) and not all(
            field is not None for field in regrade_fields
        ):
            raise ValueError(
                f"{where}: a regraded run needs 'regraded_at', 'regraded_from' and "
                "'regraded_from_sha256'"
            )
        if regraded_from is not None and not regraded_from.strip():
            raise ValueError(f"{where}: 'regraded_from' must not be empty")
        if regraded_from_sha256 is not None and not regraded_from_sha256.strip():
            raise ValueError(f"{where}: 'regraded_from_sha256' must not be empty")
    else:
        if (
            "judge_model" in value
            or "graders" in value
            or "grader_versions" in value
            or "grader_fingerprints" in value
            or "regraded_at" in value
            or "regraded_from" in value
            or "regraded_from_sha256" in value
        ):
            raise ValueError(
                f"{where}: only an answer run may carry 'judge_model', 'graders', "
                "'grader_fingerprints' or regrade fields"
            )
        judge_model = None
        graders = ()
        grader_versions = {}
        grader_fingerprints = {}
        regraded_at = None
        regraded_from = None
        regraded_from_sha256 = None
    if (
        version >= 3
        and server is None
        and not (
            version >= REGRADED_ANSWER_SINCE
            and kind is RunKind.ANSWER
            and regraded_from is not None
        )
    ):
        raise ValueError(
            f"{where}: a version-{version} run needs 'server' unless it is a regraded answer run"
        )
    if server is None and (server_end is not None or invalid_reason is not None):
        raise ValueError(
            f"{where}: a run without a server identity must not carry "
            "'server_end' or 'invalid_reason'"
        )
    return _RunHeader(
        run_id=string_field(value, "run_id", where),
        config=config,
        top_k=_top_k_field(value, where),
        golden_set=_parse_golden_set_ref(value.get("golden_set"), f"{where}: golden_set"),
        manifest=_parse_manifest_ref(value.get("manifest"), f"{where}: manifest"),
        base_url=string_field(value, "base_url", where),
        harness_version=string_field(value, "harness_version", where),
        started_at=string_field(value, "started_at", where),
        concurrency=_concurrency_field(value, where),
        kind=kind,
        mode=mode,
        model_mode=_parse_model_mode(value, where),
        judge_model=judge_model,
        graders=graders,
        grader_versions=grader_versions,
        grader_fingerprints=grader_fingerprints,
        server=server,
        server_end=server_end,
        response_models=response_models,
        variant=variant,
        invalid_reason=invalid_reason,
        regraded_at=regraded_at,
        regraded_from=regraded_from,
        regraded_from_sha256=regraded_from_sha256,
    )


def _parse_grader_versions(
    value: dict[str, Any], graders: Sequence[str], where: str
) -> dict[str, int]:
    """Read the Grader versions; a header without the field reads version 1.

    A present map must name every Grader the header records and no other, and
    every version must be a positive integer.
    """
    if "grader_versions" not in value:
        return {name: 1 for name in graders}
    raw = value["grader_versions"]
    if not isinstance(raw, dict):
        raise ValueError(f"{where}: 'grader_versions' must be an object")
    versions: dict[str, int] = {}
    for name, raw_version in raw.items():
        if not isinstance(name, str) or not name.strip():
            raise ValueError(f"{where}: 'grader_versions' must name Graders")
        if not isinstance(raw_version, int) or isinstance(raw_version, bool) or raw_version < 1:
            raise ValueError(
                f"{where}: 'grader_versions' for {name!r} must be a positive integer, "
                f"got {raw_version!r}"
            )
        versions[name] = raw_version
    missing = sorted(set(graders) - set(versions))
    if missing:
        raise ValueError(
            f"{where}: 'grader_versions' has no version for Grader(s): "
            + ", ".join(repr(name) for name in missing)
        )
    unknown = sorted(set(versions) - set(graders))
    if unknown:
        raise ValueError(
            f"{where}: 'grader_versions' names Grader(s) the run did not record: "
            + ", ".join(repr(name) for name in unknown)
        )
    return {name: versions[name] for name in graders}


def _parse_grader_fingerprints(
    value: dict[str, Any], graders: Sequence[str], where: str
) -> dict[str, str]:
    """Read a schema-4 answer header's Judge Fingerprints.

    A fingerprint may be missing for a Grader a regrade copied through without
    re-running, so the map is a subset; every named Grader must be one the
    header records.
    """
    raw = value["grader_fingerprints"]
    if not isinstance(raw, dict):
        raise ValueError(f"{where}: 'grader_fingerprints' must be an object")
    fingerprints: dict[str, str] = {}
    for name, fingerprint in raw.items():
        if not isinstance(name, str) or not name.strip():
            raise ValueError(f"{where}: 'grader_fingerprints' must name Graders")
        if name not in graders:
            raise ValueError(
                f"{where}: 'grader_fingerprints' names Grader(s) the run did not record: {name!r}"
            )
        if not isinstance(fingerprint, str) or not FINGERPRINT_RE.fullmatch(fingerprint):
            raise ValueError(
                f"{where}: 'grader_fingerprints' for {name!r} must be 12 lowercase hex "
                f"characters, got {fingerprint!r}"
            )
        fingerprints[name] = fingerprint
    return {name: fingerprints[name] for name in graders if name in fingerprints}


def _parse_server_version(value: Any, where: str) -> ServerVersion:
    """Validate a server identity object recorded from GET /version."""
    try:
        return ServerVersion.from_json(value)
    except ValueError as exc:
        raise ValueError(f"{where}: {exc}") from exc


def _parse_response_models(value: Any, where: str) -> dict[str, tuple[str, ...]]:
    """Validate the role-to-response-models map of a run header."""
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    models: dict[str, tuple[str, ...]] = {}
    for role, raw_models in value.items():
        item_where = f"{where}[{role!r}]"
        if not isinstance(role, str) or not role.strip():
            raise ValueError(f"{where}: role names must be non-empty strings")
        if not isinstance(raw_models, list) or not raw_models:
            raise ValueError(f"{item_where}: expected a non-empty list of model names")
        if not all(isinstance(model, str) and model.strip() for model in raw_models):
            raise ValueError(f"{item_where}: model names must be non-empty strings")
        if len(set(raw_models)) != len(raw_models):
            raise ValueError(f"{item_where}: model names must be distinct")
        if raw_models != sorted(raw_models):
            raise ValueError(f"{item_where}: model names must be in sorted order")
        models[role] = tuple(raw_models)
    return models


def _parse_run_kind(value: dict[str, Any], where: str) -> RunKind:
    """Read the header's kind, which a version-1 file does not have."""
    raw_kind = value.get("kind", RunKind.RETRIEVAL.value)
    try:
        return RunKind(raw_kind)
    except (TypeError, ValueError):
        choices = ", ".join(repr(item.value) for item in RunKind)
        raise ValueError(f"{where}: 'kind' must be one of {choices}, got {raw_kind!r}") from None


def _parse_answer_mode(value: dict[str, Any], where: str) -> AnswerMode:
    """Read the header's answer mode; a file written before it is a pipeline run."""
    if "mode" not in value:
        return AnswerMode.PIPELINE
    raw_mode = value["mode"]
    try:
        return AnswerMode(raw_mode)
    except (TypeError, ValueError):
        choices = ", ".join(repr(item.value) for item in AnswerMode)
        raise ValueError(f"{where}: 'mode' must be one of {choices}, got {raw_mode!r}") from None


def _parse_model_mode(value: dict[str, Any], where: str) -> ModelMode:
    """Read the header's model mode; a file written before it loads as unknown."""
    if "model_mode" not in value:
        return ModelMode.UNKNOWN
    raw_mode = value["model_mode"]
    try:
        return ModelMode(raw_mode)
    except (TypeError, ValueError):
        choices = ", ".join(repr(item.value) for item in ModelMode)
        raise ValueError(
            f"{where}: 'model_mode' must be one of {choices}, got {raw_mode!r}"
        ) from None


def _concurrency_field(value: dict[str, Any], where: str) -> int:
    """Return a run header's concurrency, which must be one a run can use."""
    concurrency = int_field(value, "concurrency", where)
    if not 1 <= concurrency <= MAX_CONCURRENCY:
        raise ValueError(
            f"{where}: 'concurrency' must be between 1 and {MAX_CONCURRENCY}, got {concurrency}"
        )
    return concurrency


def _top_k_field(value: dict[str, Any], where: str) -> int:
    """Return a run header's top_k, which must be one the metrics were built for."""
    top_k = int_field(value, "top_k", where)
    if not 10 <= top_k <= 100:
        raise ValueError(f"{where}: 'top_k' must be between 10 and 100, got {top_k}")
    return top_k


def _parse_config(value: Any, where: str) -> RetrievalConfig:
    """Validate the config object of a run header."""
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    check_fields(value, {"name", "techniques"}, where)
    name = string_field(value, "name", where)
    techniques = string_list_field(value, "techniques", where)
    if not techniques:
        raise ValueError(f"{where}: 'techniques' must not be empty")
    if len(set(techniques)) != len(techniques):
        raise ValueError(f"{where}: 'techniques' must not list a technique twice")
    if tuple(sorted(techniques)) != techniques:
        raise ValueError(f"{where}: 'techniques' must be in canonical (sorted) order")
    try:
        mode, _ = _split_mode_prefix(name)
    except ValueError as exc:
        raise ValueError(f"{where}: {exc}") from None
    expected = _config_name(mode, techniques)
    if name != expected:
        raise ValueError(f"{where}: 'name' must be the join of the techniques, {expected!r}")
    return RetrievalConfig(name=name, techniques=techniques, mode=mode)


def _parse_golden_set_ref(value: Any, where: str) -> GoldenSetRef:
    """Validate the golden_set object of a run header."""
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    check_fields(value, {"path", "sha256", "questions"}, where)
    return GoldenSetRef(
        path=string_field(value, "path", where),
        sha256=string_field(value, "sha256", where),
        questions=int_field(value, "questions", where),
    )


def _parse_manifest_ref(value: Any, where: str) -> ManifestRef:
    """Validate the manifest object of a run header."""
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    check_fields(value, {"path", "sha256"}, where)
    return ManifestRef(
        path=string_field(value, "path", where),
        sha256=string_field(value, "sha256", where),
    )


def _parse_question_record(
    value: dict[str, Any], where: str, kind: RunKind, mode: AnswerMode
) -> QuestionResult:
    """Validate one question line, which an answer run extends."""
    base_fields = {
        "schema_version",
        "type",
        "id",
        "slices",
        "status",
        "evidence",
        "retrieved",
        "trace",
        "metrics",
        "latency_ms",
        "error",
        "leakage",
    }
    answer_fields = {"answer", "citations", "finish_reason", "usage", "grades"}
    check_fields(
        value,
        base_fields | (answer_fields if kind is RunKind.ANSWER else set()),
        where,
        required={
            "schema_version",
            "type",
            "id",
            "slices",
            "status",
            "evidence",
            "retrieved",
            "trace",
            "metrics",
            "latency_ms",
        },
    )
    question_id = string_field(value, "id", where)
    slices = string_list_field(value, "slices", where)
    raw_status = value.get("status")
    try:
        status = QuestionStatus(raw_status)
    except (TypeError, ValueError):
        choices = ", ".join(repr(item.value) for item in QuestionStatus)
        raise ValueError(
            f"{where}: 'status' must be one of {choices}, got {raw_status!r}"
        ) from None
    evidence = string_list_field(value, "evidence", where)
    retrieved = _parse_retrieved(value.get("retrieved"), f"{where}: retrieved")
    trace = _parse_trace(value.get("trace"), f"{where}: trace")
    latency_ms = float_field(value, "latency_ms", where)
    error: str | None = None
    if "error" in value:
        error = string_field(value, "error", where)
    if status is QuestionStatus.ERROR and error is None:
        raise ValueError(f"{where}: an error record needs an 'error' message")
    if status is not QuestionStatus.ERROR and error is not None:
        raise ValueError(f"{where}: only an error record may carry 'error'")

    metrics_value = value.get("metrics")
    if status is QuestionStatus.SCORED:
        if metrics_value is None and kind is RunKind.ANSWER:
            if evidence:
                raise ValueError(f"{where}: a scored answer with evidence needs a 'metrics' object")
            # An answer run grades a question with no evidence; it just has no
            # retrieval metric to compute.
            metrics = None
        elif metrics_value is None and kind is RunKind.RETRIEVAL:
            if evidence:
                raise ValueError(
                    f"{where}: a scored retrieval question with evidence needs a 'metrics' object"
                )
            if "leakage" not in value:
                raise ValueError(
                    f"{where}: a scored retrieval question with no evidence needs 'leakage'"
                )
            # A forbidden question with no evidence is still asked for Leakage;
            # its retrieval metrics stay null, like a null query's.
            metrics = None
        else:
            metrics = _parse_question_metrics(metrics_value, f"{where}: metrics", mode)
    else:
        if metrics_value is not None:
            raise ValueError(
                f"{where}: metrics must be null unless status is {QuestionStatus.SCORED.value!r}"
            )
        metrics = None

    answer: str | None = None
    citations: tuple[Citation, ...] = ()
    finish_reason: str | None = None
    usage: Usage | None = None
    grades: dict[str, Grade] = {}
    leakage = parse_leakage(value.get("leakage"), f"{where}: leakage")
    if kind is RunKind.ANSWER:
        missing = sorted(answer_fields - set(value))
        if missing:
            raise ValueError(
                f"{where}: an answer question needs field(s): "
                + ", ".join(repr(name) for name in missing)
            )
        answer = optional_string_field(value, "answer", where)
        finish_reason = optional_string_field(value, "finish_reason", where)
        citations = _parse_citations(value.get("citations"), f"{where}: citations")
        usage = _parse_usage(value.get("usage"), f"{where}: usage")
        grades = _parse_grades(value.get("grades"), f"{where}: grades")
        if status is QuestionStatus.SCORED:
            if answer is None or finish_reason is None or usage is None:
                raise ValueError(
                    f"{where}: a scored answer needs 'answer', 'finish_reason' and 'usage'"
                )
        else:
            if answer is not None or finish_reason is not None or usage is not None:
                raise ValueError(
                    f"{where}: only a scored answer may carry 'answer', 'finish_reason' or 'usage'"
                )
            if citations or grades:
                raise ValueError(f"{where}: only a scored answer may carry 'citations' or 'grades'")

    return QuestionResult(
        id=question_id,
        slices=slices,
        status=status,
        evidence=evidence,
        retrieved=retrieved,
        trace=trace,
        metrics=metrics,
        latency_ms=latency_ms,
        error=error,
        answer=answer,
        citations=citations,
        finish_reason=finish_reason,
        usage=usage,
        grades=grades,
        leakage=leakage,
    )


def _parse_citations(value: Any, where: str) -> tuple[Citation, ...]:
    """Validate the citations list of an answer question line."""
    if not isinstance(value, list):
        raise ValueError(f"{where}: expected a list")
    citations = []
    for index, item in enumerate(value):
        item_where = f"{where}[{index}]"
        if not isinstance(item, dict):
            raise ValueError(f"{item_where}: expected a JSON object")
        check_fields(item, {"marker", "chunk_id", "document_id"}, item_where)
        citations.append(
            Citation(
                marker=int_field(item, "marker", item_where),
                chunk_id=string_field(item, "chunk_id", item_where),
                document_id=string_field(item, "document_id", item_where),
            )
        )
    return tuple(citations)


def _parse_usage(value: Any, where: str, *, allow_null: bool = True) -> Usage | None:
    """Validate a usage object on an answer question line or a trace step.

    An answer question's usage is null on a skipped or error question, while a
    trace step omits the field instead, so a trace passes ``allow_null=False``.
    """
    if value is None:
        if allow_null:
            return None
        raise ValueError(f"{where}: expected a JSON object")
    if not isinstance(value, dict):
        expected = "a JSON object or null" if allow_null else "a JSON object"
        raise ValueError(f"{where}: expected {expected}")
    check_fields(value, {"prompt_tokens", "completion_tokens", "total_tokens"}, where)
    return Usage(
        prompt_tokens=int_field(value, "prompt_tokens", where),
        completion_tokens=int_field(value, "completion_tokens", where),
        total_tokens=int_field(value, "total_tokens", where),
    )


def _parse_grades(value: Any, where: str) -> dict[str, Grade]:
    """Validate the Grader verdicts of an answer question line."""
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    grades = {}
    for name, item in value.items():
        item_where = f"{where}[{name!r}]"
        if not name.strip():
            raise ValueError(f"{where}: a Grader name must not be empty")
        if not isinstance(item, dict):
            raise ValueError(f"{item_where}: expected a JSON object")
        check_fields(item, {"score", "rationale", "status"}, item_where)
        raw_status = item.get("status")
        try:
            grade_status = GradeStatus(raw_status)
        except (TypeError, ValueError):
            choices = ", ".join(repr(choice.value) for choice in GradeStatus)
            raise ValueError(
                f"{item_where}: 'status' must be one of {choices}, got {raw_status!r}"
            ) from None
        score = optional_float_field(item, "score", item_where)
        rationale = string_field(item, "rationale", item_where)
        try:
            grades[name] = Grade(score=score, rationale=rationale, status=grade_status)
        except ValueError as exc:
            raise ValueError(f"{item_where}: {exc}") from exc
    return grades


def _parse_retrieved(value: Any, where: str) -> tuple[RetrievedRecord, ...]:
    """Validate the retrieved list of a question line."""
    if not isinstance(value, list):
        raise ValueError(f"{where}: expected a list")
    records: list[RetrievedRecord] = []
    for index, item in enumerate(value):
        item_where = f"{where}[{index}]"
        if not isinstance(item, dict):
            raise ValueError(f"{item_where}: expected a JSON object")
        check_fields(item, {"chunk_id", "document_id", "source_id", "score", "scores"}, item_where)
        source_id = item.get("source_id")
        if source_id is not None and not isinstance(source_id, str):
            raise ValueError(f"{item_where}: 'source_id' must be a string or null")
        records.append(
            RetrievedRecord(
                chunk_id=string_field(item, "chunk_id", item_where),
                document_id=string_field(item, "document_id", item_where),
                source_id=source_id,
                score=float_field(item, "score", item_where),
                scores=float_map_field(item, "scores", item_where),
            )
        )
    return tuple(records)


def _parse_trace(value: Any, where: str) -> tuple[TraceStep, ...]:
    """Validate the trace list of a question line."""
    if not isinstance(value, list):
        raise ValueError(f"{where}: expected a list")
    steps: list[TraceStep] = []
    for index, item in enumerate(value):
        item_where = f"{where}[{index}]"
        if not isinstance(item, dict):
            raise ValueError(f"{item_where}: expected a JSON object")
        check_fields(
            item,
            {
                "step",
                "technique",
                "duration_ms",
                "model",
                "candidates",
                "rewritten_query",
                "hypothetical",
                "queries",
                "query_index",
                "usage",
                "expanded",
                "summary",
                "compacted_turns",
                "tool",
                "response_model",
            },
            item_where,
            required={"step", "technique", "duration_ms"},
        )
        rewritten_query = None
        if "rewritten_query" in item:
            rewritten_query = string_field(item, "rewritten_query", item_where)
        hypothetical = None
        if "hypothetical" in item:
            hypothetical = string_field(item, "hypothetical", item_where)
        query_index = None
        if "query_index" in item:
            query_index = int_field(item, "query_index", item_where)
        usage = None
        if "usage" in item:
            usage = _parse_usage(item["usage"], f"{item_where}: usage", allow_null=False)
        summary = None
        if "summary" in item:
            summary = string_field(item, "summary", item_where)
        compacted_turns = None
        if "compacted_turns" in item:
            compacted_turns = int_field(item, "compacted_turns", item_where)
        steps.append(
            TraceStep(
                step=string_field(item, "step", item_where),
                technique=optional_string_field(item, "technique", item_where),
                duration_ms=int_field(item, "duration_ms", item_where),
                model=optional_string_field(item, "model", item_where),
                candidates=optional_int_field(item, "candidates", item_where),
                rewritten_query=rewritten_query,
                hypothetical=hypothetical,
                queries=_parse_optional_objects(
                    item,
                    "queries",
                    item_where,
                    {"query", "chunk_ids"},
                    _parse_query_evidence,
                ),
                query_index=query_index,
                usage=usage,
                expanded=_parse_optional_objects(
                    item,
                    "expanded",
                    item_where,
                    {"chunk_id", "parent_chunk_id", "matched_chunk_ids"},
                    _parse_parent_expansion,
                ),
                summary=summary,
                compacted_turns=compacted_turns,
                tool=optional_string_field(item, "tool", item_where),
                response_model=optional_string_field(item, "response_model", item_where),
            )
        )
    return tuple(steps)


def _parse_optional_objects[T](
    value: dict[str, Any],
    name: str,
    where: str,
    allowed: set[str],
    parse: Callable[[dict[str, Any], str], T],
) -> tuple[T, ...] | None:
    """Validate an optional list of objects on a trace step."""
    if name not in value:
        return None
    items = value[name]
    if not isinstance(items, list):
        raise ValueError(f"{where}: {name!r} must be a list")
    parsed: list[T] = []
    for index, item in enumerate(items):
        item_where = f"{where}: {name}[{index}]"
        if not isinstance(item, dict):
            raise ValueError(f"{item_where}: expected a JSON object")
        check_fields(item, allowed, item_where)
        parsed.append(parse(item, item_where))
    return tuple(parsed)


def _parse_query_evidence(item: dict[str, Any], where: str) -> QueryEvidence:
    """Validate one queries entry of a trace step."""
    return QueryEvidence(
        query=string_field(item, "query", where),
        chunk_ids=string_list_field(item, "chunk_ids", where),
    )


def _parse_parent_expansion(item: dict[str, Any], where: str) -> ParentExpansion:
    """Validate one expanded entry of a trace step."""
    parent_chunk_id = item["parent_chunk_id"]
    if parent_chunk_id is not None and not isinstance(parent_chunk_id, str):
        raise ValueError(f"{where}: 'parent_chunk_id' must be a string or null")
    return ParentExpansion(
        chunk_id=string_field(item, "chunk_id", where),
        parent_chunk_id=parent_chunk_id,
        matched_chunk_ids=string_list_field(item, "matched_chunk_ids", where),
    )


def _parse_question_metrics(value: Any, where: str, mode: AnswerMode) -> QuestionMetrics:
    """Validate the metrics object of a scored question for its answer mode."""
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    if mode is AnswerMode.AGENT:
        check_fields(value, set(AGENT_METRIC_NAMES), where)
        return QuestionMetrics(recall_all=float_field(value, RECALL_ALL, where))
    check_fields(value, set(METRIC_NAMES), where)
    return QuestionMetrics(
        recall_at_5=float_field(value, RECALL_5, where),
        recall_at_10=float_field(value, RECALL_10, where),
        mrr=float_field(value, MRR, where),
        ndcg_at_10=float_field(value, NDCG_10, where),
    )


def _parse_summary_record(
    value: dict[str, Any], where: str, kind: RunKind, mode: AnswerMode
) -> tuple[RunSummary, str]:
    """Validate the summary line and return it with its finished_at."""
    check_fields(
        value,
        {
            "schema_version",
            "type",
            "metrics",
            "counts",
            "latency_ms",
            "grades",
            "finished_at",
            "leakage",
        },
        where,
        required={"schema_version", "type", "metrics", "counts", "latency_ms", "finished_at"},
    )
    if kind is RunKind.RETRIEVAL and "grades" in value:
        raise ValueError(f"{where}: only an answer run may carry 'grades'")
    metrics = value.get("metrics")
    if not isinstance(metrics, dict):
        raise ValueError(f"{where}: 'metrics' must be a JSON object")
    metric_names = AGENT_METRIC_NAMES if mode is AnswerMode.AGENT else METRIC_NAMES
    check_fields(metrics, set(metric_names), f"{where}: metrics")
    counts = value.get("counts")
    if not isinstance(counts, dict):
        raise ValueError(f"{where}: 'counts' must be a JSON object")
    check_fields(counts, {status.value for status in QuestionStatus}, f"{where}: counts")
    latency = value.get("latency_ms")
    if not isinstance(latency, dict):
        raise ValueError(f"{where}: 'latency_ms' must be a JSON object")
    check_fields(latency, {"p50", "p95"}, f"{where}: latency_ms")
    finished_at = string_field(value, "finished_at", where)
    if mode is AnswerMode.AGENT:
        recall_at_5 = recall_at_10 = mrr = ndcg_at_10 = None
        recall_all = optional_float_field(metrics, RECALL_ALL, where)
    else:
        recall_at_5 = optional_float_field(metrics, RECALL_5, where)
        recall_at_10 = optional_float_field(metrics, RECALL_10, where)
        mrr = optional_float_field(metrics, MRR, where)
        ndcg_at_10 = optional_float_field(metrics, NDCG_10, where)
        recall_all = None
    leakage = LeakageSummary.from_json(value.get("leakage"), f"{where}: leakage")
    summary = RunSummary(
        recall_at_5=recall_at_5,
        recall_at_10=recall_at_10,
        mrr=mrr,
        ndcg_at_10=ndcg_at_10,
        recall_all=recall_all,
        scored=int_field(counts, "scored", where),
        skipped=int_field(counts, "skipped", where),
        error=int_field(counts, "error", where),
        latency_p50=optional_float_field(latency, "p50", where),
        latency_p95=optional_float_field(latency, "p95", where),
        grades=_parse_grade_summaries(value.get("grades", {}), f"{where}: grades"),
        leakage=leakage,
    )
    if min(summary.scored, summary.skipped, summary.error) < 0:
        raise ValueError(f"{where}: counts must not be negative")
    return summary, finished_at


def _parse_grade_summaries(value: Any, where: str) -> dict[str, GradeSummary]:
    """Validate the per-Grader summary object."""
    if not isinstance(value, dict):
        raise ValueError(f"{where}: expected a JSON object")
    summaries = {}
    for name, item in value.items():
        item_where = f"{where}[{name!r}]"
        if not name.strip():
            raise ValueError(f"{where}: a Grader name must not be empty")
        if not isinstance(item, dict):
            raise ValueError(f"{item_where}: expected a JSON object")
        check_fields(
            item,
            {"mean", "ok", "grader_error", "not_applicable"},
            item_where,
            required={"mean", "ok", "grader_error"},
        )
        ok = int_field(item, "ok", item_where)
        grader_error = int_field(item, "grader_error", item_where)
        # Version-2 files written before the not_applicable status existed carry no count.
        not_applicable = (
            int_field(item, "not_applicable", item_where) if "not_applicable" in item else 0
        )
        if ok < 0 or grader_error < 0 or not_applicable < 0:
            raise ValueError(f"{item_where}: counts must not be negative")
        summaries[name] = GradeSummary(
            mean=optional_float_field(item, "mean", item_where),
            ok=ok,
            grader_error=grader_error,
            not_applicable=not_applicable,
        )
    return summaries
