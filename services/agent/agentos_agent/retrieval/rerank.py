"""Optional reranking stage.

Reranking measurably improves precision, but it must never be load-bearing:
if no reranker is configured or the provider fails, retrieval falls back to the
fused ranking rather than failing the mission.
"""

from __future__ import annotations

import logging
import os
from abc import ABC, abstractmethod
from dataclasses import replace

from agentos_agent.retrieval.store import RetrievedChunk

log = logging.getLogger(__name__)


class Reranker(ABC):
    name: str = "reranker"

    @abstractmethod
    async def rerank(
        self, *, query: str, candidates: list[RetrievedChunk], top_n: int
    ) -> list[RetrievedChunk]:
        """Reorder candidates by relevance to the query."""


class NoopReranker(Reranker):
    """Passthrough used when no reranker is configured."""

    name = "none"

    async def rerank(
        self, *, query: str, candidates: list[RetrievedChunk], top_n: int
    ) -> list[RetrievedChunk]:
        return candidates[:top_n]


class CohereReranker(Reranker):
    """Cross-encoder reranking via Cohere's rerank endpoint.

    Any provider with a rerank API fits the same shape; this one is
    implemented because it needs no local model weights.
    """

    def __init__(
        self,
        *,
        api_key: str,
        model: str = "rerank-v3.5",
        base_url: str = "https://api.cohere.com/v2",
        timeout: float = 30.0,
    ) -> None:
        self._api_key = api_key
        self._base_url = base_url.rstrip("/")
        self.name = model
        self._model = model
        self._timeout = timeout

    async def rerank(
        self, *, query: str, candidates: list[RetrievedChunk], top_n: int
    ) -> list[RetrievedChunk]:
        if not candidates:
            return []

        import httpx

        try:
            async with httpx.AsyncClient(timeout=self._timeout) as client:
                response = await client.post(
                    f"{self._base_url}/rerank",
                    headers={"Authorization": f"Bearer {self._api_key}"},
                    json={
                        "model": self._model,
                        "query": query,
                        "documents": [c.content for c in candidates],
                        "top_n": min(top_n, len(candidates)),
                    },
                )
                response.raise_for_status()
                results = response.json()["results"]
        except Exception as exc:
            # Degrade to fusion order: a reranker outage must not take
            # retrieval down with it.
            log.warning("reranker unavailable, falling back to fusion order: %s", exc)
            return candidates[:top_n]

        return [
            replace(candidates[item["index"]], rerank_score=float(item["relevance_score"]))
            for item in results
            if 0 <= item["index"] < len(candidates)
        ]


def reranker_from_env() -> Reranker:
    api_key = os.getenv("AGENTOS_RERANK_API_KEY")
    if api_key:
        return CohereReranker(
            api_key=api_key,
            model=os.getenv("AGENTOS_RERANK_MODEL", "rerank-v3.5"),
        )
    return NoopReranker()
