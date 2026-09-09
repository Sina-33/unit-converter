"""Deep Agents integration tests.

These run the real `deepagents.create_deep_agent` graph. The model is scripted
(see scripted_model.py) so the graph's behaviour is assertable; the graph,
delegation, tools, retrieval and checkpointer are all genuine.
"""

from __future__ import annotations

import uuid

import pytest
from langgraph.checkpoint.memory import InMemorySaver

from agentos_agent.context import MissionContext
from agentos_agent.ingestion.pipeline import IngestionPipeline
from agentos_agent.retrieval.store import KnowledgeStore
from agentos_agent.runtime import MissionRuntime
from tests.conftest import create_document_version
from tests.scripted_model import (
    ScriptedChatModel,
    Step,
    has_tool_result,
    last_human_contains,
    tool_call,
)

pytestmark = pytest.mark.asyncio

SLA = b"""# Northstar Service Level Agreement

## Availability Commitment

Northstar Technologies guarantees 99.9 percent monthly uptime for the
Enterprise tier, measured at the load balancer.

## Support Response

Critical incidents receive a one hour response target.
"""


async def seed(pool, tenant, embeddings, *, filename="sla.md", data=SLA):
    version_id = await create_document_version(
        pool, tenant, filename=filename, data=data, mime_type="text/markdown"
    )
    pipeline = IngestionPipeline(pool=pool, store=KnowledgeStore(pool), embeddings=embeddings)
    result = await pipeline.ingest(
        document_version_id=version_id, data=data, filename=filename, mime_type="text/markdown"
    )
    assert result.status == "indexed"


async def create_mission(pool, tenant, objective: str) -> tuple[uuid.UUID, str]:
    """Insert the mission row the Go control plane would create."""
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


def mission_context(tenant, **overrides) -> MissionContext:
    defaults = dict(
        mission_id=uuid.uuid4(),
        organization_id=tenant["organization_id"],
        workspace_id=tenant["workspace_id"],
        thread_id=f"thread-{uuid.uuid4()}",
        allow_external_research=False,
        require_approval_for_external=False,
    )
    defaults.update(overrides)
    return MissionContext(**defaults)


def runtime(pool, embeddings, model, **kwargs) -> MissionRuntime:
    return MissionRuntime(
        pool=pool,
        embeddings=embeddings,
        model=model,
        checkpointer=kwargs.pop("checkpointer", InMemorySaver()),
        **kwargs,
    )


async def collect(stream) -> list[dict]:
    return [event async for event in stream]


async def test_registry_declares_metadata_for_every_tool(pool, embeddings):
    registry = await runtime(pool, embeddings, ScriptedChatModel(steps=[])).build_registry()

    names = registry.names()
    for expected in ("search_knowledge_base", "fetch_passage", "list_documents", "calculator"):
        assert expected in names

    by_name = {s.name: s for s in registry.specs()}
    # Every tool must declare a timeout, or a hung call can occupy a worker.
    assert all(s.timeout_seconds > 0 for s in registry.specs())
    # The only network tool must be permissioned and audited.
    assert by_name["web_research"].permission == "web_research"
    assert by_name["web_research"].audited is True
    assert registry.network_tool_names() == ["web_research"]
    # Read-only knowledge tools must not be marked as leaving the platform.
    assert by_name["search_knowledge_base"].network is False


async def test_supervisor_is_a_real_deep_agent_graph(pool, embeddings):
    """The supervisor must be the official Deep Agents runtime, with its
    planning and delegation tools present."""
    model = ScriptedChatModel(steps=[])
    context = MissionContext(
        mission_id=uuid.uuid4(),
        organization_id=uuid.uuid4(),
        workspace_id=uuid.uuid4(),
        thread_id="t",
    )
    agent = await runtime(pool, embeddings, model).build_agent(context)

    from langgraph.graph.state import CompiledStateGraph

    assert isinstance(agent, CompiledStateGraph)

    await agent.ainvoke(
        {"messages": [{"role": "user", "content": "hello"}]},
        config={"configurable": {"thread_id": "t"}},
        context=context,
    )
    offered = model.tool_names_seen()
    # Deep Agents supplies planning, a filesystem for context offloading, and
    # the delegation tool. Their presence is what distinguishes this from a
    # plain tool-calling agent.
    assert "task" in offered, f"no delegation tool offered: {offered}"
    assert any("todo" in name for name in offered), f"no planning tool offered: {offered}"
    assert any(name in offered for name in ("read_file", "write_file", "ls")), offered


