"""The Deep Agent supervisor and its specialist sub-agents.

This is where AgentOS instantiates the official LangChain Deep Agents runtime:
`deepagents.create_deep_agent` builds a LangGraph graph that already provides
planning (the todo tool), a virtual filesystem for context offloading, and
sub-agent delegation through the `task` tool. AgentOS supplies the domain: the
tools, the specialists, the permission policy and the durable checkpointer.

Two design decisions worth naming.

Sub-agents are declarative `SubAgent` specs rather than separately compiled
graphs. That keeps them in the parent's middleware stack — so they inherit the
filesystem and planning behaviour — while running in isolated context, which is
the property that matters: a verification agent that inherited the supervisor's
conversation would be re-reading the reasoning it is supposed to check
independently.

Tool access is narrowed per specialist. The research agent cannot search
internal documents and the knowledge agent cannot reach the web, so neither can
blur internal and external provenance even if a prompt fails to hold.

Deep Agents supplies the virtual filesystem (context offloading) and sub-agent
delegation out of the box. Planning is opt-in, so `TodoListMiddleware` is added
explicitly: long-horizon missions need a plan the supervisor can revise as it
learns, and without it the agent has no structured way to track progress across
many delegations.
"""

from __future__ import annotations

import logging
from typing import Any

from deepagents import SubAgent, create_deep_agent
from langchain.agents.middleware import SummarizationMiddleware, TodoListMiddleware
from langchain.agents.middleware.human_in_the_loop import InterruptOnConfig
from langchain_core.language_models import BaseChatModel
from langgraph.checkpoint.base import BaseCheckpointSaver

from agentos_agent.agents.prompts import (
    ANALYSIS_PROMPT,
    KNOWLEDGE_PROMPT,
    REPORT_PROMPT,
    RESEARCH_PROMPT,
    SUPERVISOR_PROMPT,
    VERIFICATION_PROMPT,
)
from agentos_agent.context import MissionContext
from agentos_agent.tools.registry import ToolRegistry

log = logging.getLogger(__name__)

#: Tools each specialist may call. Narrower than the supervisor's set on
#: purpose: capability separation is enforced by what a sub-agent is given,
#: not by asking it nicely in a prompt.
KNOWLEDGE_TOOLS = ["search_knowledge_base", "fetch_passage", "list_documents"]
RESEARCH_TOOLS = ["web_research", "current_date"]
ANALYSIS_TOOLS = ["search_knowledge_base", "fetch_passage", "calculator", "current_date"]
VERIFICATION_TOOLS = [
    "search_knowledge_base",
    "fetch_passage",
    "calculator",
    "list_mission_evidence",
    "record_claim_verification",
]
REPORT_TOOLS = [
    "search_knowledge_base",
    "fetch_passage",
    "calculator",
    "current_date",
    "list_mission_evidence",
    "publish_report",
]


def build_subagents(
    registry: ToolRegistry,
    *,
    include_research: bool,
    interrupt_on: dict[str, Any] | None = None,
) -> list[SubAgent]:
    """Declare the specialists.

    The research agent is omitted entirely when the workspace forbids external
    research, rather than being included and refused at call time: a tool the
    model cannot see is a stronger guarantee than one it is told not to use,
    and it keeps the supervisor from planning around a capability it lacks.
    """

    def tools(names: list[str]) -> list:
        available = set(registry.names())
        return registry.tools_for([n for n in names if n in available])

    subagents: list[SubAgent] = [
        SubAgent(
            name="knowledge-agent",
            description=(
                "Searches the company's internal documents and returns evidence with "
                "exact citations. Delegate to this whenever you need to know what the "
                "company's own documents say. Give it a specific question."
            ),
            system_prompt=KNOWLEDGE_PROMPT,
            tools=tools(KNOWLEDGE_TOOLS),
        ),
        SubAgent(
            name="analysis-agent",
            description=(
                "Compares, maps and assesses gathered evidence: requirement mapping, "
                "gap analysis, contradiction detection, risk assessment, prioritisation. "
                "Give it the evidence and the analytical question."
            ),
            system_prompt=ANALYSIS_PROMPT,
            tools=tools(ANALYSIS_TOOLS),
        ),
        SubAgent(
            name="verification-agent",
            description=(
                "Independently checks whether specific claims are supported by evidence, "
                "returning a state per claim (verified, partially supported, unsupported, "
                "conflicting, insufficient, human review required). Delegate the important "
                "claims before finalising any deliverable."
            ),
            system_prompt=VERIFICATION_PROMPT,
            tools=tools(VERIFICATION_TOOLS),
        ),
        SubAgent(
            name="report-agent",
            description=(
                "Writes the final deliverable: executive report, risk register, compliance "
                "matrix, comparison or research brief. Give it the findings, the "
                "verification results and the document type required."
            ),
            system_prompt=REPORT_PROMPT,
            tools=tools(REPORT_TOOLS),
        ),
    ]

    if include_research and "web_research" in registry.names():
        research = SubAgent(
            name="research-agent",
            description=(
                "Researches public web sources for information not held in company "
                "documents. Returns external findings with URLs, clearly labelled as "
                "external. Only available when the workspace permits external research."
            ),
            system_prompt=RESEARCH_PROMPT,
            tools=tools(RESEARCH_TOOLS),
        )
        # The interrupt has to sit on the agent that actually holds the tool.
        # Configuring it only on the supervisor would leave the sub-agent free
        # to make the outbound call unsupervised, which is the exact thing
        # approval exists to prevent.
        if interrupt_on:
            research["interrupt_on"] = interrupt_on
        subagents.insert(1, research)
    return subagents


