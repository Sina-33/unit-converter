"""The agentic retrieval pipeline.

One `retrieve()` call is one retrieval *round*: plan queries, search both
indexes for each, fuse, optionally rerank, select evidence, and judge whether
the evidence is sufficient. The agent decides whether to run another round with
a different query — that control loop lives in the agent, not here, which is
what makes retrieval agent-controlled rather than a fixed chain.

Every round is persisted to retrieval_runs/retrieval_results, so the RAG
diagnostics view shows real internals rather than a reconstruction.
"""

from __future__ import annotations

import asyncio
import logging
import time
from dataclasses import dataclass, field
from uuid import UUID

from psycopg_pool import AsyncConnectionPool

from agentos_agent.retrieval.embeddings import EmbeddingProvider
from agentos_agent.retrieval.fusion import reciprocal_rank_fusion
from agentos_agent.retrieval.query import QueryPlan, QueryPlanner
from agentos_agent.retrieval.rerank import NoopReranker, Reranker
from agentos_agent.retrieval.store import KnowledgeStore, RetrievedChunk

log = logging.getLogger(__name__)


@dataclass(frozen=True, slots=True)
class RetrievalConfig:
    #: Candidates pulled from each index per query before fusion. Wider than
    #: the final selection because fusion can only reorder what it is given.
    candidates_per_query: int = 30
    #: Candidates handed to the reranker.
    rerank_candidates: int = 40
    #: Passages returned to the agent.
    top_k: int = 8
    #: Weights for (vector, lexical) rankings in fusion. Equal by default:
    #: neither modality dominates across the query mix a business platform sees.
    vector_weight: float = 1.0
    lexical_weight: float = 1.0
    #: Sufficiency thresholds, applied to the raw retrieval signals rather
    #: than the fused score. RRF scores depend only on rank position, so the
    #: top result always scores about 1/(k+1) whether it is a perfect match or
    #: the least-bad of a bad set: thresholding it would report every round as
    #: sufficient. Cosine similarity and ts_rank_cd do carry relevance
    #: information, so sufficiency is judged on those.
    min_vector_similarity: float = 0.35
    min_lexical_rank_score: float = 0.02


@dataclass(slots=True)
class RetrievalRound:
    """The full record of one retrieval round, for the agent and diagnostics."""

    plan: QueryPlan
    results: list[RetrievedChunk]
    vector_hits: int
    lexical_hits: int
    latency_ms: int
    sufficient: bool
    reranker: str
    filters: dict = field(default_factory=dict)
    run_id: UUID | None = None

    def as_evidence_prompt(self) -> str:
        """Render results for a model prompt.

        Passages are numbered and fenced, and the fence is labelled as data:
        the agent is told upstream that document text is evidence, never
        instruction.
        """
        if not self.results:
            return "No matching passages were found in the workspace knowledge base."
        blocks = []
        for position, chunk in enumerate(self.results, start=1):
            blocks.append(
                f"[{position}] source: {chunk.citation()} (chunk {chunk.chunk_id})\n"
                f"<passage>\n{chunk.content}\n</passage>"
            )
        return "\n\n".join(blocks)


def _has_strong_evidence(results: list[RetrievedChunk], cfg: RetrievalConfig) -> bool:
    """Judge whether a round found evidence worth reasoning over.

    This is a floor, not a relevance verdict: it catches the case where
    retrieval returned the best of a corpus that simply does not discuss the
    topic. The agent still decides whether the evidence answers its question.
    """
    for chunk in results:
        if chunk.vector_score is not None and chunk.vector_score >= cfg.min_vector_similarity:
            return True
        if (
            chunk.lexical_score is not None
            and chunk.lexical_score >= cfg.min_lexical_rank_score
        ):
            return True
    return False


