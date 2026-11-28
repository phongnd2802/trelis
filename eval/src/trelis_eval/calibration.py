"""Human labels for judge-based Graders, and the agreement they measure.

A label file is versioned JSONL: one header line and one line per question a
person labelled. It holds question ids and booleans only, never question,
answer or Chunk text. ``eval/docs/metrics.md`` defines the schema, the
sampling, the binarization and the statistics.
"""

from __future__ import annotations

import json
import math
import os
import random
from collections.abc import Callable, Iterable, Sequence
from dataclasses import dataclass, field, replace
from pathlib import Path
from typing import Any

from ._fields import check_fields, collect, int_field, optional_string_field, string_field
from .ablation_run import (
    AblationRun,
    AblationRunFile,
    QuestionResult,
    QuestionStatus,
    file_sha256,
    utc_now,
)
from .graders import grade_is_ok, judge_grader_names
from .metrics import bootstrap_ci

LABEL_SCHEMA_VERSION = 1

DEFAULT_SAMPLE_SIZE = 60
DEFAULT_SAMPLE_SEED = 1

_HEADER_FIELDS = {
    "schema_version",
    "type",
    "run",
    "golden_set",
    "sample",
    "graders",
    "labeller",
    "created_at",
}
_RUN_FIELDS = {"path", "sha256", "run_id", "config", "judge_model"}
_GOLDEN_FIELDS = {"path", "sha256"}
_SAMPLE_FIELDS = {"size", "seed"}
_LABEL_FIELDS = {"type", "id", "labels", "labelled_at"}


@dataclass(frozen=True)
class LabelRunRef:
    """The answer Ablation Run a label file was made from."""

    path: str
    sha256: str
    run_id: str
    config: str
    judge_model: str | None


@dataclass(frozen=True)
class LabelGoldenSetRef:
    """The Golden Set the labelled run was scored against."""

    path: str
    sha256: str


@dataclass(frozen=True)
class LabelSample:
    """The requested sample size and seed the label file's questions came from."""

    size: int
    seed: int

    def __post_init__(self) -> None:
        if not isinstance(self.size, int) or isinstance(self.size, bool) or self.size < 1:
            raise ValueError(f"sample size must be a positive integer, got {self.size!r}")
        if not isinstance(self.seed, int) or isinstance(self.seed, bool):
            raise ValueError(f"sample seed must be an integer, got {self.seed!r}")


@dataclass(frozen=True)
class LabelEntry:
    """One person's labels for one sampled question.

    A skipped label is absent from ``labels``; a question whose labels were all
    skipped keeps an empty mapping, because the question is still done.
    """

    id: str
    labels: dict[str, bool]
    labelled_at: str


@dataclass(frozen=True)
class LabelFile:
    """One versioned label file: its header and every labelled question."""

    run: LabelRunRef
    golden_set: LabelGoldenSetRef
    sample: LabelSample
    graders: tuple[str, ...]
    labeller: str
    created_at: str
    labels: dict[str, LabelEntry] = field(default_factory=dict)
    # The file's own digest when loaded, so the report can seed its bootstrap
    # from the file's contents rather than a machine path. A just-built file
    # has none until it is loaded from disk.
    sha256: str = field(default="", compare=False)


@dataclass(frozen=True)
class CalibrationStats:
    """One judge-based Grader's agreement with the person's labels."""

    grader: str
    n: int
    agreement: float | None
    agreement_ci: tuple[float, float] | None
    kappa: float | None
    kappa_ci: tuple[float, float] | None
    skipped: int
    excluded: int


class LabelFileError(ValueError):
    """One or more invalid label-file lines.

    ``errors`` holds one ``path:line: message`` string per problem, so every
    mistake is fixed in one pass.
    """

    def __init__(self, errors: Iterable[str]):
        self.errors = list(errors)
        super().__init__("\n".join(self.errors))


def judge_graders(run: AblationRun) -> tuple[str, ...]:
    """Return the judge-based Graders a run names or holds a Grade for, registry order."""
    present = set(run.graders)
    for question in run.questions:
        present.update(question.grades)
    return tuple(name for name in judge_grader_names() if name in present)


def eligible_questions(run: AblationRun) -> list[QuestionResult]:
    """Return the scored questions with at least one ``ok`` judge-based Grade."""
    names = judge_graders(run)
    return [
        question
        for question in run.questions
        if question.status is QuestionStatus.SCORED
        and any(grade_is_ok(question.grades.get(name)) for name in names)
    ]


