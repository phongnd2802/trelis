"""Chunking variants for a chunking ablation (ticket #272).

A variants file is a YAML list of named chunking configurations::

    - name: tok512
      chunking:
        chunk_size: 512
        chunk_overlap: 80

The name becomes the instance's ``chunk_<name>`` smoke-env name, and every
``chunking`` key becomes ``TRELIS_CHUNKING_<KEY_UPPER>``. The file is validated
whole before the first instance starts.
"""

from __future__ import annotations

import re
from collections.abc import Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import yaml

from ._fields import is_scalar_setting

VARIANT_FIELDS = frozenset({"name", "chunking"})
_NAME_RE = re.compile(r"[a-z0-9_]+")
_KEY_RE = re.compile(r"[A-Za-z][A-Za-z0-9_]*")


class VariantError(ValueError):
    """One or more invalid chunking variants, one ``path: message`` per problem."""


@dataclass(frozen=True)
class ChunkingVariant:
    """One named chunking configuration and the environment it runs with."""

    name: str
    chunking: Mapping[str, Any]

    @property
    def instance_name(self) -> str:
        """The throwaway Trelis name, which must match smoke-env's name rule."""
        return f"chunk_{self.name}"

    def env(self) -> dict[str, str]:
        """The ``TRELIS_CHUNKING_*`` settings this variant sets."""
        return {
            f"TRELIS_CHUNKING_{name.upper()}": _env_value(value)
            for name, value in self.chunking.items()
        }


def _env_value(value: Any) -> str:
    """Render one scalar as an environment variable value."""
    if isinstance(value, bool):
        return "true" if value else "false"
    return str(value)


def load_variants(path: str | Path) -> tuple[ChunkingVariant, ...]:
    """Load and validate a variants YAML file, collecting every problem."""
    path = Path(path)
    try:
        text = path.read_text(encoding="utf-8")
    except OSError as exc:
        raise VariantError(f"{path}: cannot read: {exc}") from exc
    try:
        value: Any = yaml.safe_load(text)
    except yaml.YAMLError as exc:
        raise VariantError(f"{path}: invalid YAML: {exc}") from exc
    if not isinstance(value, list):
        raise VariantError(f"{path}: expected a YAML list of variants")
    if not value:
        raise VariantError(f"{path}: needs at least one variant")

    problems: list[str] = []
    variants: list[ChunkingVariant] = []
    seen: set[str] = set()
    for index, entry in enumerate(value, start=1):
        where = f"{path}: variant {index}"
        if not isinstance(entry, dict):
            problems.append(f"{where}: expected a YAML mapping")
            continue
        unknown = sorted(set(entry) - VARIANT_FIELDS)
        if unknown:
            problems.append(f"{where}: unknown key(s): {', '.join(repr(name) for name in unknown)}")
        name = entry.get("name")
        if not isinstance(name, str) or not _NAME_RE.fullmatch(name):
            problems.append(f"{where}: 'name' must match {_NAME_RE.pattern}")
            name = None
        elif name in seen:
            problems.append(f"{where}: duplicate name {name!r}")
            name = None
        else:
            seen.add(name)
        chunking = _validate_chunking(entry.get("chunking"), where, problems)
        if name is not None and chunking is not None:
            variants.append(ChunkingVariant(name=name, chunking=chunking))
    if problems:
        raise VariantError("\n".join(problems))
    return tuple(variants)


def _validate_chunking(value: Any, where: str, problems: list[str]) -> dict[str, Any] | None:
    """Validate one variant's chunking map, appending every problem to ``problems``."""
    if value is None:
        problems.append(f"{where}: missing 'chunking'")
        return None
    if not isinstance(value, dict):
        problems.append(f"{where}: 'chunking' must be a mapping")
        return None
    if not value:
        problems.append(f"{where}: 'chunking' must set at least one key")
        return None
    settings: dict[str, Any] = {}
    for name, setting in value.items():
        if not isinstance(name, str) or not _KEY_RE.fullmatch(name):
            problems.append(f"{where}: chunking key {name!r} must match {_KEY_RE.pattern}")
            continue
        if not is_scalar_setting(setting):
            problems.append(f"{where}: chunking.{name} must be a string, number or boolean")
            continue
        settings[name] = setting
    return settings if len(settings) == len(value) else None
