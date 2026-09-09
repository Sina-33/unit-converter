"""Mission execution: LangGraph stream in, contract events out.

The translation here is deliberately conservative. Every event emitted
corresponds to something the graph actually did — a tool started, a sub-agent
returned, an interrupt fired. Nothing is synthesised to make progress look
busier than it is, because a fabricated progress bar is worse than none: it
teaches the user that the display is fiction.

Model reasoning never reaches an event payload. What surfaces is operational
state: which agent, which tool, which query, how many sources, how long.
"""

from __future__ import annotations

import logging
from dataclasses import dataclass
from typing import Any
from uuid import UUID

from agentos_agent.context import MissionContext
from agentos_agent.events import EventEmitter
from agentos_agent.runtime import MissionRuntime, approval_decision

log = logging.getLogger(__name__)

#: Tool names that Deep Agents provides internally. Their calls are real, but
#: surfacing "the agent wrote a todo list" as a tool event buries the work the
#: user cares about, so they are mapped to their own event types instead.
_PLANNING_TOOLS = {"write_todos", "read_todos"}
_DELEGATION_TOOL = "task"
_RETRIEVAL_TOOLS = {"search_knowledge_base", "fetch_passage"}

#: Truncation for free-text pulled into payloads. Events are read by a browser,
#: not an archive; the full text is always available through the API.
_SNIPPET = 400


@dataclass(slots=True)
class ExecutionOutcome:
    status: str
    output: str | None = None
    detail: str | None = None
    pending_approval: dict[str, Any] | None = None


class MissionExecutor:
    """Runs a mission and emits its execution events."""

    def __init__(self, *, runtime: MissionRuntime, emitter: EventEmitter) -> None:
        self._runtime = runtime
        self._emitter = emitter

    async def run(
        self,
        *,
        objective: str,
        context: MissionContext,
        resume: dict[str, Any] | None = None,
    ) -> ExecutionOutcome:
        mission_id = context.mission_id

        if resume is None:
            await self._emitter.emit(
                mission_id, "mission.started", {"objective": objective[:_SNIPPET]}
            )

        final_text: str | None = None
        try:
            async for update in self._runtime.stream(
                objective=objective, context=context, resume=resume
            ):
                text = await self._handle_update(mission_id, update)
                if text:
                    final_text = text
        except Exception as exc:
            # A mission failure is a normal outcome, not a crash: record it as
            # an event so the UI can show what happened, then report it.
            log.exception("mission %s failed", mission_id)
            detail = _user_safe_error(exc)
            await self._emitter.emit(mission_id, "mission.failed", {"error": detail})
            return ExecutionOutcome(status="failed", detail=detail)

        state = await self._runtime.get_state(context)
        if state.interrupts:
            approval = _describe_interrupt(state.interrupts[0])
            await self._emitter.emit(mission_id, "approval.required", approval)
            return ExecutionOutcome(status="awaiting_approval", pending_approval=approval)

        await self._emitter.emit(
            mission_id, "mission.completed", {"has_output": bool(final_text)}
        )
        return ExecutionOutcome(status="completed", output=final_text)

    async def resume(
        self,
        *,
        context: MissionContext,
        decision: str,
        message: str | None = None,
        edited_args: dict[str, Any] | None = None,
    ) -> ExecutionOutcome:
        await self._emitter.emit(
            context.mission_id, "approval.resolved", {"decision": decision}
        )
        return await self.run(
            objective="",
            context=context,
            resume=approval_decision(decision, message=message, edited_args=edited_args),
        )

    async def _handle_update(self, mission_id: UUID, update: dict[str, Any]) -> str | None:
        """Translate one graph update into events, returning any final text."""
        final_text: str | None = None

        for node_name, node_output in (update or {}).items():
            if not isinstance(node_output, dict):
                continue

            for todo_event in _todo_events(node_output):
                await self._emitter.emit(mission_id, "plan.updated", todo_event)

            for message in node_output.get("messages", []) or []:
                message_type = getattr(message, "type", None)

                if message_type == "ai":
                    for call in getattr(message, "tool_calls", []) or []:
                        await self._emit_tool_start(mission_id, call)
                    text = _message_text(message)
                    # Text from the top-level agent with no pending tool calls
                    # is the mission's answer.
                    if text and not getattr(message, "tool_calls", None):
                        final_text = text

                elif message_type == "tool":
                    await self._emit_tool_end(mission_id, message, node_name)

        return final_text

    async def _emit_tool_start(self, mission_id: UUID, call: dict[str, Any]) -> None:
        name = call.get("name", "")
        args = call.get("args") or {}

        if name in _PLANNING_TOOLS:
            return  # Covered by plan.updated from the todo state.

        if name == _DELEGATION_TOOL:
            await self._emitter.emit(
                mission_id,
                "subagent.started",
                {
                    "agent": args.get("subagent_type", "unknown"),
                    "task": str(args.get("description", ""))[:_SNIPPET],
                },
            )
            return

        if name in _RETRIEVAL_TOOLS:
            await self._emitter.emit(
                mission_id,
                "retrieval.started",
                {"tool": name, "query": str(args.get("query", ""))[:_SNIPPET]},
            )
            return

        await self._emitter.emit(
            mission_id, "tool.started", {"tool": name, "arguments": _safe_args(args)}
        )

    async def _emit_tool_end(self, mission_id: UUID, message: Any, node_name: str) -> None:
        name = getattr(message, "name", "") or ""
        content = _message_text(message)
        failed = getattr(message, "status", None) == "error"

        if name in _PLANNING_TOOLS:
            return

        if name == _DELEGATION_TOOL:
            await self._emitter.emit(
                mission_id,
                "subagent.failed" if failed else "subagent.completed",
                {"summary": content[:_SNIPPET]},
            )
            return

        if name in _RETRIEVAL_TOOLS:
            await self._emitter.emit(
                mission_id,
                "retrieval.completed",
                {
                    "tool": name,
                    # Counted from the tool's own numbered output, so the figure
                    # reflects what the agent actually received.
                    "source_count": content.count("chunk_id:"),
                    "evidence_strength": _evidence_strength(content),
                },
            )
            return

        await self._emitter.emit(
            mission_id,
            "tool.failed" if failed else "tool.completed",
            {"tool": name, "result": content[:_SNIPPET], "node": node_name},
        )


