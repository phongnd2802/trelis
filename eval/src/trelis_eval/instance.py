"""An isolated Trelis for one chunking variant (ticket #272).

The harness measures a variant by ingesting the Benchmark Corpus into its own
throwaway Trelis, then running Ablation Runs against it. This module owns that
instance's lifecycle: start the database and queues (``scripts/smoke-env.sh``),
start Trelis behind the record/replay proxy (``scripts/eval-stack.sh``), create
the ``eval`` Principal that owns the ingest, switch the proxy's mode for the
query calls, and tear everything down.

Only this setup layer runs scripts and the admin CLI; the measurement itself
still goes through the public HTTP API (ADR-0001). The module keeps the corpus
out of it, so the OHR-Bench harness (#221) can pass in what it ingests. The
API key is held in memory and never printed, logged or written to a file.

Commands are injectable through ``runner`` so orchestration, failure handling
and teardown can be tested without Docker, Postgres or a real Trelis.
"""

from __future__ import annotations

import json
import os
import shlex
import subprocess
import sys
from collections.abc import Callable, Iterable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path

from ._fields import non_negative_int

DEFAULT_PROXY_ADDR = "127.0.0.1:4101"
"""The proxy address an isolated instance uses, clear of the dev eval-stack."""

INSTANCE_STATE_ROOT = Path(".scratch/eval-instances")
"""Each instance keeps its pids, logs and usage log under here."""

ROLE_FLAGS = {"rerank": "--rerank", "chat": "--chat", "judge": "--judge"}
"""The roles an isolated instance may route through the proxy, in flag order."""


class InstanceError(RuntimeError):
    """An isolated instance step failed or answered with an unusable value."""


@dataclass(frozen=True)
class CommandResult:
    """One command's exit status and captured streams."""

    returncode: int
    stdout: str = ""
    stderr: str = ""


CommandRunner = Callable[[Sequence[str], Mapping[str, str]], CommandResult]
"""Runs one command with an environment and captures its output."""


@dataclass(frozen=True)
class UsageMark:
    """A position in the instance's usage log, so one phase can be summed."""

    offset: int


@dataclass(frozen=True)
class ModelUsage:
    """One role and model's calls and token totals since a mark."""

    role: str
    model: str | None
    calls: int
    prompt_tokens: int
    total_tokens: int


