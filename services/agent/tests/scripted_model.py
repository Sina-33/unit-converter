"""A scripted chat model for exercising the real agent graph without an API key.

The model is the only stubbed component in the agent tests. Everything else —
the Deep Agents graph, the `task` delegation tool, sub-agent isolation, the
tool registry, retrieval against pgvector and Postgres FTS, the checkpointer —
is the real implementation. Scripting the model is what makes the graph's
behaviour assertable: with a live model the test could only check that
*something* happened, not that delegation occurred in the right order.

Each script step matches on what the model would actually see, so a step firing
proves the graph reached that state rather than merely replaying a sequence.
"""

from __future__ import annotations

import uuid
from collections.abc import Callable, Sequence
from dataclasses import dataclass, field
from typing import Any

from langchain_core.callbacks import AsyncCallbackManagerForLLMRun, CallbackManagerForLLMRun
from langchain_core.language_models import BaseChatModel
from langchain_core.messages import AIMessage, BaseMessage
from langchain_core.outputs import ChatGeneration, ChatResult


@dataclass
class Step:
    """One scripted turn.

    `match` decides whether this step applies to the current conversation,
    which is what ties the script to real graph state.
    """

    match: Callable[[list[BaseMessage]], bool]
    tool_calls: list[dict[str, Any]] = field(default_factory=list)
    content: str = ""
    #: Steps fire at most once unless marked repeatable.
    repeatable: bool = False


def tool_call(name: str, args: dict[str, Any]) -> dict[str, Any]:
    return {"name": name, "args": args, "id": f"call_{uuid.uuid4().hex[:8]}", "type": "tool_call"}


def last_human_contains(*needles: str) -> Callable[[list[BaseMessage]], bool]:
    """Match on the task text a sub-agent was delegated."""

    def predicate(messages: list[BaseMessage]) -> bool:
        for message in reversed(messages):
            if message.type == "human":
                text = _text(message).lower()
                return all(n.lower() in text for n in needles)
        return False

    return predicate


def has_tool_result(*needles: str) -> Callable[[list[BaseMessage]], bool]:
    """Match once a tool has returned content containing all needles."""

    def predicate(messages: list[BaseMessage]) -> bool:
        blob = " ".join(_text(m) for m in messages if m.type == "tool").lower()
        return all(n.lower() in blob for n in needles)

    return predicate


def always(messages: list[BaseMessage]) -> bool:
    return True


def _text(message: BaseMessage) -> str:
    content = message.content
    if isinstance(content, str):
        return content
    return " ".join(
        part.get("text", "") for part in content if isinstance(part, dict)
    )


class ScriptedChatModel(BaseChatModel):
    """Replays scripted turns, recording everything it was asked."""

    steps: list[Step]
    fallback: str = "Done."
    # Shared mutable recorders: deliberate. One model instance is threaded
    # through the whole graph, and these accumulate what it was asked so the
    # tests can assert on delegation and tool exposure.
    calls: list[list[BaseMessage]] = []  # noqa: RUF012
    fired: list[int] = []  # noqa: RUF012
    bound_tool_names: list[str] = []  # noqa: RUF012

    model_config = {"arbitrary_types_allowed": True}  # noqa: RUF012

    @property
    def _llm_type(self) -> str:
        return "scripted"

    def _select(self, messages: list[BaseMessage]) -> Step | None:
        for index, step in enumerate(self.steps):
            if index in self.fired and not step.repeatable:
                continue
            if step.match(messages):
                self.fired.append(index)
                return step
        return None

    def _generate(
        self,
        messages: list[BaseMessage],
        stop: list[str] | None = None,
        run_manager: CallbackManagerForLLMRun | None = None,
        **kwargs: Any,
    ) -> ChatResult:
        self.calls.append(list(messages))
        step = self._select(messages)
        if step is None:
            message = AIMessage(content=self.fallback)
        else:
            message = AIMessage(content=step.content, tool_calls=list(step.tool_calls))
        return ChatResult(generations=[ChatGeneration(message=message)])

    async def _agenerate(
        self,
        messages: list[BaseMessage],
        stop: list[str] | None = None,
        run_manager: AsyncCallbackManagerForLLMRun | None = None,
        **kwargs: Any,
    ) -> ChatResult:
        return self._generate(messages, stop, None, **kwargs)

    def bind_tools(self, tools: Sequence[Any], **kwargs: Any) -> BaseChatModel:
        # Tool binding is recorded but does not constrain the script: the test
        # asserts on which tools were actually offered to the model.
        # Recorded in place: the model is a pydantic object shared across the
        # graph, and rebinding fields on it would fail validation.
        self.bound_tool_names.extend(
            getattr(t, "name", getattr(t, "__name__", str(t))) for t in tools
        )
        return self

    def tool_names_seen(self) -> list[str]:
        return sorted(set(self.bound_tool_names))
