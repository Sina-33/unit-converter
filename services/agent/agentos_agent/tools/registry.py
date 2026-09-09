"""Tool registry.

Tools are declared with the metadata the platform needs around them —
permission, timeout, whether a call is audited, whether it can reach the
network — rather than as bare functions. That metadata is what the Go control
plane displays, what the audit trail records, and what the permission check
reads.
"""

from __future__ import annotations

import asyncio
import functools
import logging
from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

from langchain_core.tools import BaseTool

from agentos_agent.context import ToolPermissionError

log = logging.getLogger(__name__)


@dataclass(frozen=True, slots=True)
class ToolSpec:
    """Declared metadata for one tool."""

    name: str
    description: str
    #: Permission key checked against the mission's granted tools. None means
    #: always available (the read-only knowledge tools every mission needs).
    permission: str | None = None
    timeout_seconds: float = 30.0
    #: Whether each invocation is written to the audit trail. Reserved for
    #: tools that leave the platform or change state.
    audited: bool = False
    #: Whether the tool can reach the network. Used to decide which tools need
    #: a human-in-the-loop interrupt under a restrictive workspace policy.
    network: bool = False
    source: str = "builtin"
    tags: tuple[str, ...] = ()


@dataclass
class RegisteredTool:
    spec: ToolSpec
    tool: BaseTool


class ToolRegistry:
    """Holds the tools available to a runtime, keyed by name."""

    def __init__(self) -> None:
        self._tools: dict[str, RegisteredTool] = {}

    def register(self, spec: ToolSpec, tool: BaseTool) -> None:
        if spec.name in self._tools:
            raise ValueError(f"tool {spec.name!r} is already registered")
        if tool.name != spec.name:
            # A mismatch would make the audit trail and the permission check
            # disagree with what the model actually called.
            raise ValueError(
                f"tool name {tool.name!r} does not match its spec name {spec.name!r}"
            )
        self._tools[spec.name] = RegisteredTool(spec=spec, tool=tool)

    def get(self, name: str) -> RegisteredTool:
        try:
            return self._tools[name]
        except KeyError:
            raise KeyError(f"unknown tool {name!r}") from None

    def names(self) -> list[str]:
        return sorted(self._tools)

    def specs(self) -> list[ToolSpec]:
        return [t.spec for t in self._tools.values()]

    def tools_for(self, names: list[str] | None = None) -> list[BaseTool]:
        """Return LangChain tools, optionally narrowed to a sub-agent's set."""
        if names is None:
            return [t.tool for t in self._tools.values()]
        return [self.get(name).tool for name in names]

    def network_tool_names(self) -> list[str]:
        return sorted(name for name, t in self._tools.items() if t.spec.network)


def guarded(spec: ToolSpec, context_getter: Callable[[], Any]) -> Callable:
    """Wrap a tool coroutine with its permission check and timeout.

    Both live here rather than in each tool body so a new tool cannot forget
    them, and so a hung external call can never occupy a worker indefinitely.
    """

    def decorator(fn: Callable) -> Callable:
        @functools.wraps(fn)
        async def wrapper(*args, **kwargs):
            if spec.permission is not None:
                context = context_getter()
                if not context.may_use(spec.permission):
                    raise ToolPermissionError(
                        f"The {spec.name} tool is not enabled for this mission."
                    )
            try:
                return await asyncio.wait_for(fn(*args, **kwargs), timeout=spec.timeout_seconds)
            except TimeoutError:
                log.warning("tool %s timed out after %ss", spec.name, spec.timeout_seconds)
                # Returned as a string, not raised: the agent should be able to
                # note the failure and continue rather than lose the mission.
                return (
                    f"The {spec.name} tool timed out after {spec.timeout_seconds:.0f} seconds. "
                    "Continue without this result, or try a narrower request."
                )

        return wrapper

    return decorator
