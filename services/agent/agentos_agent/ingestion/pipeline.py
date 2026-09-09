"""Ingestion pipeline: bytes in, searchable index out.

Ordering matters. The content hash is checked before any expensive work, so
re-uploading an unchanged file costs one hash instead of a full parse and an
embedding bill. Failures are recorded on the document version so a stuck
document is visible in the UI rather than silently absent from every search.
"""

from __future__ import annotations

import logging
from dataclasses import dataclass
from uuid import UUID

from psycopg.rows import dict_row
from psycopg_pool import AsyncConnectionPool

from agentos_agent.ingestion.chunking import Chunker, ChunkingConfig
from agentos_agent.ingestion.document import ParseError
from agentos_agent.ingestion.parsers import parse
from agentos_agent.retrieval.embeddings import EmbeddingError, EmbeddingProvider
from agentos_agent.retrieval.store import KnowledgeStore, content_hash

log = logging.getLogger(__name__)


@dataclass(frozen=True, slots=True)
class IngestionResult:
    document_version_id: UUID
    status: str
    chunk_count: int = 0
    page_count: int | None = None
    ocr_applied: bool = False
    parser: str | None = None
    detail: str | None = None


class IngestionPipeline:
    def __init__(
        self,
        *,
        pool: AsyncConnectionPool,
        store: KnowledgeStore,
        embeddings: EmbeddingProvider,
        chunking: ChunkingConfig | None = None,
    ) -> None:
        self._pool = pool
        self._store = store
        self._embeddings = embeddings
        self._chunker = Chunker(chunking)

    async def ingest(
        self, *, document_version_id: UUID, data: bytes, filename: str, mime_type: str
    ) -> IngestionResult:
        """Parse, chunk, embed and index one document version."""
        expected = await self._verify_hash(document_version_id, data)
        if expected is not None:
            await self._store.mark_failed(document_version_id, expected)
            return IngestionResult(document_version_id, "failed", detail=expected)

        await self._set_status(document_version_id, "parsing")
        try:
            document = parse(data, filename=filename, mime_type=mime_type)
        except ParseError as exc:
            detail = str(exc)
            log.info("ingestion: parse failed for %s: %s", filename, detail)
            await self._store.mark_failed(document_version_id, detail)
            return IngestionResult(document_version_id, "failed", detail=detail)

        if not document.blocks:
            detail = "No readable text could be extracted from this file."
            await self._store.mark_failed(document_version_id, detail)
            return IngestionResult(document_version_id, "failed", detail=detail)

        await self._set_status(document_version_id, "chunking")
        chunks = self._chunker.chunk(document)
        if not chunks:
            detail = "The document produced no indexable content."
            await self._store.mark_failed(document_version_id, detail)
            return IngestionResult(document_version_id, "failed", detail=detail)

        await self._set_status(document_version_id, "embedding")
        try:
            count = await self._store.index_document_version(
                document_version_id=document_version_id,
                document=document,
                chunks=chunks,
                embeddings=self._embeddings,
            )
        except EmbeddingError as exc:
            # Distinguished from a parse failure: this is retryable once the
            # provider recovers, and the operator needs to know which it was.
            detail = f"Embedding failed: {exc}"
            log.warning("ingestion: %s", detail)
            await self._store.mark_failed(document_version_id, detail)
            return IngestionResult(document_version_id, "failed", detail=detail)

        return IngestionResult(
            document_version_id=document_version_id,
            status="indexed",
            chunk_count=count,
            page_count=document.page_count,
            ocr_applied=document.ocr_applied,
            parser=document.parser,
        )

    async def _verify_hash(self, document_version_id: UUID, data: bytes) -> str | None:
        """Confirm the bytes match the hash recorded at upload.

        A mismatch means the object store and the database disagree, which is a
        corruption or a mixed-up key — never something to index anyway.
        """
        async with self._pool.connection() as conn:
            async with conn.cursor(row_factory=dict_row) as cur:
                await cur.execute(
                    "SELECT content_hash FROM document_versions WHERE id = %s",
                    (document_version_id,),
                )
                row = await cur.fetchone()
        if row is None:
            return "This document version no longer exists."
        if bytes(row["content_hash"]) != content_hash(data):
            return "Stored file does not match its recorded checksum."
        return None

    async def _set_status(self, document_version_id: UUID, status: str) -> None:
        async with self._pool.connection() as conn:
            await conn.execute(
                "UPDATE document_versions SET status = %s, updated_at = now() WHERE id = %s",
                (status, document_version_id),
            )
