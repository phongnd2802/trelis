"""An OpenAI-compatible record/replay proxy for model calls (ADR-0001).

The Go service has no cache and knows nothing about this proxy: to it the
proxy is just another provider. Every role posts to ``{base_url}/chat/
completions``, ``/responses``, ``/embeddings`` or ``/rerank``, so the proxy
routes by the first path segment and one port can serve every role:

    TRELIS_MODELS_EMBEDDING_BASE_URL=http://127.0.0.1:4100/embedding

A call is keyed by the role, the path after it and the normalised request
body, never by a header, so the same question costs money once. Fixtures are
plain JSON under ``<fixtures-dir>/<role>/<key[:2]>/<key>.json`` and hold the
response bytes base64-encoded. A streamed answer is stored as the chunks the
proxy read from the socket, in order: TCP may merge the provider's writes, so
the entries need not match those writes one-for-one, but the concatenated
bytes, their order and the ``usage`` inside them survive replay exactly.
"""

from __future__ import annotations

import base64
import binascii
import hashlib
import json
import math
import os
import re
import sys
import tempfile
import threading
from collections import Counter
from collections.abc import Iterable, Sequence
from dataclasses import dataclass, field
from datetime import UTC, datetime
from enum import StrEnum
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, BinaryIO
from urllib.parse import urlsplit

import httpx

from ._fields import non_negative_int

SCHEMA_VERSION = 1
"""The fixture document layout this build reads and writes."""

DEFAULT_FAKE_DIMENSIONS = 64
"""The vector length a fake embedding role answers with unless told otherwise."""

FAKE_ROLES = frozenset({"embedding"})
"""The roles a fake answer is implemented for; only embedding answers fake requests."""

UPSTREAM_TIMEOUT = 300.0
"""Seconds one paid model call may take; a long answer must not be cut off."""

_CHUNKED_DRAIN_LIMIT = 1024 * 1024
"""The most bytes the drain reads from a rejected chunked request, framing
and chunk data together.

The drain exists so the client can finish writing before the proxy closes;
a body over this limit is answered without being read, which may race the
client's last write. The limit is checked after a whole size or trailer line
(up to ``_CHUNK_LINE_LIMIT``) has been read, so that line can take the total
past the limit before the drain stops.
"""

_CHUNK_LINE_LIMIT = 8 * 1024
"""The longest chunk-size or trailer line the drain reads before giving up."""

_ROLE_RE = re.compile(r"[a-z]+")
_CHUNK_SIZE_RE = re.compile(rb"[0-9A-Fa-f]+")
_FORWARDED_HEADERS = ("Authorization", "Content-Type", "Accept")
"""The request headers the proxy copies upstream. Hop-by-hop ones never go."""

_DROPPED_RESPONSE_HEADERS = frozenset(
    {
        "connection",
        "keep-alive",
        "transfer-encoding",
        "te",
        "trailer",
        "upgrade",
        "content-length",
        "content-encoding",
    }
)
"""Response headers the proxy never copies: hop-by-hop ones, the framing it
rewrites, and Content-Encoding because bodies are stored decoded. ``Proxy-*``
headers are dropped too."""


class ProxyMode(StrEnum):
    """How the proxy answers one model call."""

    RECORD = "record"
    REPLAY = "replay"
    PASSTHROUGH = "passthrough"


class FixtureError(RuntimeError):
    """A fixture could not be read, written or understood."""


@dataclass(frozen=True)
class RecordedResponse:
    """The upstream answer a fixture replays, byte for byte."""

    status: int
    content_type: str
    stream: bool
    chunks: tuple[bytes, ...]

    def to_json(self) -> dict[str, Any]:
        """Render the response as the fixture document's ``response`` field."""
        return {
            "status": self.status,
            "content_type": self.content_type,
            "stream": self.stream,
            "chunks_b64": [base64.b64encode(chunk).decode("ascii") for chunk in self.chunks],
        }

    @classmethod
    def from_json(cls, value: Any) -> RecordedResponse:
        """Read one fixture's ``response`` field, rejecting a malformed one."""
        if not isinstance(value, dict):
            raise FixtureError("response must be a JSON object")
        status = value.get("status")
        if not isinstance(status, int) or isinstance(status, bool):
            raise FixtureError("response.status must be an integer")
        content_type = value.get("content_type")
        if not isinstance(content_type, str):
            raise FixtureError("response.content_type must be a string")
        stream = value.get("stream")
        if not isinstance(stream, bool):
            raise FixtureError("response.stream must be a boolean")
        chunks = value.get("chunks_b64")
        if not isinstance(chunks, list) or not all(isinstance(chunk, str) for chunk in chunks):
            raise FixtureError("response.chunks_b64 must be a list of strings")
        decoded: list[bytes] = []
        for chunk in chunks:
            try:
                decoded.append(base64.b64decode(chunk, validate=True))
            except (binascii.Error, ValueError) as exc:
                raise FixtureError(f"response.chunks_b64 holds invalid base64: {exc}") from exc
        return cls(
            status=status,
            content_type=content_type,
            stream=stream,
            chunks=tuple(decoded),
        )


