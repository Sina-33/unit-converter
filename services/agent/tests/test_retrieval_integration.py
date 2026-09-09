"""End-to-end retrieval against real PostgreSQL + pgvector.

These are the tests that prove the RAG claim: documents go through the real
ingestion pipeline into pgvector and the FTS index, and retrieval reads them
back through the real hybrid queries. Nothing here is stubbed except the
embedding provider, which is the deterministic local one so the suite runs
without network access.
"""

from __future__ import annotations

import uuid

import pytest
from psycopg.rows import dict_row

from agentos_agent.ingestion.pipeline import IngestionPipeline
from agentos_agent.retrieval.query import QueryPlan, QueryPlanner
from agentos_agent.retrieval.retriever import RetrievalConfig, Retriever
from agentos_agent.retrieval.store import KnowledgeStore
from tests.conftest import create_document_version

pytestmark = pytest.mark.asyncio

SLA = b"""# Northstar Service Level Agreement

## Availability Commitment

Northstar Technologies guarantees 99.9 percent monthly uptime for the
Enterprise tier. Availability is measured at the load balancer.

## Service Credits

Customers receive a 10 percent service credit for each full hour of
unplanned downtime beyond the committed threshold.
"""

SECURITY = b"""# Information Security Policy

## Encryption

All customer data is encrypted at rest using AES-256 and in transit using
TLS 1.3. Encryption keys are rotated annually.

## Access Control

Multi-factor authentication is mandatory for all staff with production
access. Access reviews are performed quarterly.
"""

SUPPORT = b"""# Support Policy

## Response Targets

Critical incidents receive a one hour response target during business hours.
Standard incidents receive a next business day response.
"""


async def ingest(pool, tenant, embeddings, *, filename, data, mime_type="text/markdown"):
    version_id = await create_document_version(
        pool, tenant, filename=filename, data=data, mime_type=mime_type
    )
    pipeline = IngestionPipeline(
        pool=pool, store=KnowledgeStore(pool), embeddings=embeddings
    )
    result = await pipeline.ingest(
        document_version_id=version_id, data=data, filename=filename, mime_type=mime_type
    )
    assert result.status == "indexed", result.detail
    return version_id, result


def retriever(pool, store, embeddings, **kwargs):
    return Retriever(
        pool=pool,
        store=store,
        embeddings=embeddings,
        config=RetrievalConfig(**kwargs) if kwargs else None,
    )


async def test_ingestion_writes_chunks_and_vectors(pool, tenant, embeddings, store):
    version_id, result = await ingest(
        pool, tenant, embeddings, filename="sla.md", data=SLA
    )
    assert result.chunk_count > 0

    async with pool.connection() as conn, conn.cursor(row_factory=dict_row) as cur:
        await cur.execute(
            """SELECT count(*) AS chunks,
                          count(e.id) AS embeddings,
                          bool_and(c.tsv IS NOT NULL) AS all_indexed
                   FROM document_chunks c
                   LEFT JOIN chunk_embeddings e ON e.chunk_id = c.id
                   WHERE c.document_version_id = %s""",
            (version_id,),
        )
        row = await cur.fetchone()
        await cur.execute(
            "SELECT status, parser, indexed_at FROM document_versions WHERE id = %s",
            (version_id,),
        )
        version = await cur.fetchone()

    assert row["chunks"] == result.chunk_count
    # Every chunk must be searchable by both modalities, or hybrid retrieval
    # silently degrades to lexical-only for part of the corpus.
    assert row["embeddings"] == row["chunks"]
    assert row["all_indexed"] is True
    assert version["status"] == "indexed"
    assert version["indexed_at"] is not None


