"""Publishing: turn a finished deliverable into persisted, downloadable output.

One `publish` call writes the report row, renders every applicable format,
uploads each to object storage and records its metadata — in that order, and
transactionally where it matters.

The report row is committed before rendering starts. Rendering a PDF can fail
for reasons that have nothing to do with the analysis (an odd character, a
malformed table), and losing an hour of agent work because a font failed would
be indefensible. The Markdown body is the durable deliverable; the binaries are
conveniences derived from it.
"""

from __future__ import annotations

import json
import logging
from dataclasses import dataclass
from uuid import UUID, uuid4

from psycopg.rows import dict_row
from psycopg_pool import AsyncConnectionPool

from agentos_agent.deliverables.render import RenderedArtifact, render_all
from agentos_agent.storage import ObjectStorage, StorageError

log = logging.getLogger(__name__)

#: Verification states the schema accepts. A model that invents a new one gets
#: mapped to human review rather than silently dropped.
VERIFICATION_STATES = {
    "verified",
    "partially_supported",
    "unsupported",
    "conflicting_evidence",
    "insufficient_evidence",
    "human_review_required",
}


@dataclass(frozen=True, slots=True)
class PublishedReport:
    report_id: UUID
    title: str
    artifacts: list[str]


def artifact_key(
    organization_id: UUID, workspace_id: UUID, mission_id: UUID, artifact_id: UUID, filename: str
) -> str:
    """Mirror of the control plane's ArtifactKey.

    Both services build keys under the same org/workspace prefix so a storage
    policy scoped per tenant covers uploads and generated files alike.
    """
    suffix = ""
    if "." in filename:
        candidate = filename.rsplit(".", 1)[1].lower()
        if candidate.isalnum() and len(candidate) <= 9:
            suffix = f".{candidate}"
    return (
        f"org/{organization_id}/ws/{workspace_id}/missions/{mission_id}"
        f"/artifacts/{artifact_id}{suffix}"
    )


class DeliverablePublisher:
    """Persists reports, artifacts and claim verifications."""

    def __init__(self, *, pool: AsyncConnectionPool, storage: ObjectStorage | None) -> None:
        self._pool = pool
        self._storage = storage

    async def publish(
        self,
        *,
        mission_id: UUID,
        organization_id: UUID,
        workspace_id: UUID,
        title: str,
        kind: str,
        body_markdown: str,
        structured: dict | None = None,
    ) -> PublishedReport:
        structured = structured or {}

        async with self._pool.connection() as conn:
            async with conn.cursor(row_factory=dict_row) as cur:
                await cur.execute(
                    """
                    INSERT INTO reports
                        (mission_id, workspace_id, kind, title, body_markdown, structured)
                    VALUES (%s, %s, %s, %s, %s, %s)
                    RETURNING id
                    """,
                    (
                        mission_id,
                        workspace_id,
                        kind,
                        title,
                        body_markdown,
                        json.dumps(structured, ensure_ascii=False, default=str),
                    ),
                )
                report_id = (await cur.fetchone())["id"]

        stored: list[str] = []
        if self._storage is None:
            log.warning(
                "object storage is not configured; report %s has no downloadable files",
                report_id,
            )
            return PublishedReport(report_id=report_id, title=title, artifacts=stored)

        for artifact in render_all(title, body_markdown, structured):
            try:
                await self._store_artifact(
                    report_id=report_id,
                    mission_id=mission_id,
                    organization_id=organization_id,
                    workspace_id=workspace_id,
                    artifact=artifact,
                )
                stored.append(artifact.filename)
            except StorageError as exc:
                log.warning("could not store %s: %s", artifact.filename, exc)

        return PublishedReport(report_id=report_id, title=title, artifacts=stored)

    async def _store_artifact(
        self,
        *,
        report_id: UUID,
        mission_id: UUID,
        organization_id: UUID,
        workspace_id: UUID,
        artifact: RenderedArtifact,
    ) -> None:
        assert self._storage is not None
        artifact_id = uuid4()
        key = artifact_key(organization_id, workspace_id, mission_id, artifact_id, artifact.filename)

        # Storage first, then metadata: a row pointing at an object that was
        # never written would show the user a download that 404s.
        await self._storage.put(key, artifact.data, artifact.mime_type)
        async with self._pool.connection() as conn:
            await conn.execute(
                """
                INSERT INTO generated_artifacts
                    (id, mission_id, workspace_id, report_id, filename, mime_type,
                     size_bytes, storage_key)
                VALUES (%s, %s, %s, %s, %s, %s, %s, %s)
                """,
                (
                    artifact_id,
                    mission_id,
                    workspace_id,
                    report_id,
                    artifact.filename,
                    artifact.mime_type,
                    len(artifact.data),
                    key,
                ),
            )

    async def record_verification(
        self,
        *,
        mission_id: UUID,
        claim: str,
        state: str,
        rationale: str,
        importance: str = "normal",
        confidence: float | None = None,
        evidence_ids: list[UUID] | None = None,
        stance: str = "supports",
    ) -> UUID:
        """Persist one claim and its verification result.

        The claim and its verification are written in one transaction: a claim
        row with no verification would be rendered as unverified, which is a
        different — and misleading — statement from the one being recorded.
        """
        normalised = state.strip().lower()
        if normalised not in VERIFICATION_STATES:
            log.info("unrecognised verification state %r, recording as human review", state)
            normalised = "human_review_required"
        if stance not in ("supports", "contradicts", "neutral"):
            stance = "neutral"

        async with self._pool.connection() as conn, conn.transaction():
            async with conn.cursor(row_factory=dict_row) as cur:
                await cur.execute(
                    """
                    INSERT INTO claims (mission_id, text, importance)
                    VALUES (%s, %s, %s) RETURNING id
                    """,
                    (mission_id, claim[:4000], importance),
                )
                claim_id = (await cur.fetchone())["id"]

                await cur.execute(
                    """
                    INSERT INTO claim_verifications (claim_id, state, rationale, confidence)
                    VALUES (%s, %s, %s, %s) RETURNING id
                    """,
                    (claim_id, normalised, rationale[:4000], confidence),
                )
                verification_id = (await cur.fetchone())["id"]

                for evidence_id in evidence_ids or []:
                    # Scoped to the mission: an evidence id from another
                    # mission cannot be linked, even if one were supplied.
                    await cur.execute(
                        """
                        INSERT INTO claim_evidence (claim_verification_id, evidence_id, stance)
                        SELECT %s, id, %s FROM evidence
                        WHERE id = %s AND mission_id = %s
                        ON CONFLICT DO NOTHING
                        """,
                        (verification_id, stance, evidence_id, mission_id),
                    )
        return claim_id

    async def evidence_index(self, mission_id: UUID) -> list[dict]:
        """List the mission's recorded evidence, so the verification agent can
        cite by id rather than by re-describing a passage."""
        async with self._pool.connection() as conn:
            async with conn.cursor(row_factory=dict_row) as cur:
                await cur.execute(
                    """
                    SELECT id, source_kind, COALESCE(filename, title, '') AS label,
                           page_start, COALESCE(section, '') AS section,
                           left(excerpt, 300) AS excerpt, COALESCE(url, '') AS url
                    FROM evidence WHERE mission_id = %s
                    ORDER BY created_at, id
                    """,
                    (mission_id,),
                )
                return await cur.fetchall()
