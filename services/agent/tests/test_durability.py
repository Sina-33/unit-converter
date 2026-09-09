"""Checkpointing, human-in-the-loop and resume.

These use the real Postgres checkpointer, not an in-memory one, because the
property being tested is precisely that mission state survives the process.
Each test builds a fresh runtime object to stand in for a restarted service and
resumes the same thread.
"""

from __future__ import annotations

import uuid

import pytest

from agentos_agent.context import MissionContext
from agentos_agent.ingestion.pipeline import IngestionPipeline
from agentos_agent.retrieval.store import KnowledgeStore
from agentos_agent.runtime import MissionRuntime, approval_decision
from agentos_agent.tools.research import SearchHit, WebSearchProvider
from tests.conftest import create_document_version
from tests.scripted_model import (
    ScriptedChatModel,
    Step,
    has_tool_result,
    last_human_contains,
    tool_call,
)

pytestmark = pytest.mark.asyncio

SLA = b"""# Northstar SLA

## Availability

Northstar guarantees 99.9 percent monthly uptime for the Enterprise tier.
"""


class StubSearchProvider(WebSearchProvider):
    """A provider that records calls, so approval can be proven to gate them."""

    name = "stub"

    def __init__(self) -> None:
        self.queries: list[str] = []

    async def search(self, query: str, *, limit: int = 5) -> list[SearchHit]:
        self.queries.append(query)
        return [
            SearchHit(
                title="Cloud SLA benchmarks 2026",
                url="https://example.com/benchmarks",
                snippet="Typical enterprise cloud SLAs range from 99.9 to 99.99 percent.",
                published_at="2026-01-15",
            )
        ]


@pytest.fixture
async def checkpointer(pool):
    """A real Postgres checkpointer over the test database."""
    from langgraph.checkpoint.postgres.aio import AsyncPostgresSaver

    conn_string = pool.conninfo
    async with AsyncPostgresSaver.from_conn_string(conn_string) as saver:
        await saver.setup()
        yield saver


async def seed(pool, tenant, embeddings):
    version_id = await create_document_version(
        pool, tenant, filename="sla.md", data=SLA, mime_type="text/markdown"
    )
    pipeline = IngestionPipeline(pool=pool, store=KnowledgeStore(pool), embeddings=embeddings)
    result = await pipeline.ingest(
        document_version_id=version_id, data=SLA, filename="sla.md", mime_type="text/markdown"
    )
    assert result.status == "indexed"


async def create_mission(pool, tenant, objective: str):
    thread_id = f"thread-{uuid.uuid4()}"
    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(
                """INSERT INTO missions
                       (organization_id, workspace_id, title, objective, thread_id)
                   VALUES (%s, %s, %s, %s, %s) RETURNING id""",
                (
                    tenant["organization_id"],
                    tenant["workspace_id"],
                    objective[:60],
                    objective,
                    thread_id,
                ),
            )
            return (await cur.fetchone())[0], thread_id


async def test_mission_state_survives_a_runtime_restart(
    pool, tenant, embeddings, checkpointer
):
    """Close the runtime mid-mission, build a new one, and read the state back.

    This is the browser-closed / service-restarted case: durable state must
    live in the checkpointer, never in the process.
    """
    await seed(pool, tenant, embeddings)
    objective = "What uptime do we commit to?"
    mission_id, thread_id = await create_mission(pool, tenant, objective)

    context = MissionContext(
        mission_id=mission_id,
        organization_id=tenant["organization_id"],
        workspace_id=tenant["workspace_id"],
        thread_id=thread_id,
    )

    model = ScriptedChatModel(
        steps=[
            Step(
                match=last_human_contains("uptime"),
                tool_calls=[tool_call("search_knowledge_base", {"query": "uptime commitment"})],
            ),
            Step(
                match=has_tool_result("99.9"),
                content="We commit to 99.9 percent monthly uptime [sla.md · Availability].",
            ),
        ]
    )

    first = MissionRuntime(
        pool=pool, embeddings=embeddings, model=model, checkpointer=checkpointer
    )
    events = [e async for e in first.stream(objective=objective, context=context)]
    assert events

    # A brand-new runtime object, standing in for a restarted process.
    second = MissionRuntime(
        pool=pool,
        embeddings=embeddings,
        model=ScriptedChatModel(steps=[]),
        checkpointer=checkpointer,
    )
    state = await second.get_state(context)

    assert state.values.get("messages"), "no conversation was recovered from the checkpoint"
    recovered = " ".join(str(m.content) for m in state.values["messages"])
    assert "99.9" in recovered, "the mission's work was not persisted"


async def test_checkpoint_rows_are_written_for_the_thread(
    pool, tenant, embeddings, checkpointer
):
    """Durability must be verifiable in the database, not just via the API."""
    await seed(pool, tenant, embeddings)
    objective = "Summarise our SLA."
    mission_id, thread_id = await create_mission(pool, tenant, objective)
    context = MissionContext(
        mission_id=mission_id,
        organization_id=tenant["organization_id"],
        workspace_id=tenant["workspace_id"],
        thread_id=thread_id,
    )

    runtime = MissionRuntime(
        pool=pool,
        embeddings=embeddings,
        model=ScriptedChatModel(steps=[], fallback="We commit to 99.9 percent uptime."),
        checkpointer=checkpointer,
    )
    async for _ in runtime.stream(objective=objective, context=context):
        pass

    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(
                "SELECT count(*) FROM checkpoints WHERE thread_id = %s", (thread_id,)
            )
            assert (await cur.fetchone())[0] > 0