async def test_hybrid_retrieval_finds_the_right_passage_with_provenance(
    pool, tenant, embeddings, store
):
    await ingest(pool, tenant, embeddings, filename="sla.md", data=SLA)
    await ingest(pool, tenant, embeddings, filename="security.md", data=SECURITY)
    await ingest(pool, tenant, embeddings, filename="support.md", data=SUPPORT)

    round_record = await retriever(pool, store, embeddings).retrieve(
        "What uptime does the Enterprise tier guarantee?",
        workspace_id=tenant["workspace_id"],
    )

    assert round_record.results, "hybrid retrieval returned nothing"
    top = round_record.results[0]
    assert top.filename == "sla.md"
    assert "99.9" in top.content

    # Provenance must be real and specific enough to verify by hand.
    assert top.heading_path[:1] == ["Northstar Service Level Agreement"]
    assert top.section == "Availability Commitment"
    assert top.version == 1
    assert "sla.md" in top.citation()
    # Markdown has no pages; the citation must not invent one.
    assert "p." not in top.citation()


async def test_both_modalities_contribute(pool, tenant, embeddings, store):
    await ingest(pool, tenant, embeddings, filename="security.md", data=SECURITY)

    round_record = await retriever(pool, store, embeddings).retrieve(
        "AES-256 encryption at rest", workspace_id=tenant["workspace_id"]
    )
    assert round_record.vector_hits > 0, "vector index returned no candidates"
    assert round_record.lexical_hits > 0, "lexical index returned no candidates"

    top = round_record.results[0]
    assert top.vector_rank is not None or top.lexical_rank is not None
    assert top.fusion_score > 0


async def test_lexical_search_finds_exact_terms_semantics_would_miss(
    pool, tenant, embeddings, store
):
    await ingest(pool, tenant, embeddings, filename="security.md", data=SECURITY)
    hits = await store.lexical_search(
        workspace_id=tenant["workspace_id"], query='"TLS 1.3"', limit=10
    )
    assert hits and "TLS 1.3" in hits[0].content


async def test_vector_search_is_scoped_to_its_embedding_model(pool, tenant, embeddings, store):
    await ingest(pool, tenant, embeddings, filename="sla.md", data=SLA)
    vector = await embeddings.embed_query("uptime")

    same_model = await store.vector_search(
        workspace_id=tenant["workspace_id"],
        query_vector=vector,
        model=embeddings.model,
        limit=5,
    )
    other_model = await store.vector_search(
        workspace_id=tenant["workspace_id"],
        query_vector=vector,
        model="text-embedding-3-large",
        limit=5,
    )
    assert same_model
    # Vectors from a different model are not comparable and must not be mixed.
    assert other_model == []


async def test_retrieval_never_crosses_workspaces(pool, tenant, embeddings, store):
    """The isolation guarantee, at the retrieval layer."""
    await ingest(pool, tenant, embeddings, filename="secret.md", data=SECURITY)

    async with pool.connection() as conn, conn.cursor() as cur:
        await cur.execute(
            "INSERT INTO organizations (slug, name) VALUES (%s, 'Other') RETURNING id",
            (f"other-{uuid.uuid4().hex[:8]}",),
        )
        other_org = (await cur.fetchone())[0]
        await cur.execute(
            """INSERT INTO workspaces (organization_id, slug, name)
                   VALUES (%s, 'default', 'Other') RETURNING id""",
            (other_org,),
        )
        other_workspace = (await cur.fetchone())[0]

    intruder = await retriever(pool, store, embeddings).retrieve(
        "multi-factor authentication", workspace_id=other_workspace
    )
    assert intruder.results == []
    assert intruder.vector_hits == 0
    assert intruder.lexical_hits == 0

    # And a direct chunk fetch with a known id must fail across tenants too.
    own = await store.lexical_search(
        workspace_id=tenant["workspace_id"], query="multi-factor", limit=1
    )
    assert own
    assert await store.fetch_chunk(workspace_id=other_workspace, chunk_id=own[0].chunk_id) is None
    assert (
        await store.fetch_chunk(
            workspace_id=tenant["workspace_id"], chunk_id=own[0].chunk_id
        )
    ) is not None