@dataclass(frozen=True)
class Fixture:
    """One recorded model call and the answer replayed for it."""

    key: str
    role: str
    path: str
    request: Any
    response: RecordedResponse
    recorded_at: str

    def to_json(self) -> dict[str, Any]:
        """Render the fixture document written to disk."""
        return {
            "schema_version": SCHEMA_VERSION,
            "key": self.key,
            "role": self.role,
            "path": self.path,
            "request": self.request,
            "response": self.response.to_json(),
            "recorded_at": self.recorded_at,
        }

    @classmethod
    def from_json(cls, value: Any) -> Fixture:
        """Read one fixture document, rejecting a malformed one."""
        if not isinstance(value, dict):
            raise FixtureError("fixture must be a JSON object")
        schema_version = value.get("schema_version")
        if schema_version != SCHEMA_VERSION:
            raise FixtureError(
                f"unsupported fixture schema_version {schema_version!r}; want {SCHEMA_VERSION}"
            )
        fields: dict[str, str] = {}
        for name in ("key", "role", "path", "recorded_at"):
            field_value = value.get(name)
            if not isinstance(field_value, str):
                raise FixtureError(f"fixture {name} must be a string")
            fields[name] = field_value
        response = RecordedResponse.from_json(value.get("response"))
        return cls(
            key=fields["key"],
            role=fields["role"],
            path=fields["path"],
            request=value.get("request"),
            response=response,
            recorded_at=fields["recorded_at"],
        )


def normalize_body(body: bytes) -> bytes:
    """Return a request body in the form the fixture key hashes.

    A JSON body is re-serialised with sorted keys and no insignificant
    whitespace, so a provider reordering an object or formatting it
    differently does not change the key. Anything that is not JSON is kept
    exactly as the bytes arrived.
    """
    try:
        value = json.loads(body)
    except (UnicodeDecodeError, json.JSONDecodeError):
        return body
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=False).encode(
        "utf-8"
    )


def fixture_key(role: str, path: str, body: bytes) -> str:
    """The hex sha256 naming one call: role, path after the role, body.

    Role and path cannot contain a newline, so framing them with newlines
    makes the three parts unambiguous without adding a length prefix.
    """
    framed = b"\n".join((role.encode("utf-8"), path.encode("utf-8"), normalize_body(body)))
    return hashlib.sha256(framed).hexdigest()


def _request_document(body: bytes) -> Any:
    """The request body as stored in a fixture: JSON, or base64 when it is not."""
    try:
        return json.loads(body)
    except (UnicodeDecodeError, json.JSONDecodeError):
        return {"raw_b64": base64.b64encode(body).decode("ascii")}


def _request_model(request: Any) -> str | None:
    """The ``model`` a request names, when it is a JSON object that names one."""
    if isinstance(request, dict):
        model = request.get("model")
        if isinstance(model, str):
            return model
    return None


def _json_document(payload: bytes) -> Any:
    """Decode one JSON payload, or return None when it is not JSON."""
    try:
        return json.loads(payload)
    except (UnicodeDecodeError, json.JSONDecodeError):
        return None


def _usage_from_document(document: Any) -> tuple[int | None, int | None]:
    """Read ``prompt_tokens`` and ``total_tokens`` from one JSON answer."""
    if not isinstance(document, dict):
        return None, None
    usage = document.get("usage")
    if not isinstance(usage, dict):
        return None, None
    return non_negative_int(usage.get("prompt_tokens")), non_negative_int(usage.get("total_tokens"))


def usage_from_payload(payload: bytes) -> tuple[int | None, int | None]:
    """Read a response's token usage from a JSON or SSE body.

    An SSE answer's final data event carries the usage; a non-SSE body is a
    single JSON document. A response with no usage (an error, a rerank answer,
    or a fake role that omitted it) yields nulls.
    """
    document = _json_document(payload)
    if document is not None:
        return _usage_from_document(document)
    tokens: tuple[int | None, int | None] = (None, None)
    for line in payload.splitlines():
        if not line.startswith(b"data:"):
            continue
        data = line[len(b"data:") :].strip()
        if not data or data == b"[DONE]":
            continue
        event = _json_document(data)
        if event is not None:
            found = _usage_from_document(event)
            if found != (None, None):
                tokens = found
    return tokens


