"""Re-grade kept answer Ablation Runs without asking their questions again.

The results file keeps every answer and citation but not the Chunk text, so a
source-based Grader needs each cited Chunk read back from Trelis. A citation
the run did not retrieve, or a Chunk that is gone, becomes a ``grader_error``
on that one question rather than aborting the run; an unanswered or errored
question is copied through unchanged.

Planning (loading the runs, checking each Golden Set, choosing the outputs) is
separate from execution so the CLI fails before any request rather than
half-way through a paid regrade.
"""

from __future__ import annotations

from collections.abc import Callable, Mapping, Sequence
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, replace
from pathlib import Path
from typing import TYPE_CHECKING

import httpx

from .ablation_run import (
    AblationRunFile,
    GradeSummary,
    QuestionResult,
    QuestionStatus,
    RunKind,
    file_sha256,
    load_ablation_run,
    utc_now,
    write_ablation_run,
)
from .client import Chunk, Citation, RetrievedChunk, TrelisError
from .golden import GoldenQuestion, load_golden_set
from .graders import (
    CITATION_PRECISION,
    FAITHFULNESS,
    Grade,
    Grader,
    GradeStatus,
    GradingInput,
    build_graders,
    validate_grader_names,
)
from .judge import Judge

if TYPE_CHECKING:
    from .judge_specs import JudgeSpec

SOURCE_GRADERS = frozenset({FAITHFULNESS, CITATION_PRECISION})
"""The Graders that read the cited Chunks, so a regrade must fetch them."""


@dataclass(frozen=True)
class RegradeTarget:
    """One kept answer run and the Golden Set its output is graded against."""

    path: Path
    output_path: Path
    run_file: AblationRunFile
    golden_by_id: Mapping[str, GoldenQuestion]

    def grader_names(self, explicit: Sequence[str] | None) -> tuple[str, ...]:
        """Return the Graders to re-run: the explicit ones or those the run recorded."""
        if explicit is not None:
            return tuple(explicit)
        return tuple(self.run_file.run.graders)


@dataclass(frozen=True)
class RegradeOutcome:
    """One written regraded file, as the CLI reports it."""

    config: str
    scored: int
    path: Path


def plan_regrades(
    results: Sequence[Path],
    *,
    golden: Path | None,
    out_dir: Path,
) -> list[RegradeTarget]:
    """Load the runs, verify each Golden Set and choose each output path.

    Everything that can fail without a request is checked here: a results file
    that is not an answer run, two outputs sharing a name, an output that
    would overwrite its input, and a Golden Set whose sha256 disagrees with the
    header. ``golden`` overrides the path each header recorded.
    """
    if not results:
        raise ValueError("regrade needs at least one RESULTS file")
    if out_dir.exists() and not out_dir.is_dir():
        raise ValueError(f"--out must be a directory, but {out_dir} is not")

    loaded = [(path, load_ablation_run(path)) for path in results]
    for path, run_file in loaded:
        if run_file.run.kind is not RunKind.ANSWER:
            raise ValueError(
                f"{path}: regrade needs an answer Ablation Run, got a {run_file.run.kind.value} run"
            )

    names = [path.name for path, _ in loaded]
    repeated = sorted({name for name in names if names.count(name) > 1})
    if repeated:
        raise ValueError(
            f"--out would write one file name more than once: {repeated[0]!r}; "
            "give the inputs distinct names"
        )
    overwritten = [path for path, _ in loaded if (out_dir / path.name).resolve() == path.resolve()]
    if overwritten:
        raise ValueError(
            f"--out {out_dir} would overwrite {overwritten[0]}; choose another directory"
        )

    golden_paths: dict[Path, Path] = {}
    for path, run_file in loaded:
        golden_path = golden or Path(run_file.golden_set.path)
        try:
            golden_sha256 = file_sha256(golden_path)
        except OSError as exc:
            raise ValueError(f"{path}: cannot read its Golden Set {golden_path}: {exc}") from exc
        if run_file.golden_set.sha256 != golden_sha256:
            raise ValueError(
                f"{golden_path}: sha256 {golden_sha256} does not match the Golden Set "
                f"sha256 {run_file.golden_set.sha256} recorded in {path}"
            )
        golden_paths[path] = golden_path
    golden_by_path = {
        str(golden_path): {question.id: question for question in load_golden_set(golden_path)}
        for golden_path in dict.fromkeys(golden_paths.values())
    }
    return [
        RegradeTarget(
            path=path,
            output_path=out_dir / path.name,
            run_file=run_file,
            golden_by_id=golden_by_path[str(golden_paths[path])],
        )
        for path, run_file in loaded
    ]