async def test_mission_delegates_to_subagent_which_performs_real_retrieval(
    pool, tenant, embeddings
):
    """The end-to-end proof: supervisor plans, delegates, the sub-agent runs a
    real hybrid search against pgvector, and the answer carries a real citation.
    """
    await seed(pool, tenant, embeddings)

    model = ScriptedChatModel(
        steps=[
            # 1. Supervisor writes a plan.
            Step(
                match=last_human_contains("uptime"),
                tool_calls=[
                    tool_call(
                        "write_todos",
                        {
                            "todos": [
                                {"content": "Find the documented uptime commitment",
                                 "status": "in_progress"},
                                {"content": "Report the finding with a citation",
                                 "status": "pending"},
                            ]
                        },
                    )
                ],
            ),
            # 2. Supervisor delegates to the knowledge specialist.
            Step(
                match=has_tool_result("todo"),
                tool_calls=[
                    tool_call(
                        "task",
                        {
                            "description": "Find the documented uptime commitment",
                            "subagent_type": "knowledge-agent",
                        },
                    )
                ],
            ),
            # 3. Inside the sub-agent: a real knowledge base search.
            Step(
                match=last_human_contains("uptime commitment"),
                tool_calls=[
                    tool_call("search_knowledge_base", {"query": "uptime commitment enterprise"})
                ],
            ),
            # 4. Sub-agent reports back with what retrieval actually returned.
            Step(
                match=has_tool_result("99.9"),
                content=(
                    "The SLA commits to 99.9 percent monthly uptime "
                    "[sla.md · Availability Commitment]."
                ),
            ),
        ],
        fallback="Northstar commits to 99.9 percent monthly uptime for the Enterprise tier "
        "[sla.md · Availability Commitment].",
    )

    objective = "What uptime does our SLA commit to?"
    mission_id, thread_id = await create_mission(pool, tenant, objective)
    context = mission_context(tenant, mission_id=mission_id, thread_id=thread_id)

    events = await collect(
        runtime(pool, embeddings, model).stream(objective=objective, context=context)
    )
    assert events

    # Delegation really happened: the sub-agent saw its own task, not the
    # supervisor's conversation.
    delegated = [
        c for c in model.calls
        if any(m.type == "human" and "uptime commitment" in str(m.content) for m in c)
    ]
    assert delegated, "the knowledge sub-agent was never invoked"
    subagent_turn = delegated[0]
    assert not any(
        "What uptime does our SLA commit to?" in str(m.content) for m in subagent_turn
    ), "sub-agent context was not isolated from the supervisor's conversation"

    # Retrieval really ran, against the real index.
    tool_output = " ".join(
        str(m.content) for call in model.calls for m in call if m.type == "tool"
    )
    assert "99.9" in tool_output, "the knowledge tool returned no real passage"
    assert "sla.md" in tool_output, "retrieval returned no provenance"

    # And it was recorded as a retrieval round tied to this mission.
    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(
                "SELECT count(*) FROM retrieval_runs WHERE mission_id = %s",
                (context.mission_id,),
            )
            assert (await cur.fetchone())[0] >= 1


async def test_subagents_have_narrowed_tool_access(pool, embeddings):
    """Capability separation must be structural, not merely instructed."""
    from agentos_agent.agents.supervisor import build_subagents

    registry = await runtime(
        pool, embeddings, ScriptedChatModel(steps=[])
    ).build_registry()

    subagents = {s["name"]: s for s in build_subagents(registry, include_research=True)}
    knowledge_tools = {t.name for t in subagents["knowledge-agent"]["tools"]}
    research_tools = {t.name for t in subagents["research-agent"]["tools"]}

    # The knowledge agent cannot reach the web, so it cannot blur internal and
    # external provenance even if its prompt fails.
    assert "web_research" not in knowledge_tools
    assert "search_knowledge_base" in knowledge_tools
    # And the research agent cannot read internal documents.
    assert "search_knowledge_base" not in research_tools
    assert "web_research" in research_tools