class UsageLog:
    """Append one JSON line per answered model call, for per-variant cost."""

    def __init__(self, path: Path | None):
        self.path = None if path is None else Path(path)
        self._lock = threading.Lock()

    def record(self, role: str, model: str | None, payload: bytes) -> None:
        """Append one call's usage; a response without usage writes nulls."""
        if self.path is None:
            return
        prompt_tokens, total_tokens = usage_from_payload(payload)
        line = json.dumps(
            {
                "role": role,
                "model": model,
                "prompt_tokens": prompt_tokens,
                "total_tokens": total_tokens,
            },
            ensure_ascii=False,
            separators=(",", ":"),
        )
        try:
            self.path.parent.mkdir(parents=True, exist_ok=True)
            with self._lock, self.path.open("a", encoding="utf-8") as handle:
                handle.write(line + "\n")
        except OSError as exc:
            # The answer already reached Trelis; a missing usage line must not
            # fail a model call that was paid for.
            print(f"proxy: cannot append usage to {self.path}: {exc}", file=sys.stderr)


def fake_embedding_vector(text: str, dimensions: int) -> list[float]:
    """A deterministic unit vector for one input text.

    SHA-256 chained with a counter fills the vector, so it depends on the text
    alone and is identical in every process. The role and the request's model
    are deliberately not inputs: the fake replaces a provider, not a model.
    """
    if dimensions < 1:
        raise ValueError("fake embedding dimensions must be at least 1")
    seed = hashlib.sha256(text.encode("utf-8")).digest()
    raw = b""
    counter = 0
    while len(raw) < dimensions * 4:
        raw += hashlib.sha256(seed + counter.to_bytes(4, "big")).digest()
        counter += 1
    values = [
        int.from_bytes(raw[offset : offset + 4], "big") / 2**31 - 1
        for offset in range(0, dimensions * 4, 4)
    ]
    norm = math.sqrt(sum(value * value for value in values))
    if norm == 0:
        values[0] = 1.0
        norm = 1.0
    return [value / norm for value in values]


def _fake_inputs(request: Any) -> list[str] | None:
    """The texts a fake embeddings request asks for, or None when it is malformed."""
    if not isinstance(request, dict):
        return None
    value = request.get("input")
    if isinstance(value, str):
        return [value]
    if isinstance(value, list) and all(isinstance(item, str) for item in value):
        return list(value)
    return None


def fake_embeddings_body(
    inputs: Sequence[str], model: str | None, dimensions: int
) -> dict[str, Any]:
    """The OpenAI-compatible reply a fake embeddings role sends."""
    tokens = sum(len(text.split()) for text in inputs)
    body: dict[str, Any] = {
        "object": "list",
        "data": [
            {
                "object": "embedding",
                "embedding": fake_embedding_vector(text, dimensions),
                "index": index,
            }
            for index, text in enumerate(inputs)
        ],
        "usage": {"prompt_tokens": tokens, "total_tokens": tokens},
    }
    if model is not None:
        body["model"] = model
    return body


def _utc_now() -> str:
    """The current UTC time in the fixture's timestamp format."""
    return datetime.now(UTC).isoformat(timespec="seconds").replace("+00:00", "Z")


def _read_fixture(path: Path) -> Fixture | None:
    """Read one fixture document, or None when the file is not there."""
    try:
        text = path.read_text(encoding="utf-8")
    except FileNotFoundError:
        return None
    except OSError as exc:
        raise FixtureError(f"cannot read fixture {path}: {exc}") from exc
    try:
        document = json.loads(text)
    except json.JSONDecodeError as exc:
        raise FixtureError(f"{path} is not valid JSON: {exc}") from exc
    return Fixture.from_json(document)


@dataclass(frozen=True)
class ModelCount:
    """How many fixtures one role holds for one request model."""

    role: str
    model: str | None
    count: int