def required_grader_names(
    targets: Sequence[RegradeTarget], graders: Sequence[str] | None
) -> tuple[str, ...]:
    """Return every Grader the targets will re-run, for the judge setup check."""
    return tuple(dict.fromkeys(name for target in targets for name in target.grader_names(graders)))


def regrade_targets(
    targets: Sequence[RegradeTarget],
    graders: Sequence[str] | None,
    judge: Judge | Mapping[str, Judge] | None,
    fetch_chunk: Callable[[str], Chunk],
    *,
    judge_model: str | None,
    specs: Mapping[str, JudgeSpec] | None = None,
    concurrency: int = 1,
) -> list[RegradeOutcome]:
    """Re-grade and write every target, returning one outcome per results file."""
    outcomes = []
    for target in targets:
        names = target.grader_names(graders)
        try:
            built = build_graders(names, judge, specs=specs)
        except ValueError as exc:
            raise ValueError(f"{target.path}: {exc}") from exc
        try:
            regraded, scored = regrade_answer_run(
                target.run_file,
                target.golden_by_id,
                built,
                fetch_chunk,
                judge_model=judge_model,
                regraded_from=target.path.name,
                concurrency=concurrency,
            )
        except ValueError as exc:
            raise ValueError(f"{target.path}: {exc}") from exc
        write_ablation_run(target.output_path, regraded)
        outcomes.append(
            RegradeOutcome(
                config=target.run_file.run.config.name,
                scored=scored,
                path=target.output_path,
            )
        )
    return outcomes


def regrade_answer_run(
    run_file: AblationRunFile,
    golden_by_id: Mapping[str, GoldenQuestion],
    graders: Sequence[Grader],
    fetch_chunk: Callable[[str], Chunk],
    *,
    judge_model: str | None,
    regraded_from: str,
    concurrency: int = 1,
    now: Callable[[], str] = utc_now,
) -> tuple[AblationRunFile, int]:
    """Re-grade every answered question, returning the new file and its count.

    Only the named Graders' verdicts are replaced; a Grader the run recorded
    but the caller did not select keeps its stored Grade. The summary's Grader
    means and counts are recomputed from the merged Grades. ``fetch_chunk`` is
    called only when a selected Grader reads sources, and once per distinct
    cited Chunk of a question.
    """
    run = run_file.run
    if run.kind is not RunKind.ANSWER:
        raise ValueError(f"regrade needs an answer Ablation Run, got a {run.kind.value} run")
    if not run_file.sha256:
        raise ValueError("the answer run file needs its sha256; load it from disk before regrading")
    names = tuple(grader.name for grader in graders)
    if not names:
        raise ValueError("regrade needs at least one Grader")
    validate_grader_names(names)
    missing = sorted(
        {
            question.id
            for question in run.questions
            if question.status is QuestionStatus.SCORED and question.id not in golden_by_id
        }
    )
    if missing:
        raise ValueError("the Golden Set is missing question(s): " + ", ".join(missing))

    def regrade_one(question: QuestionResult) -> QuestionResult:
        if question.status is not QuestionStatus.SCORED:
            return question
        return _regrade_question(question, golden_by_id[question.id], graders, fetch_chunk)

    if concurrency == 1:
        questions = tuple(regrade_one(question) for question in run.questions)
    else:
        with ThreadPoolExecutor(max_workers=concurrency) as executor:
            questions = tuple(executor.map(regrade_one, run.questions))

    all_names = tuple(dict.fromkeys((*run.graders, *names)))
    grader_versions = {name: run.grader_version(name) for name in all_names}
    grader_versions.update({grader.name: grader.version for grader in graders})
    grader_fingerprints = dict(run.grader_fingerprints)
    grader_fingerprints.update(
        {grader.name: grader.fingerprint for grader in graders if grader.fingerprint is not None}
    )
    summary = replace(
        run.summary,
        grades={name: GradeSummary.from_questions(name, questions) for name in all_names},
    )
    regraded = AblationRunFile(
        run_id=run_file.run_id,
        golden_set=run_file.golden_set,
        manifest=run_file.manifest,
        base_url=run_file.base_url,
        harness_version=run_file.harness_version,
        run=replace(
            run,
            questions=questions,
            summary=summary,
            judge_model=judge_model if judge_model is not None else run.judge_model,
            graders=all_names,
            grader_versions=grader_versions,
            grader_fingerprints=grader_fingerprints,
        ),
        regraded_at=now(),
        regraded_from=regraded_from,
        regraded_from_sha256=run_file.sha256,
    )
    return regraded, sum(
        1 for question in run.questions if question.status is QuestionStatus.SCORED
    )