def sample_questions(run: AblationRun, sample: LabelSample) -> list[QuestionResult]:
    """Pick ``sample.size`` eligible questions, stratified by their ``*_query`` Slice.

    Allocation uses the largest remainder method over the questions'
    question-type Slices, with ties broken by Slice name. Within each Slice the
    questions are sorted by id before one ``random.Random(sample.seed)`` stream
    samples them. The union is returned sorted by id, so the same run and
    ``LabelSample`` always give the same questions in the same order.
    """
    eligible = eligible_questions(run)
    if sample.size >= len(eligible):
        return sorted(eligible, key=lambda question: question.id)

    by_type: dict[str, list[QuestionResult]] = {}
    for question in eligible:
        by_type.setdefault(_question_type(question), []).append(question)

    total = len(eligible)
    allocation = {
        name: sample.size * len(questions) // total for name, questions in by_type.items()
    }
    remainders = {name: sample.size * len(questions) % total for name, questions in by_type.items()}
    left = sample.size - sum(allocation.values())
    for name in sorted(by_type, key=lambda name: (-remainders[name], name))[:left]:
        allocation[name] += 1

    rng = random.Random(sample.seed)
    selected: list[QuestionResult] = []
    for name in sorted(by_type):
        pool = sorted(by_type[name], key=lambda question: question.id)
        selected.extend(rng.sample(pool, allocation[name]))
    return sorted(selected, key=lambda question: question.id)


def new_label_file(
    run_file: AblationRunFile,
    run_path: str | Path,
    sample: LabelSample,
    labeller: str = "",
    *,
    clock: Callable[[], str] = utc_now,
) -> LabelFile:
    """Build an empty label file for one loaded answer run."""
    if not run_file.sha256:
        raise ValueError("the answer run file needs its sha256; load it from disk")
    if not isinstance(labeller, str):
        raise ValueError("labeller must be a string")
    return LabelFile(
        run=LabelRunRef(
            path=str(run_path),
            sha256=run_file.sha256,
            run_id=run_file.run_id,
            config=run_file.run.config.name,
            judge_model=run_file.run.judge_model,
        ),
        golden_set=LabelGoldenSetRef(
            path=run_file.golden_set.path,
            sha256=run_file.golden_set.sha256,
        ),
        sample=sample,
        graders=judge_graders(run_file.run),
        labeller=labeller,
        created_at=clock(),
        labels={},
    )


def check_resume(
    label_file: LabelFile,
    run_file: AblationRunFile,
    sample: LabelSample,
) -> None:
    """Reject a rerun whose run digest or sample request changed."""
    problems = []
    if label_file.run.sha256 != run_file.sha256:
        problems.append(
            f"label file was made from results file sha256 {label_file.run.sha256}, "
            f"but run {run_file.run_id!r} has sha256 {run_file.sha256}"
        )
    if label_file.sample.size != sample.size:
        problems.append(
            f"label file was made with --size {label_file.sample.size}, "
            f"but this run asked for {sample.size}"
        )
    if label_file.sample.seed != sample.seed:
        problems.append(
            f"label file was made with --seed {label_file.sample.seed}, "
            f"but this run asked for {sample.seed}"
        )
    if problems:
        raise LabelFileError(problems)


def load_label_file(path: str | Path) -> LabelFile:
    """Load and validate a label file, collecting every invalid line."""
    path = Path(path)
    lines = path.read_text(encoding="utf-8").splitlines()
    if not lines:
        raise LabelFileError([f"{path}: empty label file"])

    problems: list[str] = []
    header = _parse_header(_decode_line(path, 1, lines[0], problems), f"{path}:1", problems)
    labels: dict[str, LabelEntry] = {}
    first_line_by_id: dict[str, int] = {}
    for number, raw_line in enumerate(lines[1:], start=2):
        where = f"{path}:{number}"
        value = _decode_line(path, number, raw_line, problems)
        if value is None:
            continue
        entry = _parse_label_line(value, where, header.graders if header else (), problems)
        if entry is None:
            continue
        if entry.id in labels:
            problems.append(
                f"{where}: duplicate id {entry.id!r} (first on line {first_line_by_id[entry.id]})"
            )
            continue
        first_line_by_id[entry.id] = number
        labels[entry.id] = entry

    if problems:
        raise LabelFileError(problems)
    if header is None:
        raise LabelFileError([f"{path}:1: invalid header"])
    return replace(header, labels=labels, sha256=file_sha256(path))