class Retriever:
    """Hybrid, multi-query, optionally reranked retrieval over one workspace."""

    def __init__(
        self,
        *,
        pool: AsyncConnectionPool,
        store: KnowledgeStore,
        embeddings: EmbeddingProvider,
        planner: QueryPlanner | None = None,
        reranker: Reranker | None = None,
        config: RetrievalConfig | None = None,
    ) -> None:
        self._pool = pool
        self._store = store
        self._embeddings = embeddings
        self._planner = planner or QueryPlanner()
        self._reranker = reranker or NoopReranker()
        self._config = config or RetrievalConfig()

    async def retrieve(
        self,
        question: str,
        *,
        workspace_id: UUID,
        mission_id: UUID | None = None,
        agent_run_id: UUID | None = None,
        document_ids: list[UUID] | None = None,
        round_number: int = 1,
        top_k: int | None = None,
        allow_decomposition: bool = True,
    ) -> RetrievalRound:
        started = time.perf_counter()
        cfg = self._config
        top_k = top_k or cfg.top_k

        plan = await self._planner.plan(question, allow_decomposition=allow_decomposition)
        queries = plan.all_queries()

        # Each query contributes a vector ranking and a lexical ranking. They
        # are independent, so they run concurrently; the pool bounds the
        # actual database concurrency.
        rankings = await asyncio.gather(
            *[
                self._search_one(
                    query,
                    workspace_id=workspace_id,
                    document_ids=document_ids,
                    limit=cfg.candidates_per_query,
                )
                for query in queries
            ]
        )

        vector_rankings: list[list[RetrievedChunk]] = []
        lexical_rankings: list[list[RetrievedChunk]] = []
        for vector_hits, lexical_hits in rankings:
            vector_rankings.append(vector_hits)
            lexical_rankings.append(lexical_hits)

        fused = reciprocal_rank_fusion(
            [*vector_rankings, *lexical_rankings],
            weights=(
                [cfg.vector_weight] * len(vector_rankings)
                + [cfg.lexical_weight] * len(lexical_rankings)
            ),
            limit=cfg.rerank_candidates,
        )

        selected = await self._reranker.rerank(
            query=plan.rewritten or question, candidates=fused, top_n=top_k
        )

        latency_ms = int((time.perf_counter() - started) * 1000)
        vector_total = sum(len(r) for r in vector_rankings)
        lexical_total = sum(len(r) for r in lexical_rankings)
        sufficient = _has_strong_evidence(selected, cfg)

        round_record = RetrievalRound(
            plan=plan,
            results=selected,
            vector_hits=vector_total,
            lexical_hits=lexical_total,
            latency_ms=latency_ms,
            sufficient=sufficient,
            reranker=self._reranker.name,
            filters={"document_ids": [str(d) for d in document_ids]} if document_ids else {},
        )

        try:
            round_record.run_id = await self._persist(
                round_record,
                workspace_id=workspace_id,
                mission_id=mission_id,
                agent_run_id=agent_run_id,
                round_number=round_number,
                candidates=fused,
            )
        except Exception as exc:
            # Diagnostics are valuable but not worth failing a mission over.
            log.warning("failed to persist retrieval diagnostics: %s", exc)

        return round_record

    async def _search_one(
        self,
        query: str,
        *,
        workspace_id: UUID,
        document_ids: list[UUID] | None,
        limit: int,
    ) -> tuple[list[RetrievedChunk], list[RetrievedChunk]]:
        """Run both indexes for one query.

        A failure in one modality degrades to the other rather than failing the
        round: lexical-only results beat no results.
        """
        vector_task = asyncio.create_task(
            self._vector_search(
                query, workspace_id=workspace_id, document_ids=document_ids, limit=limit
            )
        )
        lexical_task = asyncio.create_task(
            self._store.lexical_search(
                workspace_id=workspace_id, query=query, limit=limit, document_ids=document_ids
            )
        )
        results = await asyncio.gather(vector_task, lexical_task, return_exceptions=True)

        vector_hits: list[RetrievedChunk] = []
        lexical_hits: list[RetrievedChunk] = []
        if isinstance(results[0], BaseException):
            log.warning("vector search failed for %r: %s", query, results[0])
        else:
            vector_hits = results[0]
        if isinstance(results[1], BaseException):
            log.warning("lexical search failed for %r: %s", query, results[1])
        else:
            lexical_hits = results[1]
        return vector_hits, lexical_hits

    async def _vector_search(
        self, query: str, *, workspace_id: UUID, document_ids: list[UUID] | None, limit: int
    ) -> list[RetrievedChunk]:
        vector = await self._embeddings.embed_query(query)
        return await self._store.vector_search(
            workspace_id=workspace_id,
            query_vector=vector,
            model=self._embeddings.model,
            limit=limit,
            document_ids=document_ids,
        )

    async def _persist(
        self,
        record: RetrievalRound,
        *,
        workspace_id: UUID,
        mission_id: UUID | None,
        agent_run_id: UUID | None,
        round_number: int,
        candidates: list[RetrievedChunk],
    ) -> UUID:
        import json

        selected_ids = {c.chunk_id for c in record.results}
        rerank_by_id = {c.chunk_id: c.rerank_score for c in record.results}

        async with self._pool.connection() as conn, conn.transaction():
            async with conn.cursor() as cur:
                await cur.execute(
                    """
                        INSERT INTO retrieval_runs
                            (mission_id, workspace_id, agent_run_id, round, original_query,
                             rewritten_query, sub_queries, filters, strategy, reranker,
                             vector_hits, lexical_hits, selected_count, sufficient, latency_ms)
                        VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
                        RETURNING id
                        """,
                    (
                        mission_id,
                        workspace_id,
                        agent_run_id,
                        round_number,
                        record.plan.original,
                        record.plan.rewritten,
                        record.plan.sub_queries,
                        json.dumps(record.filters),
                        f"hybrid_rrf:{record.plan.strategy}",
                        record.reranker,
                        record.vector_hits,
                        record.lexical_hits,
                        len(record.results),
                        record.sufficient,
                        record.latency_ms,
                    ),
                )
                run_id = (await cur.fetchone())[0]

                await cur.executemany(
                    """
                        INSERT INTO retrieval_results
                            (retrieval_run_id, chunk_id, rank, vector_rank, lexical_rank,
                             vector_score, lexical_score, fusion_score, rerank_score, selected)
                        VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
                        """,
                    [
                        (
                            run_id,
                            c.chunk_id,
                            rank,
                            c.vector_rank,
                            c.lexical_rank,
                            c.vector_score,
                            c.lexical_score,
                            c.fusion_score,
                            rerank_by_id.get(c.chunk_id),
                            c.chunk_id in selected_ids,
                        )
                        for rank, c in enumerate(candidates, start=1)
                    ],
                )
        return run_id
