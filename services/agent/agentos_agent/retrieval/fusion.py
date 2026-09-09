"""Reciprocal Rank Fusion.

RRF combines rankings without needing their scores to be comparable, which is
exactly the situation here: pgvector cosine similarity and ts_rank_cd live on
unrelated scales, and normalising them against each other would be arbitrary.
RRF uses only rank position, so it is robust to that mismatch and to outlier
scores.

    score(d) = sum over rankings r of  weight_r / (k + rank_r(d))

k dampens the influence of top positions; k=60 is the value from Cormack et al.
(2009) and is the de facto default.
"""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import replace

from agentos_agent.retrieval.store import RetrievedChunk

RRF_K = 60


def reciprocal_rank_fusion(
    rankings: Sequence[Sequence[RetrievedChunk]],
    *,
    weights: Sequence[float] | None = None,
    k: int = RRF_K,
    limit: int | None = None,
) -> list[RetrievedChunk]:
    """Fuse ranked lists into one, merging duplicate chunks.

    A chunk found by several rankings keeps the individual ranks and scores from
    each, so retrieval diagnostics can show exactly why it surfaced.
    """
    if weights is None:
        weights = [1.0] * len(rankings)
    if len(weights) != len(rankings):
        raise ValueError("weights must match the number of rankings")

    merged: dict[str, RetrievedChunk] = {}
    scores: dict[str, float] = {}

    for ranking, weight in zip(rankings, weights, strict=True):
        for position, chunk in enumerate(ranking, start=1):
            key = str(chunk.chunk_id)
            scores[key] = scores.get(key, 0.0) + weight / (k + position)
            if key in merged:
                merged[key] = _combine(merged[key], chunk)
            else:
                merged[key] = chunk

    fused = [replace(merged[key], fusion_score=score) for key, score in scores.items()]
    fused.sort(key=lambda c: c.fusion_score, reverse=True)
    return fused[:limit] if limit is not None else fused


def _combine(existing: RetrievedChunk, incoming: RetrievedChunk) -> RetrievedChunk:
    """Keep whichever ranking signals each side actually carries."""
    return replace(
        existing,
        vector_rank=(
            existing.vector_rank if existing.vector_rank is not None else incoming.vector_rank
        ),
        lexical_rank=(
            existing.lexical_rank if existing.lexical_rank is not None else incoming.lexical_rank
        ),
        vector_score=(
            existing.vector_score if existing.vector_score is not None else incoming.vector_score
        ),
        lexical_score=(
            existing.lexical_score if existing.lexical_score is not None else incoming.lexical_score
        ),
    )