async def test_research_subagent_absent_when_policy_forbids_it(pool, embeddings):
    from agentos_agent.agents.supervisor import build_subagents

    registry = await runtime(pool, embeddings, ScriptedChatModel(steps=[])).build_registry()
    names = {s["name"] for s in build_subagents(registry, include_research=False)}
    # Removed entirely rather than refused at call time: the supervisor should
    # not plan around a capability it does not have.
    assert "research-agent" not in names
    assert "knowledge-agent" in names and "verification-agent" in names


async def test_external_research_is_refused_without_policy(pool, tenant, embeddings):
    """The policy check must hold even if the model calls the tool directly."""
    await seed(pool, tenant, embeddings)

    model = ScriptedChatModel(
        steps=[
            Step(
                match=last_human_contains("competitor"),
                tool_calls=[tool_call("web_research", {"query": "competitor uptime SLAs"})],
            ),
        ],
        fallback="External research was not available.",
    )
    registry_runtime = runtime(pool, embeddings, model)
    registry = await registry_runtime.build_registry()

    context = mission_context(
        tenant, allow_external_research=False, granted_tools=frozenset({"web_research"})
    )
    tool = registry.get("web_research").tool


    # Invoke the tool directly with the mission's runtime context.
    result = await _call_with_context(tool, {"query": "competitor SLAs"}, context)
    assert "not permitted" in result.lower()


async def test_web_research_refuses_to_fabricate_without_a_provider(pool, tenant, embeddings):
    registry = await runtime(pool, embeddings, ScriptedChatModel(steps=[])).build_registry()
    context = mission_context(
        tenant, allow_external_research=True, granted_tools=frozenset({"web_research"})
    )
    result = await _call_with_context(
        registry.get("web_research").tool, {"query": "market size"}, context
    )
    # The honest failure: no provider means say so, never invent sources.
    assert "no web search provider is configured" in result.lower()
    assert "do not invent" in result.lower()


async def test_ungranted_tool_is_refused(pool, tenant, embeddings):
    registry = await runtime(pool, embeddings, ScriptedChatModel(steps=[])).build_registry()
    context = mission_context(
        tenant, allow_external_research=True, granted_tools=frozenset()
    )
    from agentos_agent.context import ToolPermissionError

    with pytest.raises(ToolPermissionError):
        await _call_with_context(
            registry.get("web_research").tool, {"query": "anything"}, context
        )


async def test_retrieval_round_cap_is_enforced_in_code(pool, tenant, embeddings):
    """The cap must be a guarantee, not a prompt instruction."""
    await seed(pool, tenant, embeddings)
    registry = await runtime(pool, embeddings, ScriptedChatModel(steps=[])).build_registry()
    context = mission_context(tenant, max_retrieval_rounds=2)
    tool = registry.get("search_knowledge_base").tool

    first = await _call_with_context(tool, {"query": "uptime"}, context)
    second = await _call_with_context(tool, {"query": "support"}, context)
    third = await _call_with_context(tool, {"query": "uptime again"}, context)

    assert "round limit" not in first.lower()
    assert "round limit" not in second.lower()
    assert "round limit" in third.lower()


async def test_knowledge_tool_cannot_reach_another_workspace(pool, tenant, embeddings):
    await seed(pool, tenant, embeddings)
    registry = await runtime(pool, embeddings, ScriptedChatModel(steps=[])).build_registry()

    async with pool.connection() as conn:
        async with conn.cursor() as cur:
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

    intruder = MissionContext(
        mission_id=uuid.uuid4(),
        organization_id=other_org,
        workspace_id=other_workspace,
        thread_id=f"thread-{uuid.uuid4()}",
    )
    result = await _call_with_context(
        registry.get("search_knowledge_base").tool, {"query": "uptime"}, intruder
    )
    assert "99.9" not in result
    assert "no matching passages" in result.lower()


async def _call_with_context(tool, args: dict, context: MissionContext) -> str:
    """Invoke a tool with a LangGraph runtime context attached."""
    from langgraph.runtime import Runtime

    return await tool.ainvoke(
        args, config={"configurable": {"__pregel_runtime": Runtime(context=context)}}
    )
