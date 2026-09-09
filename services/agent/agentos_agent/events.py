"""Execution event emission.

Events are the product's window into a running mission, so their integrity
matters as much as their latency. The rule here: PostgreSQL is the durable
source of truth and Redis is a fan-out optimisation. An event is persisted
first; publishing to Redis is best-effort. A Redis outage therefore costs
liveness, not history — a reconnecting client still replays everything from
PostgreSQL.

Sequence numbers are allocated inside the insert, so concurrent emitters cannot
produce a gap or a duplicate. Gap-free sequencing is what lets an SSE client
resume with Last-Event-ID and know it missed nothing.

Nothing here emits model reasoning. Payloads carry operational state — which
agent, which tool, which query, how many sources, how long — never
chain-of-thought.
"""

from __future__ import annotations

import json
import logging
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import Any
from uuid import UUID

from psycopg_pool import AsyncConnectionPool

log = logging.getLogger(__name__)

CONTRACT_VERSION = 1

#: Redis channel per mission. Subscribers are the Go SSE gateways.
def channel_for(mission_id: UUID) -> str:
    return f"agentos:mission:{mission_id}:events"


@dataclass(slots=True)
class AgentEvent:
    mission_id: UUID
    type: str
    seq: int = 0
    agent_run_id: UUID | None = None
    payload: dict[str, Any] = field(default_factory=dict)
    created_at: datetime = field(default_factory=lambda: datetime.now(UTC))

    def to_contract(self) -> dict[str, Any]:
        return {
            "contract_version": CONTRACT_VERSION,
            "mission_id": str(self.mission_id),
            "seq": self.seq,
            "type": self.type,
            "agent_run_id": str(self.agent_run_id) if self.agent_run_id else None,
            "payload": self.payload,
            "created_at": self.created_at.isoformat(),
        }


class EventEmitter:
    """Persists events and publishes them for realtime delivery."""

    def __init__(
        self,
        *,
        pool: AsyncConnectionPool,
        workspace_id: UUID,
        redis: Any | None = None,
    ) -> None:
        self._pool = pool
        self._workspace_id = workspace_id
        self._redis = redis

    async def emit(
        self,
        mission_id: UUID,
        event_type: str,
        payload: dict[str, Any] | None = None,
        *,
        agent_run_id: UUID | None = None,
    ) -> AgentEvent:
        event = AgentEvent(
            mission_id=mission_id,
            type=event_type,
            agent_run_id=agent_run_id,
            payload=payload or {},
        )

        async with self._pool.connection() as conn:
            async with conn.cursor() as cur:
                # The sequence is allocated from the existing rows inside the
                # same statement, so two concurrent emitters serialise on the
                # unique (mission_id, seq) index instead of racing.
                await cur.execute(
                    """
                    INSERT INTO agent_events
                        (mission_id, workspace_id, seq, type, agent_run_id, payload, created_at)
                    SELECT %(mission)s, %(workspace)s,
                           COALESCE(MAX(seq), 0) + 1,
                           %(type)s, %(agent_run)s, %(payload)s, %(created)s
                    FROM agent_events WHERE mission_id = %(mission)s
                    RETURNING seq, created_at
                    """,
                    {
                        "mission": mission_id,
                        "workspace": self._workspace_id,
                        "type": event_type,
                        "agent_run": agent_run_id,
                        "payload": json.dumps(event.payload),
                        "created": event.created_at,
                    },
                )
                row = await cur.fetchone()
                event.seq, event.created_at = row[0], row[1]

        await self._publish(event)
        return event

    async def _publish(self, event: AgentEvent) -> None:
        """Best-effort realtime fan-out.

        A publish failure is logged and swallowed: the event is already durable,
        and failing the mission because a cache is down would be absurd.
        """
        if self._redis is None:
            return
        try:
            await self._redis.publish(
                channel_for(event.mission_id), json.dumps(event.to_contract())
            )
        except Exception as exc:
            log.warning("event publish failed (event is still durable): %s", exc)


class NullEmitter(EventEmitter):
    """No-op emitter for tests and for tool use outside a mission."""

    def __init__(self) -> None:
        self.events: list[AgentEvent] = []

    async def emit(
        self,
        mission_id: UUID,
        event_type: str,
        payload: dict[str, Any] | None = None,
        *,
        agent_run_id: UUID | None = None,
    ) -> AgentEvent:
        event = AgentEvent(
            mission_id=mission_id,
            type=event_type,
            seq=len(self.events) + 1,
            agent_run_id=agent_run_id,
            payload=payload or {},
        )
        self.events.append(event)
        return event
