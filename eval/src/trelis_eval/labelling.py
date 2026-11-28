"""The interactive loop that collects a person's labels for sampled answers.

It shows the question, the expected answer, the answer and its cited sources,
never a Grade or its rationale, and rewrites the label file after every
completed question so the same command can resume.
"""

from __future__ import annotations

import sys
from collections.abc import Callable, Mapping, Sequence
from dataclasses import replace
from pathlib import Path
from typing import TextIO

from .ablation_run import AblationRunFile, QuestionResult, utc_now
from .calibration import LabelEntry, LabelFile, write_label_file
from .client import Chunk, TrelisError
from .golden import GoldenQuestion
from .graders import grade_is_ok, grader_label_question


def label_questions(
    run_file: AblationRunFile,
    golden_by_id: Mapping[str, GoldenQuestion],
    label_file: LabelFile,
    sample: Sequence[QuestionResult],
    labels_path: str | Path,
    fetch_chunk: Callable[[str], Chunk],
    *,
    input_fn: Callable[[], str] | None = None,
    output: TextIO | None = None,
    clock: Callable[[], str] = utc_now,
) -> LabelFile:
    """Ask one person about every unlabelled sampled question, saving after each.

    ``input_fn`` and ``output`` are injected so tests drive the loop without a
    TTY; ``fetch_chunk`` is the CLI's ``TrelisClient.get_chunk``, and a 404 is
    shown as ``not readable`` instead of failing the run. The loop never shows
    a Grade's score, status or rationale.
    """
    read = input if input_fn is None else input_fn
    out = sys.stdout if output is None else output
    labels_path = Path(labels_path)
    questions_by_id = {question.id: question for question in run_file.run.questions}

    write_label_file(labels_path, label_file)
    completed = sum(1 for question in sample if question.id in label_file.labels)
    if not sample:
        out.write("No sampled questions to label.\n")
        return label_file
    if completed == len(sample):
        out.write(f"All {len(sample)} sampled questions are already labelled.\n")
        return label_file
    if completed:
        out.write(f"Resuming with {completed} of {len(sample)} sampled questions labelled.\n")

    current = label_file
    chunks: dict[str, Chunk | None] = {}
    for position, sampled in enumerate(sample, start=1):
        if sampled.id in current.labels:
            continue
        result = questions_by_id.get(sampled.id)
        if result is None:
            raise ValueError(f"question {sampled.id!r} is not in the answer run")
        golden = golden_by_id.get(sampled.id)
        if golden is None:
            raise ValueError(f"question {sampled.id!r} is not in the Golden Set")

        _write_question(out, position, len(sample), golden, result, fetch_chunk, chunks)
        labels: dict[str, bool] = {}
        quit_requested = False
        for grader in current.graders:
            if not grade_is_ok(result.grades.get(grader)):
                continue
            answer = _ask(out, read, grader)
            if answer == "q":
                quit_requested = True
                break
            if answer == "s":
                continue
            labels[grader] = answer == "y"
        if quit_requested:
            out.write("Saved; run the same command to continue.\n")
            return current

        entries = dict(current.labels)
        entries[sampled.id] = LabelEntry(
            id=sampled.id,
            labels=labels,
            labelled_at=clock(),
        )
        current = replace(current, labels=entries)
        write_label_file(labels_path, current)
    return current


def _write_question(
    out: TextIO,
    position: int,
    total: int,
    golden: GoldenQuestion,
    result: QuestionResult,
    fetch_chunk: Callable[[str], Chunk],
    chunks: dict[str, Chunk | None],
) -> None:
    """Show one question, its expected answer, the answer and its cited sources."""
    out.write(f"{position}/{total}\n")
    out.write(f"Question: {golden.question}\n")
    out.write(f"Expected answer: {golden.expected_answer}\n")
    out.write(f"Answer: {result.answer or ''}\n")
    if not result.citations:
        out.write("Sources: none cited\n")
    else:
        out.write("Sources:\n")
        for citation in result.citations:
            chunk = _chunk_for(citation.chunk_id, fetch_chunk, chunks)
            if chunk is None:
                out.write(f"[{citation.marker}] not readable\n")
                continue
            if chunk.context_header:
                out.write(f"[{citation.marker}] {chunk.context_header}\n")
            else:
                out.write(f"[{citation.marker}]\n")
            out.write(f"{chunk.content}\n")
    out.write("\n")


def _chunk_for(
    chunk_id: str,
    fetch_chunk: Callable[[str], Chunk],
    chunks: dict[str, Chunk | None],
) -> Chunk | None:
    """Fetch one cited Chunk once; a 404 means the caller cannot read it."""
    if chunk_id not in chunks:
        try:
            chunks[chunk_id] = fetch_chunk(chunk_id)
        except TrelisError as exc:
            if exc.status != 404:
                raise
            chunks[chunk_id] = None
    return chunks[chunk_id]


def _ask(out: TextIO, read: Callable[[], str], grader: str) -> str:
    """Ask one label question until the person answers y, n, s or q."""
    prompt = grader_label_question(grader)
    while True:
        out.write(f"{grader}: {prompt} [y/n/s/q] ")
        out.flush()
        try:
            answer = read().strip().lower()
        except EOFError:
            out.write("\n")
            return "q"
        if answer in {"y", "n", "s", "q"}:
            return answer
        out.write("Please answer y, n, s or q.\n")