def _todo_events(node_output: dict[str, Any]) -> list[dict[str, Any]]:
    todos = node_output.get("todos")
    if not todos:
        return []
    return [
        {
            "todos": [
                {
                    "content": str(t.get("content", ""))[:200],
                    "status": t.get("status", "pending"),
                }
                for t in todos
                if isinstance(t, dict)
            ]
        }
    ]


def _evidence_strength(content: str) -> str:
    lowered = content.lower()
    if "evidence assessment: weak" in lowered:
        return "weak"
    if "evidence assessment: strong" in lowered:
        return "strong"
    return "unknown"


def _message_text(message: Any) -> str:
    content = getattr(message, "content", "")
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return " ".join(
            part.get("text", "") for part in content if isinstance(part, dict)
        )
    return str(content)


def _safe_args(args: dict[str, Any]) -> dict[str, Any]:
    """Trim tool arguments for display.

    Arguments are model-authored and can be large; they are also shown in the
    UI, so they are truncated rather than passed through wholesale.
    """
    out: dict[str, Any] = {}
    for key, value in list(args.items())[:10]:
        text = value if isinstance(value, (int, float, bool)) else str(value)
        out[str(key)[:60]] = text if not isinstance(text, str) else text[:200]
    return out


def _describe_interrupt(interrupt: Any) -> dict[str, Any]:
    """Render a LangGraph interrupt as an approval request."""
    value = getattr(interrupt, "value", None)
    entry: dict[str, Any] = {}
    if isinstance(value, list) and value:
        entry = value[0] if isinstance(value[0], dict) else {}
    elif isinstance(value, dict):
        entry = value

    action = entry.get("action_request") or entry.get("action") or {}
    tool_name = action.get("action") or action.get("name") or entry.get("tool_name")
    tool_args = action.get("args") or entry.get("tool_args")

    return {
        "interrupt_id": str(getattr(interrupt, "id", "") or "pending"),
        "kind": "tool_approval" if tool_name else "review",
        "prompt": str(
            entry.get("description")
            or f"Approve the {tool_name} action?"
            if tool_name
            else "This mission requires your approval to continue."
        )[:2000],
        "tool_name": tool_name,
        "tool_args": tool_args if isinstance(tool_args, dict) else None,
    }


def _user_safe_error(exc: Exception) -> str:
    """A message safe to show a business user.

    Internal exception text can carry connection strings, file paths and
    provider payloads, so only a curated summary is surfaced.
    """
    name = type(exc).__name__
    if "Timeout" in name or isinstance(exc, TimeoutError):
        return "The mission timed out while waiting for a model or tool response."
    if "Recursion" in name:
        return "The mission exceeded its step limit before reaching a conclusion."
    return "The mission stopped because of an internal error. The team has been notified."