def write_label_file(path: str | Path, label_file: LabelFile) -> None:
    """Write a label file atomically: a temporary file, then a rename."""
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(f"{path.name}.tmp")
    try:
        with temporary.open("w", encoding="utf-8", newline="\n") as out:
            out.write(_render_label_file(label_file))
        os.replace(temporary, path)
    finally:
        if temporary.exists():
            temporary.unlink()


def agreement(pairs: Sequence[tuple[bool, bool]]) -> float | None:
    """Return the share of pairs whose two labels match, or None with no pairs."""
    if not pairs:
        return None
    return sum(1 for human, judge in pairs if human == judge) / len(pairs)


def cohens_kappa(pairs: Sequence[tuple[bool, bool]]) -> float | None:
    """Return Cohen's kappa for two binary raters, or None when it is undefined.

    ``pe`` is the chance agreement ``p_h * p_j + (1 - p_h) * (1 - p_j)``. When
    ``pe`` is 1, kappa is 0/0 and undefined, so None is returned.
    """
    if not pairs:
        return None
    count = len(pairs)
    po = sum(1 for human, judge in pairs if human == judge) / count
    human_pass = sum(1 for human, _ in pairs if human) / count
    judge_pass = sum(1 for _, judge in pairs if judge) / count
    pe = human_pass * judge_pass + (1 - human_pass) * (1 - judge_pass)
    if pe == 1.0:
        return None
    return (po - pe) / (1 - pe)


def calibration_statistics(
    label_file: LabelFile,
    run_file: AblationRunFile,
    *,
    seed: int,
    resamples: int,
    confidence: float = 0.95,
) -> tuple[CalibrationStats, ...]:
    """Measure every labelled Grader against its run's Grades.

    A pair is compared only when the person's label and an ``ok`` Grade exist.
    For each labelled question, an ``ok`` Grade with no label is counted as
    skipped, while a non-``ok`` or missing Grade, or a question absent from the
    run, is counted as excluded. Each interval is the report's seeded
    percentile bootstrap over the compared pairs; a resample whose kappa is
    undefined (``pe == 1``) is dropped.
    """
    if not label_file.sha256:
        raise ValueError("label file has no sha256; load it from disk before measuring calibration")
    questions = {question.id: question for question in run_file.run.questions}
    stats = []
    for grader in label_file.graders:
        pairs: list[tuple[bool, bool]] = []
        skipped = 0
        excluded = 0
        for question_id, entry in label_file.labels.items():
            question = questions.get(question_id)
            if question is None:
                excluded += 1
                continue
            grade = question.grades.get(grader)
            if not grade_is_ok(grade):
                excluded += 1
                continue
            if grader not in entry.labels:
                skipped += 1
                continue
            pairs.append((entry.labels[grader], grade.score == 1.0))

        point_agreement = agreement(pairs)
        point_kappa = cohens_kappa(pairs)
        agreement_ci = None
        kappa_ci = None
        if pairs:
            agreement_ci = bootstrap_ci(
                pairs,
                _resample_agreement,
                rng=random.Random(f"{seed}:{label_file.sha256}:{grader}:agreement"),
                resamples=resamples,
                confidence=confidence,
            )
            kappa_ci = bootstrap_ci(
                pairs,
                _resample_kappa,
                rng=random.Random(f"{seed}:{label_file.sha256}:{grader}:kappa"),
                resamples=resamples,
                confidence=confidence,
                drop=math.isnan,
            )
        stats.append(
            CalibrationStats(
                grader=grader,
                n=len(pairs),
                agreement=point_agreement,
                agreement_ci=agreement_ci,
                kappa=point_kappa,
                kappa_ci=kappa_ci,
                skipped=skipped,
                excluded=excluded,
            )
        )
    return tuple(stats)


def _question_type(question: QuestionResult) -> str:
    """Return the question's single ``*_query`` Slice, or fail naming it."""
    names = [name for name in question.slices if name.endswith("_query")]
    if len(names) != 1:
        raise ValueError(
            f"question {question.id!r} must carry exactly one '*_query' Slice naming "
            f"its question type, got {names!r}"
        )
    return names[0]


def _resample_agreement(pairs: Sequence[tuple[bool, bool]]) -> float:
    """Return a resample's agreement; a resample of pairs is never empty."""
    value = agreement(pairs)
    if value is None:
        raise AssertionError("a bootstrap resample of pairs cannot be empty")
    return value