def _regrade_question(
    question: QuestionResult,
    golden: GoldenQuestion,
    graders: Sequence[Grader],
    fetch_chunk: Callable[[str], Chunk],
) -> QuestionResult:
    """Run the selected Graders over one stored answer, replacing their Grades."""
    citations = question.citations
    retrieved: tuple[RetrievedChunk, ...] = ()
    source_error: str | None = None
    if citations and any(grader.name in SOURCE_GRADERS for grader in graders):
        stored_chunk_ids = {record.chunk_id for record in question.retrieved}
        outside = next(
            (citation for citation in citations if citation.chunk_id not in stored_chunk_ids),
            None,
        )
        if outside is not None:
            source_error = f"citation [{outside.marker}] does not name a retrieved Chunk"
        else:
            try:
                retrieved = _fetch_cited_chunks(citations, fetch_chunk)
            except _ChunkFetchError as exc:
                source_error = (
                    f"citation [{exc.citation.marker}] Chunk {exc.citation.chunk_id} "
                    f"could not be fetched: {exc.cause}"
                )

    grading_input = GradingInput(
        question=golden.question,
        expected_answer=golden.expected_answer,
        answer=question.answer or "",
        citations=citations,
        retrieved=retrieved,
    )
    fresh: dict[str, Grade] = {}
    for grader in graders:
        if source_error is not None and grader.name in SOURCE_GRADERS:
            fresh[grader.name] = Grade(
                score=None,
                rationale=source_error,
                status=GradeStatus.GRADER_ERROR,
            )
        else:
            fresh[grader.name] = grader.grade(grading_input)
    grades = dict(question.grades)
    grades.update(fresh)
    return replace(question, grades=grades)


class _ChunkFetchError(Exception):
    """A cited Chunk's text could not be read back from Trelis."""

    def __init__(self, citation: Citation, cause: Exception):
        self.citation = citation
        self.cause = cause
        super().__init__(str(cause))


def _fetch_cited_chunks(
    citations: Sequence[Citation], fetch_chunk: Callable[[str], Chunk]
) -> tuple[RetrievedChunk, ...]:
    """Read each distinct cited Chunk once, as the Graders' retrieved sources."""
    chunks: dict[str, RetrievedChunk] = {}
    for citation in citations:
        if citation.chunk_id in chunks:
            continue
        try:
            chunk = fetch_chunk(citation.chunk_id)
        except (TrelisError, httpx.HTTPError) as exc:
            raise _ChunkFetchError(citation, exc) from exc
        chunks[citation.chunk_id] = RetrievedChunk(
            chunk_id=chunk.id,
            document_id=chunk.document_id,
            seq=chunk.seq,
            content=chunk.content,
            context_header=chunk.context_header,
            score=0.0,
            scores={},
        )
    return tuple(chunks.values())