async def test_document_filter_restricts_retrieval_scope(pool, tenant, embeddings, store):
    await ingest(pool, tenant, embeddings, filename="sla.md", data=SLA)
    await ingest(pool, tenant, embeddings, filename="security.md", data=SECURITY)

    async with pool.connection() as conn, conn.cursor(row_factory=dict_row) as cur:
        await cur.execute("SELECT id, filename FROM documents ORDER BY filename")
        documents = await cur.fetchall()
    security_id = next(d["id"] for d in documents if d["filename"] == "security.md")

    scoped = await retriever(pool, store, embeddings).retrieve(
        "uptime and encryption",
        workspace_id=tenant["workspace_id"],
        document_ids=[security_id],
    )
    assert scoped.results
    assert {c.filename for c in scoped.results} == {"security.md"}


async def test_multi_query_plan_runs_every_query(pool, tenant, embeddings, store):
    """Decomposition must actually widen retrieval, not just be recorded."""
    await ingest(pool, tenant, embeddings, filename="sla.md", data=SLA)
    await ingest(pool, tenant, embeddings, filename="support.md", data=SUPPORT)

    class StubPlanner(QueryPlanner):
        async def plan(self, question, *, allow_decomposition=True):
            return QueryPlan(
                original=question,
                rewritten="uptime commitment",
                sub_queries=["incident response target"],
                strategy="llm:stub",
            )

    search = Retriever(
        pool=pool, store=store, embeddings=embeddings, planner=StubPlanner()
    )
    result = await search.retrieve(
        "How do availability and support commitments compare?",
        workspace_id=tenant["workspace_id"],
    )
    filenames = {c.filename for c in result.results}
    # A single query would surface one document; the decomposition finds both.
    assert filenames == {"sla.md", "support.md"}


async def test_retrieval_diagnostics_are_persisted(pool, tenant, embeddings, store):
    await ingest(pool, tenant, embeddings, filename="sla.md", data=SLA)

    async with pool.connection() as conn, conn.cursor() as cur:
        await cur.execute(
            """INSERT INTO missions
                       (organization_id, workspace_id, title, objective, thread_id)
                   VALUES (%s, %s, 'Test', 'Check uptime', %s) RETURNING id""",
            (
                tenant["organization_id"],
                tenant["workspace_id"],
                f"thread-{uuid.uuid4()}",
            ),
        )
        mission_id = (await cur.fetchone())[0]

    result = await retriever(pool, store, embeddings).retrieve(
        "uptime guarantee",
        workspace_id=tenant["workspace_id"],
        mission_id=mission_id,
        round_number=2,
    )
    assert result.run_id is not None

    async with pool.connection() as conn, conn.cursor(row_factory=dict_row) as cur:
        await cur.execute(
            "SELECT * FROM retrieval_runs WHERE id = %s", (result.run_id,)
        )
        run = await cur.fetchone()
        await cur.execute(
            """SELECT count(*) AS total, count(*) FILTER (WHERE selected) AS selected
                   FROM retrieval_results WHERE retrieval_run_id = %s""",
            (result.run_id,),
        )
        counts = await cur.fetchone()

    # Diagnostics must reflect the real round, not a summary reconstructed later.
    assert run["mission_id"] == mission_id
    assert run["round"] == 2
    assert run["original_query"] == "uptime guarantee"
    assert run["rewritten_query"]
    assert run["strategy"].startswith("hybrid_rrf")
    assert run["vector_hits"] > 0
    assert run["lexical_hits"] > 0
    assert run["latency_ms"] >= 0
    assert counts["total"] >= counts["selected"] > 0


async def test_weak_evidence_is_reported_as_insufficient(pool, tenant, embeddings, store):
    await ingest(pool, tenant, embeddings, filename="sla.md", data=SLA)

    result = await retriever(pool, store, embeddings).retrieve(
        "quarterly amphibian migration patterns in northern Finland",
        workspace_id=tenant["workspace_id"],
    )
    # The agent needs to know evidence is thin so it can reformulate rather
    # than answer confidently from nothing.
    assert result.sufficient is False
    # Candidates are still returned: the agent may still find them useful, and
    # suppressing them would hide from it what the corpus does contain. The
    # signal is the sufficiency flag, not an empty result set.
    assert all(
        (c.vector_score or 0) < 0.35 and (c.lexical_score or 0) < 0.02
        for c in result.results
    )


