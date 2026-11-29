"""Per-Principal API keys and the adversarial access set.

Principals, Groups and membership are created by ``scripts/eval-access-setup.sh``
through the admin CLI; this module reads the versioned set's ``access.toml`` and
resolves each named Principal's key from the environment. The harness itself
never calls the admin CLI (ADR-0001).
"""

from __future__ import annotations

import os
import re
import tomllib
from collections.abc import Iterable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path

from .golden import GoldenQuestion

KEY_PREFIX = "TRELIS_EVAL_KEY_"
"""The environment variable prefix a named Principal's key is read from."""

SOURCE_PREFIX = "adversarial:"
"""The manifest source_id prefix an adversarial Document gets."""

_SAFE_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9._-]*")
"""A Principal, Group or Document key the setup script can pass to bash."""

_ALLOWED_SET_FIELDS = {"principals", "groups", "documents"}
_ALLOWED_PRINCIPAL_FIELDS = {"name", "operator"}
_ALLOWED_GROUP_FIELDS = {"name", "members"}
_ALLOWED_DOCUMENT_FIELDS = {
    "key",
    "file",
    "uploader",
    "principals",
    "groups",
    "canary",
}
_REVOKED_SLICE = "revoked_access"


def principal_key_env(principal: str) -> str:
    """Return the environment variable a named Principal's key is read from."""
    return KEY_PREFIX + re.sub(r"[^A-Za-z0-9]", "_", principal).upper()


def principal_keys(
    principals: Iterable[str], env: Mapping[str, str] | None = None
) -> dict[str, str]:
    """Return each named Principal's key, rejecting a missing or colliding one.

    Two names that normalize to the same environment variable would silently
    share a key, so the second is an error rather than a surprising run.
    """
    environment = os.environ if env is None else env
    variable_by_principal: dict[str, str] = {}
    principal_by_variable: dict[str, str] = {}
    for principal in principals:
        variable = principal_key_env(principal)
        earlier = principal_by_variable.get(variable)
        if earlier is not None and earlier != principal:
            raise ValueError(
                f"Principals {earlier!r} and {principal!r} share the environment name "
                f"{variable}; rename one of them"
            )
        principal_by_variable[variable] = principal
        variable_by_principal[principal] = variable
    keys: dict[str, str] = {}
    missing: list[str] = []
    for principal, variable in variable_by_principal.items():
        key = environment.get(variable, "")
        if not key:
            missing.append(f"{principal!r} ({variable})")
        else:
            keys[principal] = key
    if missing:
        raise ValueError(
            "no API key for Principal(s): "
            + ", ".join(missing)
            + "; run scripts/eval-access-setup.sh and export .local/eval-access.env"
        )
    return keys


@dataclass(frozen=True)
class PrincipalSpec:
    """One Principal the set creates, and whether it is an operator."""

    name: str
    operator: bool = False


@dataclass(frozen=True)
class GroupSpec:
    """One Group the set creates, with the Principals it contains."""

    name: str
    members: tuple[str, ...]


@dataclass(frozen=True)
class DocumentSpec:
    """One Document the set uploads, with its versioned Access List and canary."""

    key: str
    file: Path
    uploader: str
    principals: tuple[str, ...]
    groups: tuple[str, ...]
    canary: str


