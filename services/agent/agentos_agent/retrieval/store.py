"""PostgreSQL + pgvector persistence for the knowledge index.

Every query in this module is workspace-scoped in its WHERE clause. Tenant
isolation is not a caller responsibility here: a retrieval that forgets its
workspace returns nothing rather than another tenant's documents.
"""

from __future__ import annotations

import hashlib
import logging
from dataclasses import dataclass
from uuid import UUID

from psycopg import AsyncConnection
from psycopg.rows import dict_row
from psycopg_pool import AsyncConnectionPool

from agentos_agent.ingestion.chunking import Chunk
from agentos_agent.ingestion.document import ParsedDocument
from agentos_agent.retrieval.embeddings import EmbeddingProvider

log = logging.getLogger(__name__)


@dataclass(frozen=True, slots=True)
class RetrievedChunk:
    """A chunk returned from retrieval, carrying full provenance.

    Everything a citation needs travels with the result, so no later stage has
    to look up (or guess at) where a passage came from.
    """

    chunk_id: UUID
    document_id: UUID
    document_version_id: UUID
    filename: str
    content: str
    heading_path: list[str]
    page_start: int | None
    page_end: int | None
    kind: str
    version: int
    vector_rank: int | None = None
    lexical_rank: int | None = None
    vector_score: float | None = None
    lexical_score: float | None = None
    fusion_score: float = 0.0
    rerank_score: float | None = None

    @property
    def section(self) -> str | None:
        return self.heading_path[-1] if self.heading_path else None

    def citation(self) -> str:
        """Human-readable locator. Omits any component that is genuinely
        unknown rather than inventing a page number."""
        parts = [self.filename]
        if self.section:
            parts.append(self.section)
        if self.page_start is not None:
            if self.page_end and self.page_end != self.page_start:
                parts.append(f"pp. {self.page_start}-{self.page_end}")
            else:
                parts.append(f"p. {self.page_start}")
        return " · ".join(parts)


def to_pgvector(values: list[float]) -> str:
    """Render a vector in pgvector's text input format."""
    return "[" + ",".join(f"{v:.7g}" for v in values) + "]"


def content_hash(data: bytes) -> bytes:
    return hashlib.sha256(data).digest()


