"""Embedding providers.

The vector store records the model that produced every embedding, so switching
providers is a re-index rather than a corruption: vectors from two models are
never compared, because retrieval filters on the model column.
"""

from __future__ import annotations

import asyncio
import hashlib
import logging
import math
import os
from abc import ABC, abstractmethod
from dataclasses import dataclass

log = logging.getLogger(__name__)

#: The schema declares vector(1536), so every provider must produce this width.
#: Changing it is a migration, not a config change.
EMBEDDING_DIMENSIONS = 1536


class EmbeddingError(Exception):
    """Raised when embeddings cannot be produced."""


@dataclass(frozen=True, slots=True)
class EmbeddingResult:
    vectors: list[list[float]]
    model: str
    #: Tokens billed, when the provider reports them. Used for usage accounting.
    total_tokens: int | None = None


class EmbeddingProvider(ABC):
    model: str
    dimensions: int = EMBEDDING_DIMENSIONS

    @abstractmethod
    async def embed(self, texts: list[str]) -> EmbeddingResult:
        """Embed documents for indexing."""

    async def embed_query(self, text: str) -> list[float]:
        """Embed a search query.

        Separate from embed() because asymmetric models prefix queries
        differently from documents; the default treats them identically.
        """
        result = await self.embed([text])
        return result.vectors[0]


class OpenAICompatibleEmbeddings(EmbeddingProvider):
    """Any provider exposing POST /v1/embeddings (OpenAI, Azure, vLLM, Ollama).

    Batching, bounded retries with backoff on transient failures, and a hard
    request timeout are handled here so callers never need to.
    """

    def __init__(
        self,
        *,
        api_key: str,
        base_url: str = "https://api.openai.com/v1",
        model: str = "text-embedding-3-small",
        dimensions: int = EMBEDDING_DIMENSIONS,
        batch_size: int = 96,
        timeout: float = 60.0,
        max_retries: int = 3,
    ) -> None:
        if not api_key:
            raise EmbeddingError("An API key is required for the embedding provider.")
        self._api_key = api_key
        self._base_url = base_url.rstrip("/")
        self.model = model
        self.dimensions = dimensions
        self._batch_size = batch_size
        self._timeout = timeout
        self._max_retries = max_retries

    async def embed(self, texts: list[str]) -> EmbeddingResult:
        if not texts:
            return EmbeddingResult(vectors=[], model=self.model, total_tokens=0)

        import httpx

        vectors: list[list[float]] = []
        total_tokens = 0
        async with httpx.AsyncClient(timeout=self._timeout) as client:
            for start in range(0, len(texts), self._batch_size):
                batch = texts[start : start + self._batch_size]
                payload: dict[str, object] = {"model": self.model, "input": batch}
                # Only send `dimensions` when the model supports truncation;
                # sending it to a provider that ignores it is harmless, but
                # sending it to one that rejects it fails the whole batch.
                if self.dimensions != EMBEDDING_DIMENSIONS:
                    payload["dimensions"] = self.dimensions

                data = await self._post_with_retry(client, payload)
                # Providers do not guarantee input order in the response.
                items = sorted(data["data"], key=lambda d: d["index"])
                for item in items:
                    vector = item["embedding"]
                    if len(vector) != self.dimensions:
                        raise EmbeddingError(
                            f"Provider returned {len(vector)}-dimensional vectors, "
                            f"expected {self.dimensions}."
                        )
                    vectors.append(vector)
                usage = data.get("usage") or {}
                total_tokens += int(usage.get("total_tokens") or 0)

        return EmbeddingResult(vectors=vectors, model=self.model, total_tokens=total_tokens or None)

    async def _post_with_retry(self, client, payload: dict[str, object]) -> dict:
        import httpx

        delay = 1.0
        last_error: Exception | None = None
        for attempt in range(self._max_retries):
            try:
                response = await client.post(
                    f"{self._base_url}/embeddings",
                    json=payload,
                    headers={"Authorization": f"Bearer {self._api_key}"},
                )
                # 4xx other than rate limiting is a request bug: retrying it
                # just burns quota and delays the error.
                if response.status_code == 429 or response.status_code >= 500:
                    raise httpx.HTTPStatusError(
                        f"embedding provider returned {response.status_code}",
                        request=response.request,
                        response=response,
                    )
                response.raise_for_status()
                return response.json()
            except (httpx.HTTPStatusError, httpx.TransportError) as exc:
                last_error = exc
                status = getattr(getattr(exc, "response", None), "status_code", None)
                if status is not None and status < 500 and status != 429:
                    raise EmbeddingError(f"Embedding request rejected: {status}") from exc
                if attempt == self._max_retries - 1:
                    break
                log.warning("embedding request failed (attempt %d), retrying", attempt + 1)
                await asyncio.sleep(delay)
                delay *= 2
        raise EmbeddingError("The embedding provider is unavailable.") from last_error


class HashingEmbeddings(EmbeddingProvider):
    """Deterministic local embeddings for tests and offline development.

    This is a hashed bag-of-words projection, NOT a semantic model. It gives
    exact lexical overlap a real cosine signal, which is enough to exercise the
    indexing and fusion code paths end to end without network access, but it
    has no understanding of synonyms or paraphrase. It is never selected when a
    real provider is configured, and the model name records its use so a
    hash-embedded index is never mistaken for a semantic one.
    """

    def __init__(self, *, dimensions: int = EMBEDDING_DIMENSIONS) -> None:
        self.model = f"hashing-dev-{dimensions}"
        self.dimensions = dimensions

    async def embed(self, texts: list[str]) -> EmbeddingResult:
        return EmbeddingResult(
            vectors=[self._vector(t) for t in texts], model=self.model, total_tokens=None
        )

    def _vector(self, text: str) -> list[float]:
        vector = [0.0] * self.dimensions
        tokens = text.lower().split()
        for token in tokens:
            digest = hashlib.blake2b(token.encode("utf-8"), digest_size=8).digest()
            index = int.from_bytes(digest[:4], "big") % self.dimensions
            # Signed contribution so unrelated tokens do not all add up.
            sign = 1.0 if digest[4] & 1 else -1.0
            vector[index] += sign
        norm = math.sqrt(sum(v * v for v in vector))
        if norm == 0.0:
            # pgvector cannot compute cosine distance against a zero vector.
            vector[0] = 1.0
            return vector
        return [v / norm for v in vector]


def provider_from_env() -> EmbeddingProvider:
    """Build the configured provider, falling back to local hashing embeddings.

    The fallback keeps a fresh checkout runnable without credentials, and logs
    loudly because retrieval quality under it is not representative.
    """
    api_key = os.getenv("AGENTOS_EMBEDDING_API_KEY") or os.getenv("OPENAI_API_KEY")
    if api_key:
        return OpenAICompatibleEmbeddings(
            api_key=api_key,
            base_url=os.getenv("AGENTOS_EMBEDDING_BASE_URL", "https://api.openai.com/v1"),
            model=os.getenv("AGENTOS_EMBEDDING_MODEL", "text-embedding-3-small"),
        )
    log.warning(
        "No embedding API key configured; using local hashing embeddings. "
        "Retrieval quality will be lexical only and is not production representative."
    )
    return HashingEmbeddings()