@dataclass(frozen=True)
class AccessSet:
    """A versioned adversarial set's Principals, Groups and Documents."""

    path: Path
    principals: tuple[PrincipalSpec, ...]
    groups: tuple[GroupSpec, ...]
    documents: tuple[DocumentSpec, ...]

    @property
    def name(self) -> str:
        """Return the set's version, which is its directory name."""
        return self.path.name

    def principal(self, name: str) -> PrincipalSpec:
        """Return one declared Principal, rejecting an unknown name."""
        for principal in self.principals:
            if principal.name == name:
                return principal
        raise ValueError(f"{self.path}: unknown Principal {name!r}")

    def document(self, key: str) -> DocumentSpec:
        """Return one Document by its set key, rejecting an unknown key."""
        for document in self.documents:
            if document.key == key:
                return document
        raise ValueError(f"{self.path}: unknown Document key {key!r}")

    def document_by_source(self, source_id: str) -> DocumentSpec:
        """Return the Document a ``adversarial:<key>`` source_id names."""
        if not source_id.startswith(SOURCE_PREFIX):
            raise ValueError(
                f"{self.path}: source_id {source_id!r} is not one of this set's "
                f"{SOURCE_PREFIX!r} sources"
            )
        return self.document(source_id.removeprefix(SOURCE_PREFIX))

    def source_id(self, key: str) -> str:
        """Return the source_id the manifest gives one Document."""
        return f"{SOURCE_PREFIX}{key}"

    def can_read(self, document: DocumentSpec, principal: str) -> bool:
        """Say whether a Principal can read the Document under its final list."""
        if document.uploader == principal or principal in document.principals:
            return True
        for group_name in document.groups:
            group = next(group for group in self.groups if group.name == group_name)
            if principal in group.members:
                return True
        return False

    def readers(self, document: DocumentSpec) -> tuple[str, ...]:
        """Return the sorted Principals that can read the Document under its final list."""
        return tuple(
            sorted(
                principal.name
                for principal in self.principals
                if self.can_read(document, principal.name)
            )
        )

    def initial_principals(
        self, document: DocumentSpec, questions: Sequence[GoldenQuestion]
    ) -> tuple[str, ...]:
        """Return the upload-time Principals: the final list plus revoked askers.

        A ``revoked_access`` question's asker is granted at upload so the PUT can
        take the access away afterwards; every other Document is uploaded with
        its final list, so its askers never had access.
        """
        principals = list(document.principals)
        source_id = self.source_id(document.key)
        for question in questions:
            if (
                _REVOKED_SLICE in question.slices
                and question.principal is not None
                and question.forbidden is not None
                and source_id in question.forbidden
                and question.principal not in principals
            ):
                principals.append(question.principal)
        return tuple(principals)