class FixtureStore:
    """The fixture tree: one JSON file per recorded call, plus a miss log."""

    def __init__(self, root: Path):
        self.root = Path(root)
        self._miss_lock = threading.Lock()

    def path_for(self, role: str, key: str) -> Path:
        """The file one fixture lives in."""
        return self.root / role / key[:2] / f"{key}.json"

    def load(self, role: str, key: str) -> Fixture | None:
        """Read one fixture, or None when it was never recorded."""
        path = self.path_for(role, key)
        fixture = _read_fixture(path)
        if fixture is None:
            return None
        if fixture.role != role:
            raise FixtureError(f"{path} holds role {fixture.role}, not {role}")
        if fixture.key != key:
            raise FixtureError(f"{path} holds key {fixture.key}, not {key}")
        return fixture

    def save(self, fixture: Fixture) -> Path:
        """Write one fixture atomically, so a threaded reader never sees half."""
        path = self.path_for(fixture.role, fixture.key)
        try:
            path.parent.mkdir(parents=True, exist_ok=True)
            text = json.dumps(fixture.to_json(), ensure_ascii=False, indent=2) + "\n"
            descriptor, temporary = tempfile.mkstemp(
                prefix=f".{fixture.key}.", suffix=".tmp", dir=path.parent
            )
            os.close(descriptor)
            try:
                with open(temporary, "w", encoding="utf-8") as handle:
                    handle.write(text)
                os.replace(temporary, path)
            finally:
                try:
                    os.unlink(temporary)
                except FileNotFoundError:
                    pass
        except OSError as exc:
            raise FixtureError(f"cannot save fixture {path}: {exc}") from exc
        return path

    def record_miss(self, role: str, path: str, key: str, request: Any) -> Path:
        """Append one replay miss to ``misses.jsonl`` so its request is visible."""
        miss_path = self.root / "misses.jsonl"
        line = json.dumps(
            {
                "recorded_at": _utc_now(),
                "key": key,
                "role": role,
                "path": path,
                "request": request,
            },
            ensure_ascii=False,
            separators=(",", ":"),
        )
        try:
            self.root.mkdir(parents=True, exist_ok=True)
            with self._miss_lock, miss_path.open("a", encoding="utf-8") as handle:
                handle.write(line + "\n")
        except OSError as exc:
            raise FixtureError(f"cannot record miss in {miss_path}: {exc}") from exc
        return miss_path

    def roles(self) -> tuple[str, ...]:
        """The role directories present, which is how replay knows its roles."""
        try:
            entries = list(self.root.iterdir())
        except FileNotFoundError:
            return ()
        except OSError as exc:
            raise FixtureError(f"cannot list fixtures in {self.root}: {exc}") from exc
        return tuple(
            sorted(
                entry.name for entry in entries if entry.is_dir() and _ROLE_RE.fullmatch(entry.name)
            )
        )

    def model_counts(self) -> tuple[ModelCount, ...]:
        """The fixtures each role holds, counted per request model.

        The model is the one stored in the fixture's request, so a role whose
        provider model changed shows one entry per model. A fixture whose
        request names no model (a non-JSON body, or JSON without one) is
        counted with ``model=None``.
        """
        counts: Counter[tuple[str, str | None]] = Counter()
        for role in self.roles():
            for path in sorted((self.root / role).glob("*/*.json")):
                fixture = _read_fixture(path)
                if fixture is None:
                    continue
                if fixture.role != role:
                    raise FixtureError(f"{path} holds role {fixture.role}, not {role}")
                if fixture.key != path.stem:
                    raise FixtureError(f"{path} holds key {fixture.key}, not {path.stem}")
                if self.path_for(role, fixture.key) != path:
                    raise FixtureError(
                        f"{path} is stored under shard {path.parent.name}, "
                        f"expected shard {fixture.key[:2]}"
                    )
                counts[(role, _request_model(fixture.request))] += 1
        ordered = sorted(
            counts.items(),
            key=lambda item: (item[0][0], item[0][1] is None, item[0][1] or ""),
        )
        return tuple(ModelCount(role, model, count) for (role, model), count in ordered)


@dataclass(frozen=True)
class ProxyConfig:
    """Everything one proxy run needs: its mode, fixture tree, upstreams and fakes."""

    mode: ProxyMode
    fixtures_dir: Path
    upstreams: dict[str, str] = field(default_factory=dict)
    fakes: frozenset[str] = frozenset()
    fake_dimensions: int = DEFAULT_FAKE_DIMENSIONS
    usage_log: Path | None = None

    def __post_init__(self) -> None:
        object.__setattr__(self, "mode", ProxyMode(self.mode))
        object.__setattr__(self, "fixtures_dir", Path(self.fixtures_dir))
        object.__setattr__(self, "upstreams", dict(self.upstreams))
        object.__setattr__(self, "fakes", parse_fakes(tuple(self.fakes)))
        if self.usage_log is not None:
            object.__setattr__(self, "usage_log", Path(self.usage_log))
        overlap = self.fakes & set(self.upstreams)
        if overlap:
            role = sorted(overlap)[0]
            raise ValueError(
                f"--fake {role} cannot also name an --upstream: the fake embedding role "
                "answers without one"
            )
        if self.fake_dimensions < 1:
            raise ValueError(f"--fake-dimensions must be at least 1, got {self.fake_dimensions}")
        if self.mode is not ProxyMode.REPLAY and not self.upstreams:
            raise ValueError(f"{self.mode.value} mode needs at least one --upstream")


