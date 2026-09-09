"""Chat model access.

A thin provider abstraction rather than a framework wrapper: the Deep Agents
runtime binds LangChain models directly, but retrieval-side components (query
rewriting, verification scoring) need a small, testable surface that can be
stubbed without pulling a graph runtime into a unit test.
"""

from __future__ import annotations

import asyncio
import json
import logging
import os
from abc import ABC, abstractmethod
from dataclasses import dataclass

log = logging.getLogger(__name__)


class LLMError(Exception):
    """Raised when a model call cannot be completed."""


@dataclass(frozen=True, slots=True)
class ChatResult:
    text: str
    model: str
    input_tokens: int | None = None
    output_tokens: int | None = None


class ChatModel(ABC):
    model: str

    @abstractmethod
    async def complete(
        self, *, system: str, user: str, temperature: float = 0.0, max_tokens: int = 1024
    ) -> ChatResult:
        """Single-turn completion."""

    async def complete_json(
        self,
        *,
        system: str,
        user: str,
        schema_hint: str,
        max_tokens: int = 1024,
        attempts: int = 2,
    ) -> dict:
        """Completion parsed as JSON, with a bounded repair loop.

        Models emit malformed or prose-wrapped JSON often enough that trusting
        the first response is a reliability bug. One repair attempt recovers
        most cases; beyond that the caller gets an error rather than a hang.
        """
        prompt = user
        last_error: Exception | None = None
        for attempt in range(attempts):
            result = await self.complete(
                system=system,
                user=prompt,
                temperature=0.0,
                max_tokens=max_tokens,
            )
            try:
                return _extract_json(result.text)
            except ValueError as exc:
                last_error = exc
                log.warning("model returned unparseable JSON (attempt %d)", attempt + 1)
                prompt = (
                    f"{user}\n\nYour previous reply was not valid JSON. "
                    f"Reply with JSON only, matching:\n{schema_hint}"
                )
        raise LLMError("The model did not return valid structured output.") from last_error


def _extract_json(text: str) -> dict:
    """Pull a JSON object out of a model reply, tolerating code fences."""
    stripped = text.strip()
    if stripped.startswith("```"):
        stripped = stripped.split("\n", 1)[-1]
        if stripped.endswith("```"):
            stripped = stripped[: stripped.rfind("```")]
    stripped = stripped.strip()
    try:
        parsed = json.loads(stripped)
    except json.JSONDecodeError:
        start, end = stripped.find("{"), stripped.rfind("}")
        if start == -1 or end <= start:
            raise ValueError("no JSON object found in model output") from None
        parsed = json.loads(stripped[start : end + 1])
    if not isinstance(parsed, dict):
        raise ValueError("model output was not a JSON object")
    return parsed


class OpenAICompatibleChatModel(ChatModel):
    """Any provider exposing POST /v1/chat/completions."""

    def __init__(
        self,
        *,
        api_key: str,
        base_url: str = "https://api.openai.com/v1",
        model: str = "gpt-4o-mini",
        timeout: float = 90.0,
        max_retries: int = 3,
    ) -> None:
        if not api_key:
            raise LLMError("An API key is required for the chat provider.")
        self._api_key = api_key
        self._base_url = base_url.rstrip("/")
        self.model = model
        self._timeout = timeout
        self._max_retries = max_retries

    async def complete(
        self, *, system: str, user: str, temperature: float = 0.0, max_tokens: int = 1024
    ) -> ChatResult:
        import httpx

        payload = {
            "model": self.model,
            "temperature": temperature,
            "max_tokens": max_tokens,
            "messages": [
                {"role": "system", "content": system},
                {"role": "user", "content": user},
            ],
        }
        delay = 1.0
        last_error: Exception | None = None
        async with httpx.AsyncClient(timeout=self._timeout) as client:
            for attempt in range(self._max_retries):
                try:
                    response = await client.post(
                        f"{self._base_url}/chat/completions",
                        json=payload,
                        headers={"Authorization": f"Bearer {self._api_key}"},
                    )
                    if response.status_code == 429 or response.status_code >= 500:
                        raise httpx.HTTPStatusError(
                            f"chat provider returned {response.status_code}",
                            request=response.request,
                            response=response,
                        )
                    response.raise_for_status()
                    data = response.json()
                    usage = data.get("usage") or {}
                    return ChatResult(
                        text=data["choices"][0]["message"]["content"] or "",
                        model=data.get("model", self.model),
                        input_tokens=usage.get("prompt_tokens"),
                        output_tokens=usage.get("completion_tokens"),
                    )
                except (httpx.HTTPStatusError, httpx.TransportError) as exc:
                    last_error = exc
                    status = getattr(getattr(exc, "response", None), "status_code", None)
                    if status is not None and status < 500 and status != 429:
                        raise LLMError(f"Model request rejected: {status}") from exc
                    if attempt == self._max_retries - 1:
                        break
                    await asyncio.sleep(delay)
                    delay *= 2
        raise LLMError("The model provider is unavailable.") from last_error


def chat_model_from_env(role: str = "default") -> ChatModel | None:
    """Build the model configured for a role, or None when unconfigured.

    Roles (supervisor, subagent, verification) can point at different models:
    verification in particular benefits from a stronger model than the one
    doing routine delegation. Each falls back to the shared default.
    """
    api_key = os.getenv("AGENTOS_LLM_API_KEY") or os.getenv("OPENAI_API_KEY")
    if not api_key:
        return None
    role_key = f"AGENTOS_{role.upper()}_MODEL"
    return OpenAICompatibleChatModel(
        api_key=api_key,
        base_url=os.getenv("AGENTOS_LLM_BASE_URL", "https://api.openai.com/v1"),
        model=os.getenv(role_key) or os.getenv("AGENTOS_LLM_MODEL", "gpt-4o-mini"),
    )
