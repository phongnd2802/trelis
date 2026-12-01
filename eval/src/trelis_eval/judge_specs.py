"""Versioned specs for the judge-based Graders.

A Judge Spec pins everything a Grade depends on besides the answer: the
Grader's ``major`` (a change that makes Grades incomparable), the judge model,
the request parameters, the parser id of the scoring code and the prompt. Its
Judge Fingerprint is a digest of those fields, so an exact reproduction can name one
short value while a deliberate change bumps the major.
"""

from __future__ import annotations

import hashlib
import json
import re
import string
from collections.abc import Callable, Mapping
from dataclasses import dataclass
from functools import lru_cache
from pathlib import Path
from typing import Any

import yaml

from . import graders
from .judge import JUDGE_BODY_FIELDS

DEFAULT_JUDGES = Path(__file__).resolve().parents[2] / "judges"
"""The committed Judge Spec directory, beside eval/prices.toml."""

FINGERPRINT_RE = re.compile(r"[0-9a-f]{12}")
"""The one Judge Fingerprint shape, shared by results files and Calibration."""

_SPEC_FIELDS = {"name", "major", "model", "params", "parser", "prompt"}
_SCALAR_TYPES = (str, int, float, bool, type(None))
_ALIAS_MARKERS = ("latest", "preview", "exp")

# A name containing these words is a moving alias, whatever follows it.
# `qwen3.8-flash` is handled by the exact-name allow-list below.
_PINNED_FORMATS: dict[str, re.Pattern[str]] = {
    "OpenAI/Qwen": re.compile(r"-\d{4}-\d{2}-\d{2}$"),
    "Anthropic": re.compile(r"-\d{8}$"),
    "Bedrock Anthropic": re.compile(r"^anthropic\..+-\d{8}-v\d+:\d+$"),
    "Vertex Anthropic": re.compile(r"@\d{8}$"),
    "Gemini": re.compile(r"-\d{3}$"),
    "Mistral": re.compile(r"-\d{2}(?:0[1-9]|1[0-2])$"),
    "DeepSeek": re.compile(r"-(?:0[1-9]|1[0-2])(?:0[1-9]|[12]\d|3[01])$"),
}
"""Known provider snapshot formats; any match names one immutable release."""

# Providers sometimes publish an alias with a fixed meaning without a date.
# These are known not to move; add a name here only with the provider evidence
# that the tag is fixed, because a drifting judge changes the measuring stick.
_KNOWN_FIXED_RELEASES = frozenset({"qwen3.8-flash"})


class JudgeSpecError(ValueError):
    """One or more invalid Judge Spec files, one ``path: message`` per problem."""


@dataclass(frozen=True)
class JudgeSpec:
    """One judge-based Grader's prompt, model, parameters and parser."""

    name: str
    major: int
    model: str
    params: Mapping[str, Any]
    parser: str
    prompt: str
    fingerprint: str
    path: Path
    model_pinned: bool = True


def load_judge_specs(
    directory: str | Path = DEFAULT_JUDGES,
    *,
    require_pinned: bool = True,
) -> dict[str, JudgeSpec]:
    """Load and validate every ``*.yaml`` Judge Spec in a directory, keyed by name.

    ``require_pinned=False`` is for the report alone: it must read runs made
    with a now-drifting model and flag them, while grading and Calibration
    refuse the spec outright.
    """
    directory = Path(directory)
    if not directory.is_dir():
        raise JudgeSpecError(f"{directory}: Judge Spec directory does not exist")
    paths = sorted(directory.glob("*.yaml"))
    if not paths:
        raise JudgeSpecError(f"{directory}: no Judge Specs (*.yaml)")

    problems: list[str] = []
    specs: dict[str, JudgeSpec] = {}
    for path in paths:
        spec = _load_one(path, problems, require_pinned=require_pinned)
        if spec is not None:
            specs[spec.name] = spec
    if problems:
        raise JudgeSpecError("\n".join(problems))
    return dict(sorted(specs.items()))


@lru_cache(maxsize=1)
def default_judge_specs() -> dict[str, JudgeSpec]:
    """Load the committed ``eval/judges`` Judge Specs once per process, pinned only."""
    return load_judge_specs(DEFAULT_JUDGES)


@lru_cache(maxsize=1)
def report_judge_specs() -> dict[str, JudgeSpec]:
    """Load the committed Judge Specs for the report, allowing an unpinned model."""
    return load_judge_specs(DEFAULT_JUDGES, require_pinned=False)


def is_pinned_model(model: str) -> bool:
    """Say whether a judge model names one immutable release, never an alias."""
    if not isinstance(model, str) or not model.strip():
        return False
    if model in _KNOWN_FIXED_RELEASES:
        return True
    lowered = model.casefold()
    if any(marker in lowered for marker in _ALIAS_MARKERS):
        return False
    return any(pattern.search(model) for pattern in _PINNED_FORMATS.values())


