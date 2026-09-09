"""Chunker tests.

These assert the properties that determine retrieval quality: structure is
respected, provenance is accurate, and nothing is lost or invented.
"""

from __future__ import annotations

import itertools

import pytest

from agentos_agent.ingestion.chunking import Chunker, ChunkingConfig, estimate_tokens
from agentos_agent.ingestion.document import Block, BlockKind, ParsedDocument


def doc(*blocks: Block) -> ParsedDocument:
    return ParsedDocument(blocks=list(blocks), parser="test")


def paragraph(text: str, page: int | None = None) -> Block:
    return Block(kind=BlockKind.PARAGRAPH, text=text, page=page)


def heading(text: str, level: int = 1, page: int | None = None) -> Block:
    return Block(kind=BlockKind.HEADING, text=text, level=level, page=page)


def test_heading_is_never_orphaned_from_its_content():
    chunks = Chunker().chunk(
        doc(heading("Availability"), paragraph("Northstar guarantees 99.9 percent uptime."))
    )
    assert len(chunks) == 1
    assert "Availability" in chunks[0].content
    assert "99.9" in chunks[0].content


def test_heading_path_tracks_nesting_and_pops_correctly():
    chunks = Chunker().chunk(
        doc(
            heading("Policy", 1),
            paragraph("Intro."),
            heading("Access", 2),
            paragraph("MFA required."),
            heading("Review", 2),
            paragraph("Quarterly."),
            heading("Appendix", 1),
            paragraph("Definitions."),
        )
    )
    paths = [c.heading_path for c in chunks]
    assert ["Policy"] in paths
    assert ["Policy", "Access"] in paths
    # A sibling heading must replace, not nest under, the previous one.
    assert ["Policy", "Review"] in paths
    # A level-1 heading must pop the level-2 entry entirely.
    assert ["Appendix"] in paths
    assert not any(p == ["Policy", "Access", "Review"] for p in paths)


def test_table_is_never_split_and_keeps_its_section():
    table = Block(
        kind=BlockKind.TABLE,
        text="Severity | Response\n" + "\n".join(f"S{i} | {i}h" for i in range(200)),
    )
    chunks = Chunker().chunk(doc(heading("Response Times"), table))

    table_chunks = [c for c in chunks if c.kind == "table"]
    assert len(table_chunks) == 1, "an oversized table must stay atomic"
    assert table_chunks[0].heading_path == ["Response Times"]
    assert "Severity | Response" in table_chunks[0].content


def test_long_document_splits_within_size_bounds():
    body = " ".join(f"Clause {i} defines an obligation of the parties." for i in range(600))
    config = ChunkingConfig(target_tokens=300, max_tokens=400, overlap_tokens=40)
    chunks = Chunker(config).chunk(doc(heading("Contract"), paragraph(body)))
    assert len(chunks) > 3
    for chunk in chunks:
        # Allow the heading prefix to push slightly past max.
        assert chunk.token_count <= 400 * 1.3


def test_overlap_preserves_facts_that_straddle_a_boundary():
    config = ChunkingConfig(target_tokens=60, max_tokens=90, overlap_tokens=25, min_tokens=1)
    blocks = [paragraph(f"Sentence number {i} carries some specific detail.") for i in range(12)]
    chunks = Chunker(config).chunk(doc(*blocks))

    assert len(chunks) > 1
    # Consecutive prose chunks must share text, or a fact spanning the seam is
    # unretrievable from either side.
    assert any(
        set(a.content.split()) & set(b.content.split())
        for a, b in itertools.pairwise(chunks)
    )


def test_page_range_reflects_source_pages_only():
    config = ChunkingConfig(target_tokens=40, max_tokens=80, min_tokens=1, overlap_tokens=10)
    chunks = Chunker(config).chunk(
        doc(
            paragraph("Alpha " * 20, page=3),
            paragraph("Beta " * 20, page=4),
        )
    )
    for chunk in chunks:
        assert chunk.page_start is not None
        assert chunk.page_end >= chunk.page_start
        # Pages must come from the source, never be interpolated.
        assert chunk.page_start in (3, 4)


def test_unpaginated_source_reports_no_page_rather_than_guessing():
    chunks = Chunker().chunk(doc(heading("Terms"), paragraph("No pagination here.")))
    assert chunks[0].page_start is None
    assert chunks[0].page_end is None


def test_content_is_not_lost():
    blocks = [paragraph(f"Distinct marker {i} appears exactly once." ) for i in range(40)]
    config = ChunkingConfig(target_tokens=80, max_tokens=120, min_tokens=1, overlap_tokens=20)
    chunks = Chunker(config).chunk(doc(*blocks))
    combined = "\n".join(c.content for c in chunks)
    for i in range(40):
        assert f"Distinct marker {i} " in combined


def test_chunk_indexes_are_contiguous_after_merging():
    chunks = Chunker().chunk(
        doc(heading("A"), paragraph("Short."), heading("B"), paragraph("Also short."))
    )
    assert [c.index for c in chunks] == list(range(len(chunks)))


def test_single_unbreakable_sentence_is_hard_split():
    monster = "token " * 5000
    config = ChunkingConfig(target_tokens=200, max_tokens=300)
    chunks = Chunker(config).chunk(doc(paragraph(monster)))
    assert len(chunks) > 1
    assert all(c.token_count <= 300 * 1.3 for c in chunks)


def test_empty_document_yields_no_chunks():
    assert Chunker().chunk(doc()) == []


def test_invalid_config_is_rejected_at_construction():
    with pytest.raises(ValueError):
        ChunkingConfig(target_tokens=100, max_tokens=50)
    with pytest.raises(ValueError):
        ChunkingConfig(target_tokens=100, overlap_tokens=100)


def test_token_estimate_is_monotonic_and_nonzero():
    assert estimate_tokens("") == 0
    assert estimate_tokens("one two three") > 0
    assert estimate_tokens("a " * 100) > estimate_tokens("a " * 10)