def build_interrupts(context: MissionContext, registry: ToolRegistry) -> dict[str, Any]:
    """Configure human-in-the-loop interrupts.

    Deep Agents pauses the graph before a configured tool executes and persists
    the interrupt through the checkpointer, so the mission survives the wait —
    a browser refresh, a restart, or an approval that arrives the next morning.
    """
    interrupts: dict[str, Any] = {}
    if context.require_approval_for_external:
        for name in registry.network_tool_names():
            interrupts[name] = InterruptOnConfig(
                allowed_decisions=["approve", "edit", "reject"],
                description=(
                    "This mission wants to send a query to an external search provider. "
                    "Approve to allow it, edit to change the query, or reject to continue "
                    "using internal knowledge only."
                ),
            )
    return interrupts


def create_supervisor(
    *,
    model: BaseChatModel | str,
    registry: ToolRegistry,
    context: MissionContext,
    checkpointer: BaseCheckpointSaver | None = None,
    subagent_model: BaseChatModel | str | None = None,
):
    """Build the supervisor Deep Agent for one mission's policy.

    The returned graph is a compiled LangGraph and is stateless with respect to
    any single mission: per-mission state lives in the checkpointer under the
    thread id, and per-mission scope arrives through the runtime context. The
    graph is rebuilt per policy shape (which specialists exist, which tools need
    approval), not per mission.
    """
    interrupt_on = build_interrupts(context, registry)
    subagents = build_subagents(
        registry,
        include_research=context.allow_external_research,
        interrupt_on=interrupt_on,
    )
    if subagent_model is not None:
        for spec in subagents:
            spec["model"] = subagent_model

    supervisor_tools = registry.tools_for(
        [
            name
            for name in registry.names()
            # The supervisor delegates retrieval rather than doing it, but keeps
            # the cheap read-only tools so a simple question does not require a
            # full sub-agent round trip.
            if name
            in {
                "list_documents",
                "search_knowledge_base",
                "calculator",
                "current_date",
                "list_mission_evidence",
                # The supervisor can publish directly, so a mission that needs
                # a short deliverable does not require a full delegation round.
                "publish_report",
            }
        ]
    )

    middleware = [
        # Structured planning: the todo list the supervisor writes and revises.
        TodoListMiddleware(),
        # Long missions accumulate delegation results faster than any context
        # window absorbs them; summarization keeps execution going instead of
        # failing at the limit.
        SummarizationMiddleware(
            model=model,
            trigger=("tokens", 80_000),
            keep=("messages", 20),
        ),
    ]

    log.info(
        "building supervisor: %d subagents, %d supervisor tools, %d interrupts",
        len(subagents),
        len(supervisor_tools),
        len(interrupt_on),
    )

    return create_deep_agent(
        model=model,
        tools=supervisor_tools,
        system_prompt=SUPERVISOR_PROMPT,
        subagents=subagents,
        middleware=middleware,
        checkpointer=checkpointer,
        # The supervisor holds no network tools itself, so its own interrupt
        # config is empty; the gate lives on the research sub-agent above.
        interrupt_on=None,
        context_schema=MissionContext,
        name="agentos-supervisor",
    )