def matches_inferred_spec(judge_model: str | None, major: int, spec: JudgeSpec) -> bool:
    """Say whether a run without a fingerprint is attributable to this Judge Spec.

    The single rule both Calibration and the report use: the run must name the
    spec's model and record the spec's major.
    """
    return judge_model == spec.model and major == spec.major


def _load_one(
    path: Path,
    problems: list[str],
    *,
    require_pinned: bool,
) -> JudgeSpec | None:
    """Validate one spec file, appending every problem to ``problems``."""
    errors_before = len(problems)

    def add(message: str) -> None:
        problems.append(f"{path}: {message}")

    try:
        value: Any = yaml.safe_load(path.read_text(encoding="utf-8"))
    except OSError as exc:
        add(f"cannot read: {exc}")
        return None
    except yaml.YAMLError as exc:
        add(f"invalid YAML: {exc}")
        return None
    if not isinstance(value, dict):
        add("expected a YAML mapping")
        return None
    missing = sorted(_SPEC_FIELDS - set(value))
    unknown = sorted(set(value) - _SPEC_FIELDS)
    if missing:
        add("missing field(s): " + ", ".join(missing))
    if unknown:
        add("unknown field(s): " + ", ".join(unknown))
    if missing or unknown:
        return None

    name = value["name"]
    if not isinstance(name, str) or not name:
        add("name must be a non-empty string")
        name = None
    elif name != path.stem:
        add(f"name {name!r} must equal the file name {path.stem!r}")
    elif name not in graders.judge_grader_names():
        add(
            f"name {name!r} is not a registered judge Grader; known Graders: "
            + ", ".join(graders.judge_grader_names())
        )

    major = value["major"]
    if not isinstance(major, int) or isinstance(major, bool) or major < 1:
        add(f"major must be a positive integer, got {major!r}")

    model = value["model"]
    model_pinned = False
    if not isinstance(model, str) or not model:
        add("model must be a non-empty string")
    else:
        model_pinned = is_pinned_model(model)
        if not model_pinned and require_pinned:
            add(
                f"model {model!r} is not pinned; use a dated snapshot or a known fixed "
                "release so the judge cannot drift silently"
            )

    params = value["params"]
    params_ok = _check_params(params, add)

    parser = value["parser"]
    if not isinstance(parser, str) or not parser:
        add("parser must be a non-empty string")
    elif name in graders.judge_grader_names() and parser != graders.grader_parser(name):
        add(
            f"parser {parser!r} does not match the code's parser "
            f"{graders.grader_parser(name)!r}; bump the parser id beside the scoring code"
        )

    prompt = value["prompt"]
    if not isinstance(prompt, str) or not prompt.strip():
        add("prompt must be a non-empty string")
    elif name in graders.judge_grader_names():
        expected = graders.grader_placeholders(name)
        found = _prompt_fields(prompt)
        missing_fields = sorted(expected - found)
        extra_fields = sorted(found - expected)
        if missing_fields:
            add("prompt is missing placeholder(s): " + ", ".join(missing_fields))
        if extra_fields:
            add("prompt has unexpected placeholder(s): " + ", ".join(extra_fields))

    if len(problems) > errors_before:
        return None
    assert isinstance(name, str)
    assert params_ok
    fingerprint = _fingerprint(name, major, model, params, parser, prompt)
    return JudgeSpec(
        name=name,
        major=major,
        model=model,
        params=dict(params),
        parser=parser,
        prompt=prompt,
        fingerprint=fingerprint,
        path=path,
        model_pinned=model_pinned,
    )


def _check_params(value: Any, add: Callable[[str], None]) -> bool:
    """Validate that params is a flat map of scalars, without HTTP body keys."""
    if not isinstance(value, dict):
        add("params must be a mapping")
        return False
    ok = True
    for key, item in value.items():
        if not isinstance(key, str) or not key:
            add("params keys must be non-empty strings")
            ok = False
            continue
        if key in JUDGE_BODY_FIELDS:
            add(f"params must not set {key!r}; the judge request body owns it")
            ok = False
        if not isinstance(item, _SCALAR_TYPES):
            add(f"params[{key!r}] must be a scalar")
            ok = False
    return ok


def _prompt_fields(prompt: str) -> set[str]:
    """Return the ``str.format`` field names a prompt uses."""
    fields = set()
    for _, field_name, _, _ in string.Formatter().parse(prompt):
        if field_name is not None:
            fields.add(field_name)
    return fields


def _fingerprint(
    name: str,
    major: int,
    model: str,
    params: Mapping[str, Any],
    parser: str,
    prompt: str,
) -> str:
    """Return the first 12 hex characters of the parsed spec's canonical digest."""
    record = {
        "name": name,
        "major": major,
        "model": model,
        "params": dict(params),
        "parser": parser,
        "prompt": prompt,
    }
    encoded = json.dumps(record, sort_keys=True, separators=(",", ":"), ensure_ascii=False)
    return hashlib.sha256(encoded.encode("utf-8")).hexdigest()[:12]