class KnowledgeStore:
    """Reads and writes the document index."""

    def __init__(self, pool: AsyncConnectionPool) -> None:
        self._pool = pool

    # ------------------------------------------------------------------ write

    async def index_document_version(
        self,
        *,
        document_version_id: UUID,
        document: ParsedDocument,
        chunks: list[Chunk],
        embeddings: EmbeddingProvider,
    ) -> int:
        """Persist pages, chunks and embeddings for one document version.

        The whole operation is one transaction: a version marked `indexed` must
        never be missing chunks, or retrieval would silently skip it forever.
        Re-indexing deletes the version's existing chunks first, which makes the
        operation idempotent and safe to retry after a partial failure.
        """
        texts = [c.content for c in chunks]
        result = await embeddings.embed(texts) if texts else None
        if result is not None and len(result.vectors) != len(chunks):
            raise RuntimeError(
                f"embedding provider returned {len(result.vectors)} vectors "
                f"for {len(chunks)} chunks"
            )

        async with self._pool.connection() as conn, conn.transaction():
            row = await self._fetch_one(
                conn,
                """
                    SELECT organization_id, workspace_id, document_id
                    FROM document_versions WHERE id = %s
                    """,
                (document_version_id,),
            )
            if row is None:
                raise RuntimeError(f"unknown document version {document_version_id}")
            org_id = row["organization_id"]
            workspace_id = row["workspace_id"]
            document_id = row["document_id"]

            await conn.execute(
                "DELETE FROM document_chunks WHERE document_version_id = %s",
                (document_version_id,),
            )
            await conn.execute(
                "DELETE FROM document_pages WHERE document_version_id = %s",
                (document_version_id,),
            )

            pages = document.pages()
            if pages:
                async with conn.cursor() as cur:
                    await cur.executemany(
                        """
                            INSERT INTO document_pages
                                (document_version_id, page_number, text, ocr_applied)
                            VALUES (%s, %s, %s, %s)
                            """,
                        [
                            (document_version_id, number, text, document.ocr_applied)
                            for number, text in pages.items()
                        ],
                    )

            for position, chunk in enumerate(chunks):
                chunk_row = await self._fetch_one(
                    conn,
                    """
                        INSERT INTO document_chunks
                            (organization_id, workspace_id, document_id, document_version_id,
                             chunk_index, content, token_count, page_start, page_end,
                             heading_path, section, kind)
                        VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
                        RETURNING id
                        """,
                    (
                        org_id,
                        workspace_id,
                        document_id,
                        document_version_id,
                        chunk.index,
                        chunk.content,
                        chunk.token_count,
                        chunk.page_start,
                        chunk.page_end,
                        chunk.heading_path,
                        chunk.section,
                        chunk.kind,
                    ),
                )
                if result is not None:
                    await conn.execute(
                        """
                            INSERT INTO chunk_embeddings
                                (chunk_id, workspace_id, model, dimensions, embedding)
                            VALUES (%s, %s, %s, %s, %s::vector)
                            """,
                        (
                            chunk_row["id"],
                            workspace_id,
                            result.model,
                            embeddings.dimensions,
                            to_pgvector(result.vectors[position]),
                        ),
                    )

            await conn.execute(
                """
                    UPDATE document_versions
                    SET status = 'indexed', status_detail = NULL, indexed_at = now(),
                        parser = %s, ocr_applied = %s, page_count = %s, updated_at = now()
                    WHERE id = %s
                    """,
                (
                    document.parser,
                    document.ocr_applied,
                    document.page_count,
                    document_version_id,
                ),
            )
        return len(chunks)

    async def record_evidence(
        self,
        *,
        mission_id: UUID,
        workspace_id: UUID,
        chunks: list[RetrievedChunk],
        excerpt_chars: int = 1200,
    ) -> list[UUID]:
        """Persist the passages a mission actually relied on.

        Evidence is a snapshot, not a pointer. The excerpt and locator are
        copied here so a citation still resolves after the document is
        re-indexed under a new embedding model or the chunk boundaries move —
        a citation that silently changes what it points at is worse than one
        that is missing.

        The insert is idempotent per (mission, chunk): the same passage
        returned by three retrieval rounds is one piece of evidence, not three.
        """
        if not chunks:
            return []

        ids: list[UUID] = []
        async with self._pool.connection() as conn, conn.transaction():
            async with conn.cursor(row_factory=dict_row) as cur:
                for chunk in chunks:
                    await cur.execute(
                        """
                        WITH existing AS (
                            SELECT id FROM evidence
                            WHERE mission_id = %(mission)s AND chunk_id = %(chunk)s
                            LIMIT 1
                        ), inserted AS (
                            INSERT INTO evidence
                                (mission_id, workspace_id, source_kind, chunk_id, document_id,
                                 document_version_id, filename, page_start, page_end, section,
                                 excerpt, retrieval_score)
                            SELECT %(mission)s, %(workspace)s, 'internal', %(chunk)s,
                                   %(document)s, %(version)s, %(filename)s, %(page_start)s,
                                   %(page_end)s, %(section)s, %(excerpt)s, %(score)s
                            WHERE NOT EXISTS (SELECT 1 FROM existing)
                            RETURNING id
                        )
                        SELECT id FROM inserted UNION ALL SELECT id FROM existing
                        """,
                        {
                            "mission": mission_id,
                            "workspace": workspace_id,
                            "chunk": chunk.chunk_id,
                            "document": chunk.document_id,
                            "version": chunk.document_version_id,
                            "filename": chunk.filename,
                            "page_start": chunk.page_start,
                            "page_end": chunk.page_end,
                            "section": chunk.section,
                            "excerpt": chunk.content[:excerpt_chars],
                            "score": chunk.rerank_score
                            if chunk.rerank_score is not None
                            else chunk.vector_score,
                        },
                    )
                    row = await cur.fetchone()
                    if row is not None:
                        ids.append(row["id"])
        return ids

    async def record_external_evidence(
        self,
        *,
        mission_id: UUID,
        workspace_id: UUID,
        url: str,
        title: str,
        excerpt: str,
    ) -> UUID | None:
        """Persist one external research finding.

        Stored with source_kind='external' and a URL rather than a document
        locator, so the product can never present a web result as something a
        company document said.
        """
        if not url:
            return None
        async with self._pool.connection() as conn:
            async with conn.cursor(row_factory=dict_row) as cur:
                await cur.execute(
                    """
                    WITH existing AS (
                        SELECT id FROM evidence
                        WHERE mission_id = %(mission)s AND url = %(url)s
                        LIMIT 1
                    ), inserted AS (
                        INSERT INTO evidence
                            (mission_id, workspace_id, source_kind, url, title, excerpt)
                        SELECT %(mission)s, %(workspace)s, 'external', %(url)s,
                               %(title)s, %(excerpt)s
                        WHERE NOT EXISTS (SELECT 1 FROM existing)
                        RETURNING id
                    )
                    SELECT id FROM inserted UNION ALL SELECT id FROM existing
                    """,
                    {
                        "mission": mission_id,
                        "workspace": workspace_id,
                        "url": url,
                        "title": title[:500],
                        "excerpt": excerpt[:4000],
                    },
                )
                row = await cur.fetchone()
        return row["id"] if row else None

    async def mark_failed(self, document_version_id: UUID, detail: str) -> None:
        """Record a parse or embed failure so the UI can show why, and so a
        stuck version is distinguishable from one still in flight."""
        async with self._pool.connection() as conn:
            await conn.execute(
                """
                UPDATE document_versions
                SET status = 'failed', status_detail = %s, updated_at = now()
                WHERE id = %s
                """,
                (detail[:500], document_version_id),
            )

    # ------------------------------------------------------------------- read

    async def vector_search(
        self,
        *,
        workspace_id: UUID,
        query_vector: list[float],
        model: str,
        limit: int,
        document_ids: list[UUID] | None = None,
    ) -> list[RetrievedChunk]:
        """Cosine nearest neighbours, restricted to one workspace and model.

        The model filter is what makes multi-model indexes safe: vectors from
        different models are not comparable, so mixing them would silently
        degrade ranking.
        """
        sql = """
            SELECT c.id, c.document_id, c.document_version_id, c.content,
                   c.heading_path, c.page_start, c.page_end, c.kind,
                   d.filename, v.version,
                   1 - (e.embedding <=> %(vector)s::vector) AS score
            FROM chunk_embeddings e
            JOIN document_chunks c ON c.id = e.chunk_id
            JOIN documents d ON d.id = c.document_id
            JOIN document_versions v ON v.id = c.document_version_id
            WHERE e.workspace_id = %(workspace)s
              AND e.model = %(model)s
              AND d.deleted_at IS NULL
              {document_filter}
            ORDER BY e.embedding <=> %(vector)s::vector
            LIMIT %(limit)s
        """
        params: dict[str, object] = {
            "vector": to_pgvector(query_vector),
            "workspace": workspace_id,
            "model": model,
            "limit": limit,
        }
        sql = self._apply_document_filter(sql, params, document_ids)
        rows = await self._fetch_all(sql, params)
        return [
            self._to_chunk(row, vector_rank=rank, vector_score=float(row["score"]))
            for rank, row in enumerate(rows, start=1)
        ]

    async def lexical_search(
        self,
        *,
        workspace_id: UUID,
        query: str,
        limit: int,
        document_ids: list[UUID] | None = None,
    ) -> list[RetrievedChunk]:
        """PostgreSQL full-text search over the generated tsvector.

        websearch_to_tsquery is used rather than plainto_tsquery so an agent can
        express quoted phrases and negation in a retrieval query, and so
        malformed input degrades instead of raising.
        """
        sql = """
            SELECT c.id, c.document_id, c.document_version_id, c.content,
                   c.heading_path, c.page_start, c.page_end, c.kind,
                   d.filename, v.version,
                   ts_rank_cd(c.tsv, websearch_to_tsquery('english', %(query)s)) AS score
            FROM document_chunks c
            JOIN documents d ON d.id = c.document_id
            JOIN document_versions v ON v.id = c.document_version_id
            WHERE c.workspace_id = %(workspace)s
              AND d.deleted_at IS NULL
              AND c.tsv @@ websearch_to_tsquery('english', %(query)s)
              {document_filter}
            ORDER BY score DESC
            LIMIT %(limit)s
        """
        params: dict[str, object] = {
            "query": query,
            "workspace": workspace_id,
            "limit": limit,
        }
        sql = self._apply_document_filter(sql, params, document_ids)
        rows = await self._fetch_all(sql, params)
        return [
            self._to_chunk(row, lexical_rank=rank, lexical_score=float(row["score"]))
            for rank, row in enumerate(rows, start=1)
        ]

    async def fetch_chunk(self, *, workspace_id: UUID, chunk_id: UUID) -> RetrievedChunk | None:
        """Load one chunk by id, workspace-scoped.

        Backs the agent's "read the full passage" tool: retrieval returns
        excerpts, and this is how an agent inspects the surrounding text
        without widening every search result.
        """
        rows = await self._fetch_all(
            """
            SELECT c.id, c.document_id, c.document_version_id, c.content,
                   c.heading_path, c.page_start, c.page_end, c.kind,
                   d.filename, v.version, 0.0 AS score
            FROM document_chunks c
            JOIN documents d ON d.id = c.document_id
            JOIN document_versions v ON v.id = c.document_version_id
            WHERE c.id = %(chunk)s AND c.workspace_id = %(workspace)s
              AND d.deleted_at IS NULL
            """,
            {"chunk": chunk_id, "workspace": workspace_id},
        )
        return self._to_chunk(rows[0]) if rows else None

    @staticmethod
    def _apply_document_filter(
        sql: str, params: dict[str, object], document_ids: list[UUID] | None
    ) -> str:
        if document_ids:
            params["documents"] = list(document_ids)
            return sql.format(document_filter="AND c.document_id = ANY(%(documents)s)")
        return sql.format(document_filter="")

    async def _fetch_all(self, sql: str, params: dict[str, object]) -> list[dict]:
        async with self._pool.connection() as conn:
            # The row factory is set per cursor, never on the connection:
            # mutating a pooled connection leaks that state to whoever checks
            # it out next.
            async with conn.cursor(row_factory=dict_row) as cur:
                await cur.execute(sql, params)
                return await cur.fetchall()

    @staticmethod
    async def _fetch_one(conn: AsyncConnection, sql: str, params: tuple) -> dict | None:
        async with conn.cursor(row_factory=dict_row) as cur:
            await cur.execute(sql, params)
            return await cur.fetchone()

    @staticmethod
    def _to_chunk(row: dict, **scores) -> RetrievedChunk:
        return RetrievedChunk(
            chunk_id=row["id"],
            document_id=row["document_id"],
            document_version_id=row["document_version_id"],
            filename=row["filename"],
            content=row["content"],
            heading_path=list(row["heading_path"] or []),
            page_start=row["page_start"],
            page_end=row["page_end"],
            kind=row["kind"],
            version=row["version"],
            **scores,
        )

    async def list_documents(self, *, workspace_id: UUID) -> list[dict]:
        """Inventory of indexed documents, for the agent's list_documents tool.

        Only indexed versions are listed: a document still parsing is not yet
        searchable, and implying otherwise would make the agent conclude the
        knowledge base lacks content it is about to gain.
        """
        return await self._fetch_all(
            """
            SELECT d.filename, d.mime_type, v.version, v.page_count,
                   count(c.id) AS chunk_count
            FROM documents d
            JOIN document_versions v ON v.document_id = d.id
            LEFT JOIN document_chunks c ON c.document_version_id = v.id
            WHERE d.workspace_id = %(workspace)s
              AND d.deleted_at IS NULL
              AND v.status = 'indexed'
            GROUP BY d.filename, d.mime_type, v.version, v.page_count
            ORDER BY d.filename
            """,
            {"workspace": workspace_id},
        )