def _resample_kappa(pairs: Sequence[tuple[bool, bool]]) -> float:
    """Return a resample's kappa, or NaN when it is undefined."""
    value = cohens_kappa(pairs)
    return math.nan if value is None else value


def _decode_line(
    path: Path,
    number: int,
    raw_line: str,
    problems: list[str],
) -> dict[str, Any] | None:
    """Decode one non-blank JSON object line, or record why it is invalid."""
    where = f"{path}:{number}"
    if not raw_line.strip():
        problems.append(f"{where}: blank line (one JSON object per line)")
        return None
    try:
        value = json.loads(raw_line)
    except json.JSONDecodeError as exc:
        problems.append(f"{where}: invalid JSON: {exc.msg}")
        return None
    if not isinstance(value, dict):
        problems.append(f"{where}: expected a JSON object")
        return None
    return value


def _parse_header(value: Any, where: str, problems: list[str]) -> LabelFile | None:
    """Validate the label file's header line, collecting every problem."""
    errors_before = len(problems)
    if not isinstance(value, dict):
        problems.append(f"{where}: expected a JSON object")
        return None
    collect(problems, check_fields, value, _HEADER_FIELDS, where, required=_HEADER_FIELDS)
    if "schema_version" in value and value["schema_version"] != LABEL_SCHEMA_VERSION:
        problems.append(
            f"{where}: schema_version must be {LABEL_SCHEMA_VERSION}, "
            f"got {value['schema_version']!r}"
        )
    if "type" in value and value["type"] != "labels":
        problems.append(f"{where}: type must be 'labels', got {value['type']!r}")

    run = _parse_run_ref(value.get("run"), f"{where}: run", problems)
    golden_set = _parse_golden_ref(value.get("golden_set"), f"{where}: golden_set", problems)
    sample = _parse_sample(value.get("sample"), f"{where}: sample", problems)
    graders = _parse_graders(value.get("graders"), f"{where}: graders", problems)
    labeller = (
        collect(problems, string_field, value, "labeller", where) if "labeller" in value else None
    )
    created_at = (
        collect(problems, string_field, value, "created_at", where)
        if "created_at" in value
        else None
    )

    if len(problems) > errors_before:
        return None
    if run is None or golden_set is None or sample is None or graders is None:
        return None
    if labeller is None or created_at is None:
        return None
    return LabelFile(
        run=run,
        golden_set=golden_set,
        sample=sample,
        graders=graders,
        labeller=labeller,
        created_at=created_at,
    )


def _parse_run_ref(value: Any, where: str, problems: list[str]) -> LabelRunRef | None:
    """Validate the header's ``run`` object."""
    errors_before = len(problems)
    if not isinstance(value, dict):
        problems.append(f"{where}: expected a JSON object")
        return None
    collect(problems, check_fields, value, _RUN_FIELDS, where, required=_RUN_FIELDS)
    path = collect(problems, string_field, value, "path", where) if "path" in value else None
    sha256 = collect(problems, string_field, value, "sha256", where) if "sha256" in value else None
    run_id = collect(problems, string_field, value, "run_id", where) if "run_id" in value else None
    config = collect(problems, string_field, value, "config", where) if "config" in value else None
    judge_model = collect(problems, optional_string_field, value, "judge_model", where)
    if len(problems) > errors_before:
        return None
    if path is None or sha256 is None or run_id is None or config is None:
        return None
    return LabelRunRef(
        path=path,
        sha256=sha256,
        run_id=run_id,
        config=config,
        judge_model=judge_model,
    )


def _parse_golden_ref(value: Any, where: str, problems: list[str]) -> LabelGoldenSetRef | None:
    """Validate the header's ``golden_set`` object."""
    errors_before = len(problems)
    if not isinstance(value, dict):
        problems.append(f"{where}: expected a JSON object")
        return None
    collect(problems, check_fields, value, _GOLDEN_FIELDS, where, required=_GOLDEN_FIELDS)
    path = collect(problems, string_field, value, "path", where) if "path" in value else None
    sha256 = collect(problems, string_field, value, "sha256", where) if "sha256" in value else None
    if len(problems) > errors_before or path is None or sha256 is None:
        return None
    return LabelGoldenSetRef(path=path, sha256=sha256)


