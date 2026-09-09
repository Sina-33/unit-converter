"""Event persistence and fan-out tests."""

from __future__ import annotations

import asyncio
import json
import uuid

import pytest

from agentos_agent.events import EventEmitter, channel_for

pytestmark = pytest.mark.asyncio


async def make_mission(pool, tenant) -> uuid.UUID:
    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(
                """INSERT INTO missions
                       (organization_id, workspace_id, title, objective, thread_id)
                   VALUES (%s, %s, 'T', 'O', %s) RETURNING id""",
                (
                    tenant["organization_id"],
                    tenant["workspace_id"],
                    f"thread-{uuid.uuid4()}",
                ),
            )
            return (await cur.fetchone())[0]


async def test_sequence_is_monotonic_and_gap_free(pool, tenant):
    mission_id = await make_mission(pool, tenant)
    emitter = EventEmitter(pool=pool, workspace_id=tenant["workspace_id"])

    events = [
        await emitter.emit(mission_id, t, {"i": i})
        for i, t in enumerate(
            ["mission.started", "plan.created", "tool.started", "tool.completed"]
        )
    ]
    # SSE resume by Last-Event-ID depends on this: a gap means a client that
    # reconnects cannot know whether it missed something.
    assert [e.seq for e in events] == [1, 2, 3, 4]


async def test_concurrent_emitters_do_not_collide(pool, tenant):
    """Sub-agents emit in parallel; the sequence must still be unique."""
    mission_id = await make_mission(pool, tenant)
    emitter = EventEmitter(pool=pool, workspace_id=tenant["workspace_id"])

    results = await asyncio.gather(
        *[emitter.emit(mission_id, "tool.started", {"i": i}) for i in range(12)],
        return_exceptions=True,
    )
    succeeded = [r for r in results if not isinstance(r, BaseException)]
    seqs = [r.seq for r in succeeded]
    assert len(seqs) == len(set(seqs)), "duplicate sequence numbers were issued"

    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(
                "SELECT count(*), count(DISTINCT seq) FROM agent_events WHERE mission_id = %s",
                (mission_id,),
            )
            total, distinct = await cur.fetchone()
    assert total == distinct


async def test_events_are_persisted_with_tenant_scope(pool, tenant):
    mission_id = await make_mission(pool, tenant)
    emitter = EventEmitter(pool=pool, workspace_id=tenant["workspace_id"])
    await emitter.emit(mission_id, "retrieval.completed", {"source_count": 3})

    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(
                """SELECT workspace_id, type, payload FROM agent_events
                   WHERE mission_id = %s""",
                (mission_id,),
            )
            workspace_id, event_type, payload = await cur.fetchone()

    # The workspace on the row is what lets the SSE gateway authorize a
    # subscriber without re-joining through the mission.
    assert workspace_id == tenant["workspace_id"]
    assert event_type == "retrieval.completed"
    assert payload["source_count"] == 3


async def test_publish_failure_does_not_lose_the_event(pool, tenant):
    """Redis is a fan-out optimisation. Losing it must cost latency, not data."""

    class BrokenRedis:
        async def publish(self, channel, message):
            raise ConnectionError("redis is down")

    mission_id = await make_mission(pool, tenant)
    emitter = EventEmitter(
        pool=pool, workspace_id=tenant["workspace_id"], redis=BrokenRedis()
    )
    event = await emitter.emit(mission_id, "mission.started", {})
    assert event.seq == 1

    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(
                "SELECT count(*) FROM agent_events WHERE mission_id = %s", (mission_id,)
            )
            assert (await cur.fetchone())[0] == 1


async def test_published_payload_matches_the_persisted_event(pool, tenant):
    published: list[tuple[str, str]] = []

    class RecordingRedis:
        async def publish(self, channel, message):
            published.append((channel, message))

    mission_id = await make_mission(pool, tenant)
    emitter = EventEmitter(
        pool=pool, workspace_id=tenant["workspace_id"], redis=RecordingRedis()
    )
    event = await emitter.emit(mission_id, "subagent.started", {"agent": "knowledge-agent"})

    assert len(published) == 1
    channel, message = published[0]
    assert channel == channel_for(mission_id)
    decoded = json.loads(message)
    # The realtime copy and the durable copy must agree, or a client that
    # reconnects sees a different history than it was streamed.
    assert decoded["seq"] == event.seq
    assert decoded["type"] == "subagent.started"
    assert decoded["payload"]["agent"] == "knowledge-agent"
    assert decoded["contract_version"] == 1


async def test_events_from_different_missions_sequence_independently(pool, tenant):
    first = await make_mission(pool, tenant)
    second = await make_mission(pool, tenant)
    emitter = EventEmitter(pool=pool, workspace_id=tenant["workspace_id"])

    await emitter.emit(first, "mission.started", {})
    await emitter.emit(first, "plan.created", {})
    event = await emitter.emit(second, "mission.started", {})
    assert event.seq == 1, "sequences must be per-mission, not global"