class IsolatedInstance:
    """A Trelis, its ``eval`` Principal and the harness pointing at it.

    ``fresh`` (the default) drops any earlier ``trelis_<name>`` database before
    starting, so a kept, killed or half-torn-down instance cannot leave a stale
    Principal behind. Pass ``fresh=False`` to reuse one, as #221 may.
    """

    def __init__(
        self,
        name: str,
        *,
        fresh: bool = True,
        extra_env: Mapping[str, str] | None = None,
        keep: bool = False,
        roles: Iterable[str] = (),
        proxy_addr: str = DEFAULT_PROXY_ADDR,
        state_dir: str | Path | None = None,
        root: str | Path | None = None,
        runner: CommandRunner | None = None,
        smoke_env: str | Path | None = None,
        eval_stack: str | Path | None = None,
        trelis_bin: str | Path | None = None,
    ):
        self.root = Path(root).resolve() if root is not None else _repo_root()
        self.name = name
        self.fresh = fresh
        self.extra_env = dict(extra_env or {})
        self.keep = keep
        self.roles = _ordered_roles(roles)
        self.proxy_addr = proxy_addr
        if state_dir is None:
            self.state_dir = self.root / INSTANCE_STATE_ROOT / name
        else:
            path = Path(state_dir)
            self.state_dir = path if path.is_absolute() else self.root / path
        self.smoke_env = _resolved(self.root, smoke_env, "scripts/smoke-env.sh")
        self.eval_stack = _resolved(self.root, eval_stack, "scripts/eval-stack.sh")
        self.trelis_bin = (
            self.state_dir / "trelis"
            if trelis_bin is None
            else _resolved(self.root, trelis_bin, "trelis")
        )
        self.runner: CommandRunner = runner or self._default_runner
        self.env: dict[str, str] = {}
        self.base_url: str | None = None
        self.api_key: str | None = None
        self._entered = False
        self._smoke_started = False
        self._stack_started = False

    def __enter__(self) -> IsolatedInstance:
        """Start the instance and create the Principal; clean up if that fails."""
        if self._entered:
            raise InstanceError(f"instance {self.name} is already up")
        self.env = dict(os.environ)
        try:
            if self.fresh:
                self._checked([str(self.smoke_env), "down", self.name], "smoke-env down")
            self._smoke_started = True
            smoke = self._checked([str(self.smoke_env), "up", self.name], "smoke-env up")
            exports = _parse_exports(smoke.stdout)
            if "TRELIS_BASE_URL" not in exports:
                raise InstanceError(
                    "smoke-env up did not export TRELIS_BASE_URL; "
                    "cannot point the harness at the instance"
                )
            env = dict(os.environ)
            env.update(exports)
            env.update(self.extra_env)
            env["EVAL_TRELIS_URL"] = env["TRELIS_BASE_URL"]
            env["EVAL_STATE_DIR"] = str(self.state_dir)
            env["EVAL_PROXY_ADDR"] = self.proxy_addr
            self.env = env

            self._stack_started = True
            self._checked(
                [str(self.eval_stack), "up", "passthrough", *self._role_args()],
                "eval-stack up passthrough",
                forward=True,
            )

            admin = [str(self.trelis_bin), "-config", "config/trelis.yaml", "admin"]
            self._checked([*admin, "principal", "create", "eval"], "create the eval Principal")
            key = self._checked(
                [*admin, "key", "create", "eval"],
                "create the eval Principal's key",
                secret=True,
            )
            self.api_key = _parse_key(key.stdout)
            self.base_url = self.env["TRELIS_BASE_URL"].rstrip("/")
            self._entered = True
            return self
        except BaseException:
            self._teardown()
            raise

    def __exit__(self, exc_type, exc, traceback) -> bool:
        """Tear the instance down unless it is kept, even after an error."""
        errors = self._teardown()
        for error in errors:
            print(f"instance {self.name}: {error}", file=sys.stderr)
        if errors and exc_type is None:
            raise InstanceError(errors[0])
        return False

    def switch_models(self, mode: str) -> None:
        """Restart only the proxy in another mode, leaving Trelis up."""
        if not self._entered:
            raise InstanceError(f"instance {self.name} is not up")
        if mode not in ("record", "replay", "passthrough"):
            raise ValueError(f"proxy mode must be record, replay or passthrough, got {mode!r}")
        self._checked(
            [str(self.eval_stack), "proxy-restart", mode, *self._role_args()],
            f"eval-stack proxy-restart {mode}",
            forward=True,
        )

    @property
    def usage_log_path(self) -> Path:
        """The usage log the proxy appends to while this instance runs."""
        return self.state_dir / "usage.jsonl"

    def mark(self) -> UsageMark:
        """Mark the usage log's current end, so a phase's calls can be summed."""
        try:
            return UsageMark(self.usage_log_path.stat().st_size)
        except FileNotFoundError:
            return UsageMark(0)

    def usage(self, mark: UsageMark | None = None) -> tuple[ModelUsage, ...]:
        """Sum the usage log since a mark, one entry per role and model."""
        try:
            with self.usage_log_path.open("r", encoding="utf-8") as handle:
                if mark is not None:
                    handle.seek(mark.offset)
                lines = handle.readlines()
        except FileNotFoundError:
            return ()
        totals: dict[tuple[str, str | None], list[int]] = {}
        for number, line in enumerate(lines, start=1):
            if not line.strip():
                continue
            where = f"{self.usage_log_path}:{number}"
            try:
                value = json.loads(line)
            except json.JSONDecodeError as exc:
                raise ValueError(f"{where}: invalid JSON: {exc.msg}") from exc
            if not isinstance(value, dict):
                raise ValueError(f"{where}: expected a JSON object")
            role = value.get("role")
            if not isinstance(role, str) or not role.strip():
                raise ValueError(f"{where}: 'role' must be a non-empty string")
            model = value.get("model")
            if model is not None and not isinstance(model, str):
                raise ValueError(f"{where}: 'model' must be a string or null")
            prompt_tokens = _token_count(value.get("prompt_tokens"), f"{where}: prompt_tokens")
            total_tokens = _token_count(value.get("total_tokens"), f"{where}: total_tokens")
            totals.setdefault((role, model), [0, 0, 0])
            entry = totals[(role, model)]
            entry[0] += 1
            entry[1] += prompt_tokens
            entry[2] += total_tokens
        return tuple(
            ModelUsage(
                role=role,
                model=model,
                calls=counts[0],
                prompt_tokens=counts[1],
                total_tokens=counts[2],
            )
            for (role, model), counts in sorted(
                totals.items(), key=lambda item: (item[0][0], item[0][1] or "")
            )
        )

    def _default_runner(self, argv: Sequence[str], env: Mapping[str, str]) -> CommandResult:
        """Run one command at the repository root, capturing its output."""
        try:
            result = subprocess.run(
                list(argv),
                cwd=self.root,
                env=dict(env),
                text=True,
                capture_output=True,
            )
        except OSError as exc:
            raise InstanceError(f"cannot run {argv[0]}: {exc}") from exc
        return CommandResult(result.returncode, result.stdout, result.stderr)

    def _checked(
        self,
        argv: Sequence[str],
        what: str,
        *,
        forward: bool = False,
        secret: bool = False,
    ) -> CommandResult:
        """Run a step, raising on a non-zero exit and optionally forwarding output."""
        result = self.runner(argv, self.env)
        if forward:
            if result.stdout:
                sys.stdout.write(result.stdout)
                sys.stdout.flush()
            if result.stderr:
                sys.stderr.write(result.stderr)
                sys.stderr.flush()
        if result.returncode != 0:
            detail = _last_line(result.stderr)
            if not secret and not detail:
                detail = _last_line(result.stdout)
            message = f"{what} failed (exit {result.returncode})"
            if detail:
                message += f": {detail}"
            raise InstanceError(message)
        return result

    def _role_args(self) -> list[str]:
        return [ROLE_FLAGS[role] for role in self.roles]

    def _teardown(self) -> list[str]:
        """Stop the stack and drop the database, or print how to reach them."""
        if not self._smoke_started and not self._stack_started:
            return []
        if self.keep:
            self._entered = False
            self._print_keep()
            return []
        errors: list[str] = []
        if self._stack_started:
            try:
                self._checked([str(self.eval_stack), "down"], "eval-stack down", forward=True)
            except InstanceError as exc:
                errors.append(str(exc))
            self._stack_started = False
        if self._smoke_started:
            try:
                self._checked(
                    [str(self.smoke_env), "down", self.name],
                    "smoke-env down",
                    forward=True,
                )
            except InstanceError as exc:
                errors.append(str(exc))
            self._smoke_started = False
        self._entered = False
        return errors

    def _print_keep(self) -> None:
        """Print how to reach the kept instance and how to tear it down, never its key."""
        binary = shlex.quote(str(self.trelis_bin))
        eval_stack = shlex.quote(str(self.eval_stack))
        smoke_env = shlex.quote(str(self.smoke_env))
        database = self.env.get("TRELIS_POSTGRES_DBNAME")
        db_env = f"TRELIS_POSTGRES_DBNAME={shlex.quote(database)} " if database else ""
        print(
            f"instance {self.name} kept up:\n"
            f"  Trelis: {self.base_url or self.env.get('EVAL_TRELIS_URL', '(starting)')}\n"
            f"  proxy: http://{self.proxy_addr}\n"
            f"  state: {self.state_dir}\n"
            f"  create another API key: {db_env}{binary} -config config/trelis.yaml "
            f"admin key create eval\n"
            f"  tear down: EVAL_STATE_DIR={shlex.quote(str(self.state_dir))} "
            f"EVAL_PROXY_ADDR={shlex.quote(self.proxy_addr)} {eval_stack} down; "
            f"{smoke_env} down {self.name}",
            file=sys.stderr,
        )