def _parse_sample(value: Any, where: str, problems: list[str]) -> LabelSample | None:
    """Validate the header's ``sample`` object."""
    errors_before = len(problems)
    if not isinstance(value, dict):
        problems.append(f"{where}: expected a JSON object")
        return None
    collect(problems, check_fields, value, _SAMPLE_FIELDS, where, required=_SAMPLE_FIELDS)
    size = collect(problems, int_field, value, "size", where) if "size" in value else None
    seed = collect(problems, int_field, value, "seed", where) if "seed" in value else None
    if len(problems) > errors_before or size is None or seed is None:
        return None
    try:
        return LabelSample(size=size, seed=seed)
    except ValueError as exc:
        problems.append(f"{where}: {exc}")
        return None


def _parse_graders(value: Any, where: str, problems: list[str]) -> tuple[str, ...] | None:
    """Validate the header's judge-based Grader names."""
    if not isinstance(value, list):
        problems.append(f"{where}: expected a list of Grader names")
        return None
    known = judge_grader_names()
    graders = []
    for index, item in enumerate(value):
        if not isinstance(item, str) or not item:
            problems.append(f"{where}[{index}]: expected a non-empty Grader name")
            continue
        if item not in known:
            problems.append(
                f"{where}: unknown judge-based Grader {item!r}; known Graders: " + ", ".join(known)
            )
            continue
        graders.append(item)
    repeated = sorted({name for name in graders if graders.count(name) > 1})
    if repeated:
        problems.append(f"{where}: Grader {repeated[0]!r} was listed twice")
    return tuple(graders)


def _parse_label_line(
    value: dict[str, Any],
    where: str,
    graders: Sequence[str],
    problems: list[str],
) -> LabelEntry | None:
    """Validate one label line, collecting every problem."""
    errors_before = len(problems)
    collect(problems, check_fields, value, _LABEL_FIELDS, where, required=_LABEL_FIELDS)
    if "type" in value and value["type"] != "label":
        problems.append(f"{where}: type must be 'label', got {value['type']!r}")
    question_id = collect(problems, string_field, value, "id", where) if "id" in value else None
    if question_id is not None and not question_id.strip():
        problems.append(f"{where}: field 'id' must not be empty")
    labels: dict[str, bool] = {}
    if "labels" in value:
        raw_labels = value["labels"]
        if not isinstance(raw_labels, dict):
            problems.append(f"{where}: field 'labels' must be an object")
        else:
            for name, flag in raw_labels.items():
                if not isinstance(name, str) or not name:
                    problems.append(f"{where}: a Grader name must be a non-empty string")
                    continue
                if name not in graders:
                    listed = ", ".join(graders) if graders else "(none)"
                    problems.append(
                        f"{where}: label names Grader {name!r}, which is not in this "
                        f"file's 'graders' ({listed})"
                    )
                    continue
                if not isinstance(flag, bool):
                    problems.append(f"{where}: label {name!r} must be a boolean")
                    continue
                labels[name] = flag
    labelled_at = (
        collect(problems, string_field, value, "labelled_at", where)
        if "labelled_at" in value
        else None
    )
    if len(problems) > errors_before or question_id is None or labelled_at is None:
        return None
    return LabelEntry(id=question_id, labels=labels, labelled_at=labelled_at)


def _render_label_file(label_file: LabelFile) -> str:
    """Render the header and every label line, one JSON object per line."""
    lines = [json.dumps(_header_record(label_file), ensure_ascii=False)]
    lines += [
        json.dumps(_label_record(entry), ensure_ascii=False) for entry in label_file.labels.values()
    ]
    return "\n".join(lines) + "\n"


def _header_record(label_file: LabelFile) -> dict[str, Any]:
    """Build the header line of a label file."""
    return {
        "schema_version": LABEL_SCHEMA_VERSION,
        "type": "labels",
        "run": {
            "path": label_file.run.path,
            "sha256": label_file.run.sha256,
            "run_id": label_file.run.run_id,
            "config": label_file.run.config,
            "judge_model": label_file.run.judge_model,
        },
        "golden_set": {
            "path": label_file.golden_set.path,
            "sha256": label_file.golden_set.sha256,
        },
        "sample": {
            "size": label_file.sample.size,
            "seed": label_file.sample.seed,
        },
        "graders": list(label_file.graders),
        "labeller": label_file.labeller,
        "created_at": label_file.created_at,
    }


def _label_record(entry: LabelEntry) -> dict[str, Any]:
    """Build one labelled-question line."""
    return {
        "type": "label",
        "id": entry.id,
        "labels": dict(entry.labels),
        "labelled_at": entry.labelled_at,
    }
