"""Reciprocal rank fusion tests."""

from __future__ import annotations

import uuid

from agentos_agent.retrieval.fusion import reciprocal_rank_fusion
from agentos_agent.retrieval.store import RetrievedChunk


def chunk(name: str, **scores) -> RetrievedChunk:
    return RetrievedChunk(
        chunk_id=uuid.uuid5(uuid.NAMESPACE_OID, name),
        document_id=uuid.uuid4(),
        document_version_id=uuid.uuid4(),
        filename=f"{name}.md",
        content=name,
        heading_path=["Section"],
        page_start=None,
        page_end=None,
        kind="prose",
        version=1,
        **scores,
    )


def test_document_ranked_well_by_both_modalities_wins():
    a, b, c = chunk("a"), chunk("b"), chunk("c")
    fused = reciprocal_rank_fusion([[a, b, c], [c, a, b]])
    # 'a' is 1st and 2nd; 'c' is 3rd and 1st. Consistency beats a single spike.
    assert fused[0].chunk_id == a.chunk_id


def test_scores_on_incomparable_scales_do_not_distort_fusion():
    # Cosine similarity ~0.8 and ts_rank_cd ~0.05 must not be added directly.
    strong_lexical = chunk("lex", lexical_score=0.05, lexical_rank=1)
    strong_vector = chunk("vec", vector_score=0.83, vector_rank=1)
    fused = reciprocal_rank_fusion([[strong_vector], [strong_lexical]])
    assert len({round(c.fusion_score, 9) for c in fused}) == 1


def test_duplicate_chunk_retains_both_rankings_signals():
    from dataclasses import replace

    base = chunk("shared")
    as_vector = replace(base, vector_rank=1, vector_score=0.9)
    as_lexical = replace(base, lexical_rank=2, lexical_score=0.3)

    fused = reciprocal_rank_fusion([[as_vector], [as_lexical]])
    assert len(fused) == 1
    merged = fused[0]
    # Diagnostics must be able to show why a chunk surfaced in both indexes.
    assert merged.vector_rank == 1 and merged.lexical_rank == 2
    assert merged.vector_score == 0.9 and merged.lexical_score == 0.3


def test_weights_shift_the_balance():
    a, b = chunk("a"), chunk("b")
    lexical_heavy = reciprocal_rank_fusion([[a], [b]], weights=[0.1, 5.0])
    assert lexical_heavy[0].chunk_id == b.chunk_id


def test_limit_and_empty_inputs():
    chunks = [chunk(str(i)) for i in range(10)]
    assert len(reciprocal_rank_fusion([chunks], limit=3)) == 3
    assert reciprocal_rank_fusion([]) == []
    assert reciprocal_rank_fusion([[], []]) == []


def test_fusion_scores_are_descending():
    chunks = [chunk(str(i)) for i in range(6)]
    fused = reciprocal_rank_fusion([chunks, list(reversed(chunks))])
    scores = [c.fusion_score for c in fused]
    assert scores == sorted(scores, reverse=True)
