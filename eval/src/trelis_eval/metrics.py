"""Retrieval metrics and the seeded percentile bootstrap (pure functions, no I/O).

The ranked list holds one ``source_id`` per retrieved Chunk, in rank order;
``None`` is a Chunk whose Document is absent from the ingest manifest. The
relevant collection holds the distinct ``source_id`` values a Golden question
cites as evidence. ``recall_all`` scores a list that is not ranked, such as an
Agent Answer's sources. ``bootstrap_ci`` gives every report estimate its
confidence interval. The formulas are documented in ``eval/docs/metrics.md``.
"""

from __future__ import annotations

import math
import random
from collections.abc import Callable, Collection, Sequence
from fractions import Fraction


def recall_at_k(ranked: Sequence[str | None], relevant: Collection[str], k: int) -> float:
    """Return the share of relevant Documents found among the first ``k`` ranks.

    A Document counts once however many of its Chunks were retrieved; Chunks
    that map to no Document (``None``) are never relevant.
    """
    relevant_set = _relevant_set(relevant)
    _check_k(k)
    found = {
        source_id for source_id in ranked[:k] if source_id is not None and source_id in relevant_set
    }
    return len(found) / len(relevant_set)


def recall_all(ranked: Sequence[str | None], relevant: Collection[str]) -> float:
    """Return the share of relevant Documents found anywhere in ``ranked``.

    Each relevant Document counts once however many of its Chunks appear, so a
    list that is not ranked (an Agent Answer's sources) is still scored.
    """
    relevant_set = _relevant_set(relevant)
    found = {
        source_id for source_id in ranked if source_id is not None and source_id in relevant_set
    }
    return len(found) / len(relevant_set)


def reciprocal_rank(ranked: Sequence[str | None], relevant: Collection[str]) -> float:
    """Return ``1 / rank`` of the first relevant Document, or 0 when none is found."""
    relevant_set = _relevant_set(relevant)
    for rank, source_id in enumerate(ranked, start=1):
        if source_id is not None and source_id in relevant_set:
            return 1.0 / rank
    return 0.0


def ndcg_at_k(ranked: Sequence[str | None], relevant: Collection[str], k: int) -> float:
    """Return binary nDCG@k with one gain per Document, at its first occurrence."""
    relevant_set = _relevant_set(relevant)
    _check_k(k)
    dcg = 0.0
    seen: set[str] = set()
    for rank, source_id in enumerate(ranked[:k], start=1):
        if source_id is None or source_id in seen:
            continue
        seen.add(source_id)
        if source_id in relevant_set:
            dcg += 1.0 / math.log2(rank + 1)
    ideal = sum(1.0 / math.log2(rank + 1) for rank in range(1, min(len(relevant_set), k) + 1))
    return dcg / ideal


def mean(values: Sequence[float]) -> float | None:
    """Return the arithmetic mean, or ``None`` when there is nothing to average."""
    if not values:
        return None
    return sum(values) / len(values)


def bootstrap_ci[T](
    values: Sequence[T],
    statistic: Callable[[Sequence[T]], float],
    *,
    rng: random.Random,
    resamples: int,
    confidence: float = 0.95,
    drop: Callable[[float], bool] | None = None,
) -> tuple[float, float] | None:
    """Return the percentile-bootstrap interval of ``statistic`` over ``values``.

    ``resamples`` resamples of ``values``' length are drawn with replacement
    from ``rng``, the statistic is computed on each, and the bounds are the
    sorted values at rank ``ceil(q * n)`` (1-based, at least 1, ``n`` the kept
    resamples) for ``q = (1 - confidence) / 2`` and its complement. ``drop``
    removes a resample whose statistic is invalid; no kept resample, or no
    values, gives ``None``, and constant values give their statistic at both
    bounds.
    """
    _check_resamples(resamples)
    _check_confidence(confidence)
    if not values:
        return None
    if len(set(values)) == 1:
        fixed = statistic(values)
        if drop is not None and drop(fixed):
            return None
        return fixed, fixed

    estimates = []
    for _ in range(resamples):
        sample = rng.choices(values, k=len(values))
        estimate = statistic(sample)
        if drop is not None and drop(estimate):
            continue
        estimates.append(estimate)
    if not estimates:
        return None
    lower_rank, upper_rank = _bound_ranks(len(estimates), confidence)
    estimates.sort()
    return estimates[lower_rank - 1], estimates[upper_rank - 1]


def nearest_rank_percentile(values: Sequence[float], p: int) -> float | None:
    """Return the nearest-rank percentile, or ``None`` for an empty sequence."""
    if not isinstance(p, int) or isinstance(p, bool) or not 1 <= p <= 100:
        raise ValueError(f"p must be an integer between 1 and 100, got {p!r}")
    if not values:
        return None
    ordered = sorted(values)
    rank = -(-p * len(ordered) // 100)
    return ordered[rank - 1]


def _bound_ranks(resamples: int, confidence: float) -> tuple[int, int]:
    """Return the 1-based sorted-sample ranks of the two confidence bounds.

    The tail is rounded once to basis points, so ``confidence=0.95`` gives
    exactly 2.5%, and the ranks are then computed with integer arithmetic.
    """
    tail = Fraction(round((1.0 - confidence) * 10_000), 20_000)
    lower = max(1, math.ceil(tail * resamples))
    upper = max(1, math.ceil((1 - tail) * resamples))
    return lower, upper


def _check_resamples(resamples: int) -> None:
    """Reject a bootstrap that would draw no resample."""
    if not isinstance(resamples, int) or isinstance(resamples, bool) or resamples < 1:
        raise ValueError(f"resamples must be a positive integer, got {resamples!r}")


def _check_confidence(confidence: float) -> None:
    """Reject a confidence level that has no two-sided interval."""
    if not 0.0 < confidence < 1.0:
        raise ValueError(f"confidence must be between 0 and 1, got {confidence!r}")


def _relevant_set(relevant: Collection[str]) -> set[str]:
    """Return the distinct relevant source_ids, rejecting an empty collection."""
    relevant_set = set(relevant)
    if not relevant_set:
        raise ValueError("relevant must name at least one source_id")
    return relevant_set


def _check_k(k: int) -> None:
    """Reject a cutoff that does not select a rank."""
    if k < 1:
        raise ValueError(f"k must be at least 1, got {k}")