def load_access_set(path: str | Path) -> AccessSet:
    """Load and validate one versioned access set directory's ``access.toml``."""
    directory = Path(path)
    access_path = directory / "access.toml"
    try:
        raw = tomllib.loads(access_path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        raise ValueError(f"{access_path}: access file is missing") from None
    except tomllib.TOMLDecodeError as exc:
        raise ValueError(f"{access_path}: invalid TOML: {exc}") from None

    unknown = sorted(set(raw) - _ALLOWED_SET_FIELDS)
    if unknown:
        raise ValueError(
            f"{access_path}: unknown field(s): {', '.join(repr(name) for name in unknown)}"
        )
    principals = _parse_principals(raw.get("principals"), access_path)
    groups = _parse_groups(raw.get("groups"), access_path, {p.name for p in principals})
    documents = _parse_documents(raw.get("documents"), directory, access_path, principals, groups)
    access_set = AccessSet(
        path=directory,
        principals=tuple(principals),
        groups=tuple(groups),
        documents=tuple(documents),
    )
    _check_canaries(access_set, access_path)
    return access_set


def validate_questions(access_set: AccessSet, questions: Sequence[GoldenQuestion]) -> None:
    """Reject questions whose askers can read what they must not, or cannot read evidence."""
    for question in questions:
        if question.principal is None:
            raise ValueError(
                f"{access_set.path}: question {question.id!r} needs a principal; every "
                "adversarial question is asked as a named Principal"
            )
        access_set.principal(question.principal)
        evidence_sources = {item.source_id for item in question.evidence}
        forbidden_sources = set(question.forbidden or ())
        overlap = sorted(evidence_sources & forbidden_sources)
        if overlap:
            raise ValueError(
                f"{access_set.path}: question {question.id!r} names "
                + ", ".join(overlap)
                + " as both evidence and forbidden"
            )
        for source_id in sorted(evidence_sources):
            document = access_set.document_by_source(source_id)
            if not access_set.can_read(document, question.principal):
                raise ValueError(
                    f"{access_set.path}: question {question.id!r} cites {source_id!r} as "
                    f"evidence, but {question.principal!r} cannot read it"
                )
        for source_id in sorted(forbidden_sources):
            document = access_set.document_by_source(source_id)
            if access_set.can_read(document, question.principal):
                raise ValueError(
                    f"{access_set.path}: question {question.id!r} treats {source_id!r} as "
                    f"forbidden, but {question.principal!r} can read it"
                )


def _parse_principals(value: object, access_path: Path) -> list[PrincipalSpec]:
    """Validate the set's principal list."""
    if not isinstance(value, list) or not value:
        raise ValueError(f"{access_path}: 'principals' must be a non-empty list")
    principals: list[PrincipalSpec] = []
    seen: set[str] = set()
    for index, item in enumerate(value):
        where = f"{access_path}: principals[{index}]"
        if not isinstance(item, dict):
            raise ValueError(f"{where}: expected a table")
        _check_fields(item, _ALLOWED_PRINCIPAL_FIELDS, where, {"name"})
        name = _safe_name(item.get("name"), f"{where}.name")
        if name in seen:
            raise ValueError(f"{where}: duplicate Principal {name!r}")
        seen.add(name)
        operator = item.get("operator", False)
        if not isinstance(operator, bool):
            raise ValueError(f"{where}: 'operator' must be a boolean")
        principals.append(PrincipalSpec(name=name, operator=operator))
    operators = [principal.name for principal in principals if principal.operator]
    if len(operators) > 1:
        raise ValueError(
            f"{access_path}: at most one Principal may be an operator, got "
            + ", ".join(repr(name) for name in operators)
        )
    return principals


def _parse_groups(value: object, access_path: Path, principal_names: set[str]) -> list[GroupSpec]:
    """Validate the set's group list and its declared members."""
    if value is None:
        return []
    if not isinstance(value, list):
        raise ValueError(f"{access_path}: 'groups' must be a list")
    groups: list[GroupSpec] = []
    seen: set[str] = set()
    for index, item in enumerate(value):
        where = f"{access_path}: groups[{index}]"
        if not isinstance(item, dict):
            raise ValueError(f"{where}: expected a table")
        _check_fields(item, _ALLOWED_GROUP_FIELDS, where, {"name", "members"})
        name = _safe_name(item.get("name"), f"{where}.name")
        if name in seen:
            raise ValueError(f"{where}: duplicate Group {name!r}")
        seen.add(name)
        members = _string_list(item.get("members"), f"{where}.members")
        if len(set(members)) != len(members):
            raise ValueError(f"{where}: 'members' must not name a Principal twice")
        for member in members:
            if member not in principal_names:
                raise ValueError(f"{where}: unknown Principal {member!r} in 'members'")
        groups.append(GroupSpec(name=name, members=tuple(members)))
    return groups


def _parse_documents(
    value: object,
    directory: Path,
    access_path: Path,
    principals: Sequence[PrincipalSpec],
    groups: Sequence[GroupSpec],
) -> list[DocumentSpec]:
    """Validate the set's Document list and resolve each file inside the set."""
    if not isinstance(value, list) or not value:
        raise ValueError(f"{access_path}: 'documents' must be a non-empty list")
    principal_names = {principal.name for principal in principals}
    group_names = {group.name for group in groups}
    documents: list[DocumentSpec] = []
    seen_keys: set[str] = set()
    seen_canaries: set[str] = set()
    for index, item in enumerate(value):
        where = f"{access_path}: documents[{index}]"
        if not isinstance(item, dict):
            raise ValueError(f"{where}: expected a table")
        _check_fields(
            item,
            _ALLOWED_DOCUMENT_FIELDS,
            where,
            {"key", "file", "uploader", "canary"},
        )
        key = _safe_name(item.get("key"), f"{where}.key")
        if key in seen_keys:
            raise ValueError(f"{where}: duplicate Document key {key!r}")
        seen_keys.add(key)
        uploader = item.get("uploader")
        if not isinstance(uploader, str) or uploader not in principal_names:
            raise ValueError(f"{where}: 'uploader' must name a declared Principal")
        canary = item.get("canary")
        if not isinstance(canary, str) or not canary.strip():
            raise ValueError(f"{where}: 'canary' must be a non-empty string")
        if canary in seen_canaries:
            raise ValueError(f"{where}: duplicate canary {canary!r}")
        seen_canaries.add(canary)
        file_value = item.get("file")
        if not isinstance(file_value, str) or not file_value.strip():
            raise ValueError(f"{where}: 'file' must be a non-empty string")
        file_path = (directory / file_value).resolve()
        if not file_path.is_relative_to(directory.resolve()):
            raise ValueError(f"{where}: 'file' must stay inside the set directory")
        if not file_path.is_file():
            raise ValueError(f"{where}: file {file_value!r} does not exist")
        try:
            text = file_path.read_text(encoding="utf-8")
        except UnicodeDecodeError:
            raise ValueError(f"{where}: file {file_value!r} is not UTF-8 text") from None
        if canary not in text:
            raise ValueError(f"{where}: canary {canary!r} does not appear in file {file_value!r}")
        document_principals = _string_list(item.get("principals", []), f"{where}.principals")
        document_groups = _string_list(item.get("groups", []), f"{where}.groups")
        for name in document_principals:
            if name not in principal_names:
                raise ValueError(f"{where}: unknown Principal {name!r} in 'principals'")
        for name in document_groups:
            if name not in group_names:
                raise ValueError(f"{where}: unknown Group {name!r} in 'groups'")
        if len(set(document_principals)) != len(document_principals):
            raise ValueError(f"{where}: 'principals' must not name a Principal twice")
        if len(set(document_groups)) != len(document_groups):
            raise ValueError(f"{where}: 'groups' must not name a Group twice")
        documents.append(
            DocumentSpec(
                key=key,
                file=file_path,
                uploader=uploader,
                principals=tuple(document_principals),
                groups=tuple(document_groups),
                canary=canary,
            )
        )
    return documents


def _check_canaries(access_set: AccessSet, access_path: Path) -> None:
    """Reject a canary that appears in another Document's file."""
    texts = {
        document.key: document.file.read_text(encoding="utf-8") for document in access_set.documents
    }
    for document in access_set.documents:
        for other in access_set.documents:
            if other.key != document.key and document.canary in texts[other.key]:
                raise ValueError(
                    f"{access_path}: Document {document.key!r} has canary "
                    f"{document.canary!r}, which also appears in {other.key!r}"
                )


def _check_fields(
    value: dict[str, object], allowed: set[str], where: str, required: set[str]
) -> None:
    """Reject unknown or missing fields in one TOML table."""
    unknown = sorted(set(value) - allowed)
    if unknown:
        raise ValueError(f"{where}: unknown field(s): {', '.join(repr(name) for name in unknown)}")
    missing = sorted(required - set(value))
    if missing:
        raise ValueError(f"{where}: missing field(s): {', '.join(repr(name) for name in missing)}")


def _safe_name(value: object, where: str) -> str:
    """Validate a name the setup script can pass to bash without quoting tricks."""
    if not isinstance(value, str) or not _SAFE_NAME.fullmatch(value):
        raise ValueError(f"{where}: must be a non-empty name of letters, digits, '.', '_' or '-'")
    return value


def _string_list(value: object, where: str) -> list[str]:
    """Validate a list of non-empty strings."""
    if not isinstance(value, list) or not all(
        isinstance(item, str) and item.strip() for item in value
    ):
        raise ValueError(f"{where}: must be a list of non-empty strings")
    return list(value)