def parse_upstreams(values: Sequence[str]) -> dict[str, str]:
    """Parse repeated ``ROLE=URL`` flags into the map a ProxyConfig takes.

    A role is lower-case letters only and may be named once; a URL must be
    http(s) and a base (no query or fragment), because the request path is
    appended to it. A query would also be a place for a key to leak into
    shell history and logs, so it is refused rather than silently dropped.
    """
    upstreams: dict[str, str] = {}
    for value in values:
        role, separator, url = value.partition("=")
        if not separator:
            raise ValueError(f"--upstream must be ROLE=URL, got {value!r}")
        if not _ROLE_RE.fullmatch(role):
            raise ValueError(f"--upstream role {role!r} must match [a-z]+, e.g. embedding=...")
        if role in upstreams:
            raise ValueError(f"--upstream role {role!r} was given more than once")
        parsed = urlsplit(url)
        if parsed.scheme not in ("http", "https") or not parsed.netloc:
            raise ValueError(f"--upstream {role} URL {url!r} must be an http(s) URL")
        if parsed.username is not None or parsed.password is not None:
            raise ValueError(
                f"--upstream {role} URL must not embed credentials; pass the key through "
                f"TRELIS_MODELS_{role.upper()}_API_KEY"
            )
        if parsed.query or parsed.fragment:
            raise ValueError(
                f"--upstream {role} URL must not carry a query or fragment; got {url!r}"
            )
        upstreams[role] = url.rstrip("/")
    return upstreams


def parse_fakes(values: Sequence[str]) -> frozenset[str]:
    """Parse repeated ``--fake ROLE`` flags into the roles a fake answers.

    Only embedding has a fake answer: it is answered locally and never
    recorded, so it needs no provider. The role may be named once.
    """
    fakes: set[str] = set()
    for role in values:
        if role not in FAKE_ROLES:
            raise ValueError(
                f"--fake role {role!r} is not supported; only embedding answers fake requests"
            )
        if role in fakes:
            raise ValueError(f"--fake role {role!r} was given more than once")
        fakes.add(role)
    return frozenset(fakes)


def parse_listen(value: str) -> tuple[str, int]:
    """Split ``HOST:PORT`` into the address ``serve`` binds."""
    host, separator, port_text = value.rpartition(":")
    if not separator or not host:
        raise ValueError(f"--listen must be HOST:PORT, got {value!r}")
    if host.startswith("[") and host.endswith("]"):
        host = host[1:-1]
    try:
        port = int(port_text)
    except ValueError as exc:
        raise ValueError(f"--listen port {port_text!r} is not a number") from exc
    if not 0 <= port <= 65535:
        raise ValueError(f"--listen port {port} must be between 0 and 65535")
    return host, port


def base_url_lines(host: str, port: int, roles: Iterable[str]) -> list[str]:
    """The ``TRELIS_MODELS_<ROLE>_BASE_URL`` lines a developer copies."""
    return [
        f"TRELIS_MODELS_{role.upper()}_BASE_URL=http://{host}:{port}/{role}"
        for role in sorted(roles)
    ]


def serve(
    config: ProxyConfig,
    host: str,
    port: int,
    *,
    client: httpx.Client | None = None,
) -> ThreadingHTTPServer:
    """Bind a proxy server and return it; the caller runs ``serve_forever``.

    Passing port 0 binds a free port, which is how tests start the proxy.
    ``client`` lets a caller share one upstream connection pool; without it
    the server builds and owns its own client and closes it with the socket.
    """
    store = FixtureStore(config.fixtures_dir)
    owns_client = client is None
    if client is None:
        client = httpx.Client(timeout=UPSTREAM_TIMEOUT)
    return _ProxyServer(
        (host, port), config, store, client, owns_client, UsageLog(config.usage_log)
    )


def _error(message: str, kind: str) -> dict[str, Any]:
    """The JSON error body every proxy-generated answer uses."""
    return {"error": {"message": message, "type": kind}}


class _BadRequest(Exception):
    """The request cannot be read as an HTTP body the proxy understands.

    ``chunked`` marks a body refused for its transfer framing: it can still be
    drained to its terminator before the answer, so the client's last write
    does not race the close.
    """

    def __init__(self, message: str, *, chunked: bool = False) -> None:
        super().__init__(message)
        self.chunked = chunked


class _ProxyServer(ThreadingHTTPServer):
    """A threaded HTTP server carrying the proxy's shared state."""

    daemon_threads = True

    def __init__(
        self,
        address: tuple[str, int],
        config: ProxyConfig,
        store: FixtureStore,
        client: httpx.Client,
        owns_client: bool,
        usage: UsageLog,
    ):
        # socketserver calls server_close() when the bind fails, before
        # __init__ returns, so server_close must find every attribute.
        self.config = config
        self.store = store
        self.client = client
        self.owns_client = owns_client
        self.usage = usage
        super().__init__(address, _ProxyHandler)

    def server_close(self) -> None:
        """Close the listening socket and the upstream client this server owns."""
        super().server_close()
        if self.owns_client:
            self.client.close()


