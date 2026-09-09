"""Shared fixtures.

Database-backed tests run against a real PostgreSQL with pgvector, each on its
own freshly migrated database. Substituting an in-memory fake would not test
the thing that actually matters here: that the SQL, the HNSW index and the
generated tsvector behave as the retrieval code assumes.
"""

from __future__ import annotations

import os
import pathlib
import time
import uuid
from collections.abc import AsyncIterator

import psycopg
import pytest
import pytest_asyncio
from psycopg_pool import AsyncConnectionPool

from agentos_agent.retrieval.embeddings import HashingEmbeddings
from agentos_agent.retrieval.store import KnowledgeStore

ADMIN_URL = os.getenv("AGENTOS_TEST_DATABASE_URL", "")
MIGRATIONS = pathlib.Path(
    os.getenv("AGENTOS_MIGRATIONS_DIR")
    or pathlib.Path(__file__).resolve().parents[3] / "migrations"
)

requires_db = pytest.mark.skipif(
    not ADMIN_URL, reason="AGENTOS_TEST_DATABASE_URL not set"
)


def _replace_dbname(url: str, name: str) -> str:
    head, _, query = url.partition("?")
    base = head.rsplit("/", 1)[0]
    return f"{base}/{name}" + (f"?{query}" if query else "")


@pytest_asyncio.fixture
async def pool() -> AsyncIterator[AsyncConnectionPool]:
    if not ADMIN_URL:
        pytest.skip("AGENTOS_TEST_DATABASE_URL not set")

    name = f"agentos_py_{int(time.time() * 1e6)}_{uuid.uuid4().hex[:6]}"
    async with await psycopg.AsyncConnection.connect(ADMIN_URL, autocommit=True) as admin:
        await admin.execute(f'CREATE DATABASE "{name}"')

    url = _replace_dbname(ADMIN_URL, name)
    async with await psycopg.AsyncConnection.connect(url, autocommit=True) as conn:
        for path in sorted(MIGRATIONS.glob("*.up.sql")):
            await conn.execute(path.read_text())

    test_pool = AsyncConnectionPool(url, min_size=1, max_size=5, open=False)
    await test_pool.open(wait=True)
    try:
        yield test_pool
    finally:
        await test_pool.close()
        async with await psycopg.AsyncConnection.connect(ADMIN_URL, autocommit=True) as admin:
            await admin.execute(
                "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = %s",
                (name,),
            )
            await admin.execute(f'DROP DATABASE IF EXISTS "{name}"')


@pytest_asyncio.fixture
async def tenant(pool: AsyncConnectionPool) -> dict:
    """A workspace with an organization, ready to hold documents."""
    async with pool.connection() as conn, conn.cursor() as cur:
        await cur.execute(
            "INSERT INTO organizations (slug, name) VALUES (%s, %s) RETURNING id",
            (f"org-{uuid.uuid4().hex[:8]}", "Northstar Technologies"),
        )
        org_id = (await cur.fetchone())[0]
        await cur.execute(
            """INSERT INTO workspaces (organization_id, slug, name)
                   VALUES (%s, 'default', 'Default') RETURNING id""",
            (org_id,),
        )
        workspace_id = (await cur.fetchone())[0]
    return {"organization_id": org_id, "workspace_id": workspace_id}


@pytest.fixture
def embeddings() -> HashingEmbeddings:
    return HashingEmbeddings()


@pytest.fixture
def store(pool: AsyncConnectionPool) -> KnowledgeStore:
    return KnowledgeStore(pool)


async def create_document_version(
    pool: AsyncConnectionPool, tenant: dict, *, filename: str, data: bytes, mime_type: str
) -> uuid.UUID:
    """Insert the document metadata rows the Go API would normally write."""
    from agentos_agent.retrieval.store import content_hash

    async with pool.connection() as conn, conn.cursor() as cur:
        await cur.execute(
            """INSERT INTO documents
                       (organization_id, workspace_id, filename, mime_type)
                   VALUES (%s, %s, %s, %s) RETURNING id""",
            (tenant["organization_id"], tenant["workspace_id"], filename, mime_type),
        )
        document_id = (await cur.fetchone())[0]
        await cur.execute(
            """INSERT INTO document_versions
                       (document_id, organization_id, workspace_id, version,
                        content_hash, size_bytes, storage_key)
                   VALUES (%s, %s, %s, 1, %s, %s, %s) RETURNING id""",
            (
                document_id,
                tenant["organization_id"],
                tenant["workspace_id"],
                content_hash(data),
                len(data),
                f"documents/{document_id}/v1",
            ),
        )
        return (await cur.fetchone())[0]
