"""Mission runtime: assembles tools, agents and durable state.

This is the composition root. It owns the connection pool, the checkpointer and
the tool registry, and it turns a mission request into a streaming execution.

Durability comes from LangGraph's Postgres checkpointer. Every step of the graph
is written under the mission's thread id, so an interrupted mission — a browser
closed, a service restarted, a human approval that arrives hours later — resumes
from its last checkpoint rather than starting over.
"""

from __future__ import annotations

import logging
from collections.abc import AsyncIterator
from dataclasses import dataclass
from typing import Any

from langchain_core.language_models import BaseChatModel
from langgraph.checkpoint.base import BaseCheckpointSaver
from psycopg_pool import AsyncConnectionPool

from agentos_agent.agents.supervisor import create_supervisor
from agentos_agent.context import MissionContext
from agentos_agent.deliverables.publisher import DeliverablePublisher
from agentos_agent.retrieval.embeddings import EmbeddingProvider
from agentos_agent.retrieval.query import QueryPlanner
from agentos_agent.retrieval.rerank import Reranker, reranker_from_env
from agentos_agent.retrieval.retriever import Retriever
from agentos_agent.retrieval.store import KnowledgeStore
from agentos_agent.tools.compute import build_compute_tools
from agentos_agent.tools.knowledge import build_knowledge_tools
from agentos_agent.tools.deliverables import build_deliverable_tools
from agentos_agent.tools.mcp import MCPServerConfig, MCPToolLoader, load_workspace_servers
from agentos_agent.tools.registry import ToolRegistry
from agentos_agent.tools.research import WebSearchProvider, build_research_tools

log = logging.getLogger(__name__)


def approval_decision(
    decision: str, *, message: str | None = None, edited_args: dict[str, Any] | None = None
) -> dict[str, Any]:
    """Build the resume payload for a human approval decision.

    The wire shape belongs here rather than in the Go control plane or the UI:
    those speak in approve/reject/edit, and this is the one place that has to
    track how the middleware expects to receive it.
    """
    if decision not in ("approve", "reject", "edit"):
        raise ValueError(f"unknown approval decision {decision!r}")

    entry: dict[str, Any] = {"type": decision}
    if decision == "reject" and message:
        entry["message"] = message
    if decision == "edit":
        if edited_args is None:
            raise ValueError("an edit decision requires edited_args")
        entry["args"] = edited_args
    return {"decisions": [entry]}


@dataclass(slots=True)
class MissionResult:
    """Terminal outcome of a mission run."""

    status: str
    output: str
    interrupt: dict[str, Any] | None = None


class MissionRuntime:
    """Builds and runs missions."""

    def __init__(
        self,
        *,
        pool: AsyncConnectionPool,
        embeddings: EmbeddingProvider,
        model: BaseChatModel | str,
        checkpointer: BaseCheckpointSaver | None = None,
        planner_model: Any = None,
        search_provider: WebSearchProvider | None = None,
        reranker: Reranker | None = None,
        subagent_model: BaseChatModel | str | None = None,
        mcp_servers: list[MCPServerConfig] | None = None,
        storage: Any = None,
    ) -> None:
        self._pool = pool
        self._model = model
        self._subagent_model = subagent_model
        self._checkpointer = checkpointer
        self._mcp_servers = mcp_servers or []
        self._search_provider = search_provider

        self._store = KnowledgeStore(pool)
        self._publisher = DeliverablePublisher(pool=pool, storage=storage)
        self._retriever = Retriever(
            pool=pool,
            store=self._store,
            embeddings=embeddings,
            planner=QueryPlanner(planner_model),
            reranker=reranker or reranker_from_env(),
        )

    async def build_registry(self, context: MissionContext | None = None) -> ToolRegistry:
        """Assemble the tool registry, including any MCP tools."""
        registry = ToolRegistry()
        build_knowledge_tools(registry, retriever=self._retriever, store=self._store)
        build_compute_tools(registry)
        build_research_tools(registry, provider=self._search_provider, store=self._store)
        build_deliverable_tools(registry, publisher=self._publisher)
        servers = self._mcp_servers
        if servers is None and context is not None:
            # MCP servers are per-workspace configuration owned by the control
            # plane, so they are looked up per mission rather than frozen into
            # the process at startup.
            servers = await load_workspace_servers(self._pool, context.workspace_id)
        if servers:
            await MCPToolLoader(servers).load(registry)
        return registry

    async def build_agent(self, context: MissionContext):
        registry = await self.build_registry(context)
        return create_supervisor(
            model=self._model,
            registry=registry,
            context=context,
            checkpointer=self._checkpointer,
            subagent_model=self._subagent_model,
        )

    async def stream(
        self, *, objective: str, context: MissionContext, resume: Any = None
    ) -> AsyncIterator[dict[str, Any]]:
        """Run a mission, yielding raw graph events.

        Passing `resume` continues an interrupted mission from its checkpoint
        instead of re-running it: the human-in-the-loop path and the
        recover-after-restart path are the same mechanism.
        """
        from langgraph.types import Command

        agent = await self.build_agent(context)
        config = {
            "configurable": {"thread_id": context.thread_id},
            # A hard ceiling on graph steps. Without it, a model that keeps
            # delegating can run until it exhausts a budget rather than failing.
            "recursion_limit": 100,
        }

        if resume is not None:
            payload: Any = Command(resume=resume)
        else:
            payload = {"messages": [{"role": "user", "content": objective}]}

        async for event in agent.astream(
            payload, config=config, context=context, stream_mode="updates"
        ):
            yield event

    async def get_state(self, context: MissionContext):
        """Read a mission's checkpointed state, including pending interrupts."""
        agent = await self.build_agent(context)
        return await agent.aget_state(
            {"configurable": {"thread_id": context.thread_id}}
        )


async def create_checkpointer(connection_string: str) -> BaseCheckpointSaver:
    """Open the Postgres checkpointer and ensure its schema exists.

    `setup()` is idempotent, so calling it on every start keeps the checkpoint
    tables in step with the installed langgraph version without a separate
    migration step for them.
    """
    from langgraph.checkpoint.postgres.aio import AsyncPostgresSaver

    saver_context = AsyncPostgresSaver.from_conn_string(connection_string)
    saver = await saver_context.__aenter__()
    await saver.setup()
    return saver