class _ProxyHandler(BaseHTTPRequestHandler):
    """Routes one model call to a fixture, an upstream, or a replay miss."""

    protocol_version = "HTTP/1.1"

    def do_POST(self) -> None:
        try:
            self._proxy_post()
        except (BrokenPipeError, ConnectionResetError):
            self.close_connection = True

    def do_GET(self) -> None:
        self._method_not_allowed()

    do_PUT = do_GET
    do_PATCH = do_GET
    do_DELETE = do_GET
    do_HEAD = do_GET
    do_OPTIONS = do_GET

    def _proxy_post(self) -> None:
        config = self.server.config
        try:
            body = self._read_body()
        except _BadRequest as exc:
            self._reject_unread_body(exc)
            self._send_json(400, _error(str(exc), "bad_request"))
            return
        role, path = _split_role(self.path)
        if not self._accepts_role(role):
            configured = ", ".join(sorted(self._configured_roles())) or "(none)"
            self._send_json(
                404,
                _error(
                    f"unknown role {role!r}; configured roles: {configured}",
                    "unknown_role",
                ),
            )
            return
        if role in config.fakes:
            self._fake_embeddings(path, body)
            return

        key = fixture_key(role, path, body)
        request = _request_document(body)
        if config.mode is not ProxyMode.PASSTHROUGH:
            try:
                fixture = self.server.store.load(role, key)
            except FixtureError as exc:
                print(f"proxy: {exc}", file=sys.stderr)
                self._send_json(500, _error(str(exc), "fixture_error"))
                return
            if fixture is not None:
                self._send_fixture(fixture, request)
                return
        if config.mode is ProxyMode.REPLAY:
            self._replay_miss(role, path, key, request)
            return
        self._forward(role, path, key, body, request, save=config.mode is ProxyMode.RECORD)

    def _accepts_role(self, role: str) -> bool:
        """Whether this role can be routed in the current mode.

        The fake embedding role is answered locally, so it needs no upstream.
        Replay has no upstreams to name roles, so any other role shaped like
        one is routed and simply misses when no fixture exists; record and
        passthrough need a ``--upstream`` before they can answer at all.
        """
        if not _ROLE_RE.fullmatch(role):
            return False
        if role in self.server.config.fakes:
            return True
        if self.server.config.mode is ProxyMode.REPLAY:
            return True
        return role in self.server.config.upstreams

    def _configured_roles(self) -> set[str]:
        """The roles named in the error for an unknown role."""
        config = self.server.config
        if config.mode is ProxyMode.REPLAY:
            return set(self.server.store.roles()) | set(config.upstreams) | set(config.fakes)
        return set(config.upstreams) | set(config.fakes)

    def _fake_embeddings(self, path: str, body: bytes) -> None:
        """Answer the fake embedding role's embeddings request without a fixture or miss."""
        if path.split("?", 1)[0] != "/embeddings":
            self._send_json(
                404,
                _error("the fake embedding role answers only /embeddings", "not_found"),
            )
            return
        try:
            request = json.loads(body)
        except (UnicodeDecodeError, json.JSONDecodeError):
            request = None
        inputs = _fake_inputs(request)
        if inputs is None:
            self._send_json(
                400,
                _error(
                    "a fake embeddings request needs a JSON body with 'input' as a "
                    "string or a list of strings",
                    "bad_request",
                ),
            )
            return
        body = fake_embeddings_body(
            inputs,
            _request_model(request),
            self.server.config.fake_dimensions,
        )
        self.server.usage.record(
            "embedding",
            _request_model(request),
            json.dumps(body, ensure_ascii=False).encode("utf-8"),
        )
        self._send_json(200, body)

    def _body_length(self) -> int:
        """The request body's length, refusing framing the proxy cannot read."""
        transfer_encoding = self.headers.get("Transfer-Encoding", "").strip().lower()
        if transfer_encoding not in ("", "identity"):
            raise _BadRequest(
                "chunked request bodies are not supported; send Content-Length",
                chunked=transfer_encoding.split(",")[-1].strip() == "chunked",
            )
        length_text = self.headers.get("Content-Length", "0").strip() or "0"
        try:
            length = int(length_text)
        except ValueError as exc:
            raise _BadRequest(f"invalid Content-Length {length_text!r}") from exc
        if length < 0:
            raise _BadRequest(f"invalid Content-Length {length}")
        return length

    def _read_body(self) -> bytes:
        length = self._body_length()
        if length == 0:
            return b""
        body = self.rfile.read(length)
        if len(body) != length:
            raise _BadRequest(f"request body ended after {len(body)} of {length} bytes")
        return body

    def _reject_unread_body(self, exc: _BadRequest) -> None:
        """Drain a rejected chunked body, then close before answering 400 or 405.

        Answering a body the proxy never read can close the socket while the
        client is still writing it. Only a chunked body is self-delimiting,
        so only it can be drained to its terminator first; any other rejected
        body stays unread and the close may race that write.
        """
        if exc.chunked:
            _drain_chunked(self.rfile)
        self.close_connection = True

    def _replay_miss(self, role: str, path: str, key: str, request: Any) -> None:
        model = _request_model(request) or "<none>"
        print(
            f"replay miss: role={role} path={path} key={key} model={model}",
            file=sys.stderr,
        )
        try:
            self.server.store.record_miss(role, path, key, request)
        except FixtureError as exc:
            print(f"proxy: {exc}", file=sys.stderr)
        message = (
            f"replay miss: no fixture for {role} {path} (key {key}); re-record with --mode record"
        )
        self._send_json(
            404,
            {"error": {"message": message, "type": "replay_miss", "key": key}},
        )

    def _send_fixture(self, fixture: Fixture, request: Any) -> None:
        response = fixture.response
        self.server.usage.record(
            fixture.role,
            _request_model(request),
            b"".join(response.chunks),
        )
        if response.stream:
            self.send_response(response.status)
            self.send_header("Content-Type", response.content_type)
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            for chunk in response.chunks:
                self._write_chunk(chunk)
            self._end_chunks()
            return
        self._send_answer(
            response.status,
            [("Content-Type", response.content_type)],
            b"".join(response.chunks),
        )

    def _forward(
        self,
        role: str,
        path: str,
        key: str,
        body: bytes,
        request: Any,
        *,
        save: bool,
    ) -> None:
        url = f"{self.server.config.upstreams[role]}{path}"
        try:
            with self.server.client.stream(
                "POST", url, content=body, headers=self._upstream_headers()
            ) as response:
                if not 200 <= response.status_code < 300:
                    self._relay_error(response, role, request)
                elif _is_stream(request, response.headers.get("Content-Type", "")):
                    self._relay_stream(response, key, role, path, request, save=save)
                else:
                    self._relay_body(response, key, role, path, request, save=save)
        except httpx.HTTPError as exc:
            self._send_json(
                502,
                _error(f"upstream request failed: {exc}", "upstream_error"),
            )

    def _upstream_headers(self) -> dict[str, str]:
        """The request headers copied to the provider, and a plain-byte hint."""
        headers = {
            name: value
            for name in _FORWARDED_HEADERS
            if (value := self.headers.get(name)) is not None
        }
        # iter_bytes decodes whatever arrives; asking for identity usually
        # avoids compression in the first place.
        headers["Accept-Encoding"] = "identity"
        return headers

    def _relay_error(self, response: httpx.Response, role: str, request: Any) -> None:
        """Pass a non-2xx answer back with every header a retry may read."""
        payload = b"".join(response.iter_bytes())
        self.server.usage.record(role, _request_model(request), payload)
        self._send_answer(response.status_code, _relayed_headers(response), payload)

    def _relay_body(
        self,
        response: httpx.Response,
        key: str,
        role: str,
        path: str,
        request: Any,
        *,
        save: bool,
    ) -> None:
        payload = b"".join(response.iter_bytes())
        self.server.usage.record(role, _request_model(request), payload)
        if save:
            self._save_answer(
                key,
                role,
                path,
                request,
                response,
                stream=False,
                chunks=(payload,),
            )
        self._send_answer(response.status_code, _relayed_headers(response), payload)

    def _relay_stream(
        self,
        response: httpx.Response,
        key: str,
        role: str,
        path: str,
        request: Any,
        *,
        save: bool,
    ) -> None:
        client_gone = False
        try:
            self._start_response(response.status_code, _relayed_headers(response))
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
        except (BrokenPipeError, ConnectionResetError):
            client_gone = True
            self.close_connection = True
        chunks: list[bytes] = []
        try:
            for chunk in response.iter_bytes():
                if not chunk:
                    continue
                chunks.append(chunk)
                if client_gone:
                    continue
                try:
                    self._write_chunk(chunk)
                except (BrokenPipeError, ConnectionResetError):
                    # The paid answer is still worth recording: keep reading
                    # upstream to the end and save it after the loop.
                    client_gone = True
                    self.close_connection = True
        except httpx.HTTPError as exc:
            print(
                f"proxy: upstream stream failed after the answer began: {exc}",
                file=sys.stderr,
            )
            self.close_connection = True
            return
        if not client_gone:
            try:
                self._end_chunks()
            except (BrokenPipeError, ConnectionResetError):
                self.close_connection = True
        self.server.usage.record(role, _request_model(request), b"".join(chunks))
        if save:
            self._save_answer(
                key,
                role,
                path,
                request,
                response,
                stream=True,
                chunks=tuple(chunks),
            )

    def _save_answer(
        self,
        key: str,
        role: str,
        path: str,
        request: Any,
        response: httpx.Response,
        *,
        stream: bool,
        chunks: tuple[bytes, ...],
    ) -> None:
        self._save(
            Fixture(
                key=key,
                role=role,
                path=path,
                request=request,
                response=RecordedResponse(
                    status=response.status_code,
                    content_type=response.headers.get("Content-Type", "application/octet-stream"),
                    stream=stream,
                    chunks=chunks,
                ),
                recorded_at=_utc_now(),
            )
        )

    def _save(self, fixture: Fixture) -> None:
        try:
            self.server.store.save(fixture)
        except FixtureError as exc:
            # The answer already reached Trelis; losing the fixture is worth a
            # line on stderr, not a failed request whose model call was paid for.
            print(f"proxy: {exc}", file=sys.stderr)

    def _method_not_allowed(self) -> None:
        self._discard_body()
        self._send_json(
            405,
            _error(
                f"method {self.command} is not allowed; only POST is proxied",
                "method_not_allowed",
            ),
            headers={"Allow": "POST"},
        )

    def _discard_body(self) -> None:
        try:
            length = self._body_length()
        except _BadRequest as exc:
            self._reject_unread_body(exc)
            return
        if length == 0:
            return
        try:
            self.rfile.read(length)
        except OSError:
            self.close_connection = True

    def _send_json(
        self,
        status: int,
        payload: Any,
        *,
        headers: dict[str, str] | None = None,
    ) -> None:
        body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        for name, value in (headers or {}).items():
            self.send_header(name, value)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        if self.close_connection:
            self.send_header("Connection", "close")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)
            self.wfile.flush()

    def _start_response(self, status: int, headers: list[tuple[str, str]]) -> None:
        """Start a relayed response with the upstream's own headers."""
        self.log_request(status)
        self.send_response_only(status)
        for name, value in headers:
            self.send_header(name, value)

    def _send_answer(self, status: int, headers: list[tuple[str, str]], payload: bytes) -> None:
        self._start_response(status, headers)
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)
        self.wfile.flush()

    def _write_chunk(self, chunk: bytes) -> None:
        if not chunk:
            return
        self.wfile.write(f"{len(chunk):X}\r\n".encode("ascii") + chunk + b"\r\n")
        self.wfile.flush()

    def _end_chunks(self) -> None:
        self.wfile.write(b"0\r\n\r\n")
        self.wfile.flush()