async def test_human_approval_gates_external_research_then_resumes(
    pool, tenant, embeddings, checkpointer
):
    """The full human-in-the-loop cycle.

    Execution must pause before the network call, survive as a checkpoint, and
    resume from that checkpoint on approval — not restart the mission.
    """
    await seed(pool, tenant, embeddings)
    objective = "Compare our SLA against the market."
    mission_id, thread_id = await create_mission(pool, tenant, objective)

    context = MissionContext(
        mission_id=mission_id,
        organization_id=tenant["organization_id"],
        workspace_id=tenant["workspace_id"],
        thread_id=thread_id,
        allow_external_research=True,
        require_approval_for_external=True,
        granted_tools=frozenset({"web_research"}),
    )

    provider = StubSearchProvider()
    model = ScriptedChatModel(
        steps=[
            # The supervisor delegates: it holds no network tools itself.
            Step(
                match=last_human_contains("compare our sla"),
                tool_calls=[
                    tool_call(
                        "task",
                        {
                            "description": "Find market benchmark SLAs from public sources",
                            "subagent_type": "research-agent",
                        },
                    )
                ],
            ),
            # Inside the research sub-agent, where web_research actually lives.
            Step(
                match=last_human_contains("market benchmark"),
                tool_calls=[
                    tool_call("web_research", {"query": "enterprise cloud SLA benchmarks"})
                ],
            ),
            Step(
                match=has_tool_result("benchmarks"),
                content="Market SLAs range from 99.9 to 99.99 percent "
                "[external: example.com/benchmarks].",
            ),
        ],
        fallback="Comparison complete.",
    )

    runtime = MissionRuntime(
        pool=pool,
        embeddings=embeddings,
        model=model,
        checkpointer=checkpointer,
        search_provider=provider,
    )

    async for _ in runtime.stream(objective=objective, context=context):
        pass

    # Paused before the call: the network request must not have happened.
    state = await runtime.get_state(context)
    assert state.interrupts, "execution did not pause for approval"
    assert provider.queries == [], "the external call ran before approval"

    interrupt_value = state.interrupts[0].value
    assert interrupt_value, "the interrupt carried no payload for the user to decide on"

    # A fresh runtime resumes from the checkpoint, as the API would after the
    # user approves minutes or hours later.
    resumed = MissionRuntime(
        pool=pool,
        embeddings=embeddings,
        model=model,
        checkpointer=checkpointer,
        search_provider=provider,
    )
    async for _ in resumed.stream(
        objective=objective, context=context, resume=approval_decision("approve")
    ):
        pass

    assert provider.queries, "approval did not release the external call"
    final = await resumed.get_state(context)
    assert not final.interrupts, "the mission is still paused after approval"


async def test_rejecting_an_approval_prevents_the_external_call(
    pool, tenant, embeddings, checkpointer
):
    await seed(pool, tenant, embeddings)
    objective = "Check the market rate."
    mission_id, thread_id = await create_mission(pool, tenant, objective)
    context = MissionContext(
        mission_id=mission_id,
        organization_id=tenant["organization_id"],
        workspace_id=tenant["workspace_id"],
        thread_id=thread_id,
        allow_external_research=True,
        require_approval_for_external=True,
        granted_tools=frozenset({"web_research"}),
    )

    provider = StubSearchProvider()
    model = ScriptedChatModel(
        steps=[
            Step(
                match=last_human_contains("market rate"),
                tool_calls=[
                    tool_call(
                        "task",
                        {
                            "description": "Look up market rate benchmarks",
                            "subagent_type": "research-agent",
                        },
                    )
                ],
            ),
            Step(
                match=last_human_contains("market rate benchmarks"),
                tool_calls=[tool_call("web_research", {"query": "market rates"})],
            ),
        ],
        fallback="Proceeding with internal evidence only.",
    )
    runtime = MissionRuntime(
        pool=pool,
        embeddings=embeddings,
        model=model,
        checkpointer=checkpointer,
        search_provider=provider,
    )

    async for _ in runtime.stream(objective=objective, context=context):
        pass
    assert (await runtime.get_state(context)).interrupts

    async for _ in runtime.stream(
        objective=objective,
        context=context,
        resume=approval_decision("reject", message="Do not contact external services."),
    ):
        pass

    # Rejection must actually prevent the call, not merely be noted.
    assert provider.queries == []


async def test_no_interrupt_when_the_workspace_does_not_require_approval(
    pool, tenant, embeddings, checkpointer
):
    """Approval is a policy, not a hard-coded step."""
    await seed(pool, tenant, embeddings)
    objective = "Look up market rates."
    mission_id, thread_id = await create_mission(pool, tenant, objective)
    context = MissionContext(
        mission_id=mission_id,
        organization_id=tenant["organization_id"],
        workspace_id=tenant["workspace_id"],
        thread_id=thread_id,
        allow_external_research=True,
        require_approval_for_external=False,
        granted_tools=frozenset({"web_research"}),
    )

    provider = StubSearchProvider()
    model = ScriptedChatModel(
        steps=[
            Step(
                match=last_human_contains("look up market rates"),
                tool_calls=[
                    tool_call(
                        "task",
                        {
                            "description": "Look up market rate benchmarks",
                            "subagent_type": "research-agent",
                        },
                    )
                ],
            ),
            Step(
                match=last_human_contains("market rate benchmarks"),
                tool_calls=[tool_call("web_research", {"query": "market rates"})],
            ),
            Step(match=has_tool_result("benchmarks"), content="Done."),
        ],
        fallback="Done.",
    )
    runtime = MissionRuntime(
        pool=pool,
        embeddings=embeddings,
        model=model,
        checkpointer=checkpointer,
        search_provider=provider,
    )
    async for _ in runtime.stream(objective=objective, context=context):
        pass

    assert not (await runtime.get_state(context)).interrupts
    assert provider.queries == ["market rates"]