def _repo_root() -> Path:
    """The repository root, resolved from this file's place under eval/."""
    return Path(__file__).resolve().parents[3]


def _resolved(root: Path, value: str | Path | None, default: str) -> Path:
    """Resolve an optional path against the root, defaulting to a repo path."""
    path = Path(value) if value is not None else Path(default)
    return path if path.is_absolute() else root / path


def _ordered_roles(roles: Iterable[str]) -> tuple[str, ...]:
    """Validate extra roles and return them in flag order."""
    wanted = set(roles)
    unknown = sorted(wanted - set(ROLE_FLAGS))
    if unknown:
        raise ValueError(
            f"unknown instance role(s): {', '.join(unknown)}; "
            f"expected any of {', '.join(ROLE_FLAGS)}"
        )
    return tuple(role for role in ROLE_FLAGS if role in wanted)


def _parse_exports(text: str) -> dict[str, str]:
    """Parse the ``export K=V`` lines scripts/smoke-env.sh prints."""
    exports: dict[str, str] = {}
    for line in text.splitlines():
        line = line.strip()
        if not line:
            continue
        if not line.startswith("export ") or "=" not in line:
            raise InstanceError(f"smoke-env up printed an unreadable line: {line!r}")
        name, _, value = line[len("export ") :].partition("=")
        if not name or not name.replace("_", "").isalnum():
            raise InstanceError(f"smoke-env up printed an invalid export name: {name!r}")
        exports[name] = value
    if not exports:
        raise InstanceError("smoke-env up printed no exports")
    return exports


def _parse_key(text: str) -> str:
    """Read the ``<id>\\t<key>`` line ``admin key create`` prints."""
    for line in reversed(text.splitlines()):
        if not line.strip():
            continue
        columns = line.split("\t")
        if len(columns) < 2 or not columns[1].strip():
            raise InstanceError("admin key create printed no <id>\\t<key> line")
        return columns[1].strip()
    raise InstanceError("admin key create printed nothing")


def _token_count(value: object, where: str) -> int:
    """Read one usage token count, or zero when the response had none."""
    if value is None:
        return 0
    parsed = non_negative_int(value)
    if parsed is None:
        raise ValueError(f"{where} must be a non-negative integer or null")
    return parsed


def _last_line(text: str) -> str:
    """Return the last non-empty line of a captured stream."""
    lines = [line.strip() for line in text.splitlines() if line.strip()]
    return lines[-1] if lines else ""