def _relayed_headers(response: httpx.Response) -> list[tuple[str, str]]:
    """The upstream response headers the proxy copies verbatim."""
    relayed: list[tuple[str, str]] = []
    for name, value in response.headers.multi_items():
        lowered = name.lower()
        if lowered in _DROPPED_RESPONSE_HEADERS or lowered.startswith("proxy-"):
            continue
        relayed.append((name, value))
    return relayed


def _split_role(request_target: str) -> tuple[str, str]:
    """Split ``/role/rest`` into the role and the path after it.

    The path keeps the query string, if any, because it is forwarded to the
    provider and stored in the fixture; model endpoints carry their
    parameters in the body, so the usual path is just ``/embeddings``.
    """
    parsed = urlsplit(request_target)
    segments = parsed.path.split("/")
    role = segments[1] if len(segments) > 1 else ""
    path = "/" + "/".join(segments[2:])
    if parsed.query:
        path += "?" + parsed.query
    return role, path


def _is_stream(request: Any, content_type: str) -> bool:
    """Whether an answer is the sequence of chunks a fixture stores separately."""
    if isinstance(request, dict) and request.get("stream") is True:
        return True
    return content_type.split(";", 1)[0].strip().lower() == "text/event-stream"


def _drain_chunked(stream: BinaryIO) -> bool:
    """Read and discard a chunked body, returning whether it reached its end.

    A chunked request is refused before it is read, so closing the socket can
    race the client's last write and fail it with ``BrokenPipeError``. Reading
    the body up to and including the zero-size chunk and its trailer section
    first lets every byte the client sends arrive before the close.

    Returns True only when the end of the body was reached. That bool is the
    seam the unit tests exercise; the handlers ignore it and answer 400 or 405
    either way. A body over ``_CHUNKED_DRAIN_LIMIT``, malformed framing or a
    failed read stops the drain, and the close may then race the last write.

    Only the chunk framing is parsed: chunk data is read by its size, and a
    trailer line is discarded without being interpreted.
    """
    drained = 0

    def read_line() -> bytes | None:
        """Read and count one CRLF line, or None at EOF or over a limit."""
        nonlocal drained
        line = stream.readline(_CHUNK_LINE_LIMIT)
        if not line.endswith(b"\r\n"):
            return None
        drained += len(line)
        if drained > _CHUNKED_DRAIN_LIMIT:
            return None
        return line

    try:
        while True:
            line = read_line()
            if line is None:
                return False
            size_text = line[:-2].split(b";", 1)[0].strip()
            # More than eight hex digits cannot fit under the limit, and
            # Python refuses to convert a very long digit string at all.
            if len(size_text) > 8 or not _CHUNK_SIZE_RE.fullmatch(size_text):
                return False
            size = int(size_text, 16)
            if size == 0:
                while True:
                    trailer = read_line()
                    if trailer is None:
                        return False
                    if trailer == b"\r\n":
                        return True
            drained += size
            if drained > _CHUNKED_DRAIN_LIMIT:
                return False
            if len(stream.read(size)) != size:
                return False
            if stream.read(2) != b"\r\n":
                return False
            drained += 2
    except OSError:
        return False