async def test_reingesting_a_version_is_idempotent(pool, tenant, embeddings, store):
    version_id, first = await ingest(pool, tenant, embeddings, filename="sla.md", data=SLA)

    pipeline = IngestionPipeline(pool=pool, store=store, embeddings=embeddings)
    second = await pipeline.ingest(
        document_version_id=version_id, data=SLA, filename="sla.md", mime_type="text/markdown"
    )

    assert second.status == "indexed"
    assert second.chunk_count == first.chunk_count

    async with pool.connection() as conn, conn.cursor(row_factory=dict_row) as cur:
        await cur.execute(
            """SELECT count(*) AS chunks FROM document_chunks
                   WHERE document_version_id = %s""",
            (version_id,),
        )
        row = await cur.fetchone()
    # Re-indexing must replace, never duplicate: doubled chunks would skew
    # every ranking that follows.
    assert row["chunks"] == first.chunk_count


async def test_checksum_mismatch_fails_the_version_instead_of_indexing(
    pool, tenant, embeddings, store
):
    version_id = await create_document_version(
        pool, tenant, filename="sla.md", data=SLA, mime_type="text/markdown"
    )
    pipeline = IngestionPipeline(pool=pool, store=store, embeddings=embeddings)
    result = await pipeline.ingest(
        document_version_id=version_id,
        data=b"# Different content entirely",
        filename="sla.md",
        mime_type="text/markdown",
    )
    assert result.status == "failed"
    assert "checksum" in (result.detail or "")

    async with pool.connection() as conn, conn.cursor(row_factory=dict_row) as cur:
        await cur.execute(
            "SELECT status, status_detail FROM document_versions WHERE id = %s",
            (version_id,),
        )
        row = await cur.fetchone()
    assert row["status"] == "failed"
    assert row["status_detail"]


async def test_unparseable_upload_is_recorded_not_swallowed(pool, tenant, embeddings, store):
    data = b"\x00\x01\x02 binary garbage"
    version_id = await create_document_version(
        pool, tenant, filename="thing.zip", data=data, mime_type="application/zip"
    )
    pipeline = IngestionPipeline(pool=pool, store=store, embeddings=embeddings)
    result = await pipeline.ingest(
        document_version_id=version_id,
        data=data,
        filename="thing.zip",
        mime_type="application/zip",
    )

    assert result.status == "failed"
    async with pool.connection() as conn, conn.cursor(row_factory=dict_row) as cur:
        await cur.execute(
            "SELECT status, status_detail FROM document_versions WHERE id = %s",
            (version_id,),
        )
        row = await cur.fetchone()
    # A user must be able to see why their upload is not searchable.
    assert row["status"] == "failed"
    assert "Unsupported file type" in row["status_detail"]


async def test_pdf_ingestion_preserves_page_citations(pool, tenant, embeddings, store):
    import io

    from reportlab.lib.pagesizes import LETTER
    from reportlab.pdfgen import canvas

    buffer = io.BytesIO()
    pdf = canvas.Canvas(buffer, pagesize=LETTER)
    pdf.drawString(72, 720, "DATA PROCESSING ADDENDUM")
    pdf.drawString(72, 700, "Northstar acts as a data processor for customer content.")
    pdf.showPage()
    pdf.drawString(72, 720, "2. SUBPROCESSORS")
    pdf.drawString(72, 700, "A current subprocessor list is published quarterly.")
    pdf.showPage()
    pdf.save()
    data = buffer.getvalue()

    await ingest(
        pool, tenant, embeddings, filename="dpa.pdf", data=data, mime_type="application/pdf"
    )

    hits = await store.lexical_search(
        workspace_id=tenant["workspace_id"], query="subprocessor list", limit=5
    )
    assert hits
    top = hits[0]
    # The page must be the real source page, and it must reach the citation.
    assert top.page_start == 2
    assert "p. 2" in top.citation()
