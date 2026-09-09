"""The agent runtime's internal HTTP API.

Only the Go control plane calls this. It is not exposed publicly, and every
request must carry a valid service signature. The endpoints are deliberately
thin: the control plane owns mission lifecycle and persistence, and this
service owns execution.

Missions run as background tasks rather than inside the request. A mission takes
minutes; holding an HTTP connection open for it would tie the control plane's
liveness to the agent's, and any proxy in between would time it out. The caller
gets an immediate acknowledgement and follows progress through the event stream.
"""

from __future__ import annotations

import asyncio
import logging
import os
import uuid
from contextlib import asynccontextmanager
from dataclasses import dataclass
from typing import Any

from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import JSONResponse

from agentos_agent.context import MissionContext
from agentos_agent.events import EventEmitter
from agentos_agent.executor import MissionExecutor
from agentos_agent.service.auth import SignatureError, verify

log = logging.getLogger(__name__)

CONTRACT_VERSION = 1


def _error(status: int, code: str, message: str, *, retryable: bool = False) -> JSONResponse:
    return JSONResponse(
        status_code=status,
        content={
            "contract_version": CONTRACT_VERSION,
            "error": {"code": code, "message": message, "retryable": retryable},
        },
    )


class RuntimeDeps:
    """Process-wide dependencies, built once at startup."""

    def __init__(self) -> None:
        self.pool = None
        self.redis = None
        self.checkpointer = None
        self.embeddings = None
        self.model = None
        self.storage = None
        self.search_provider = None
        self.secret = ""
        #: Missions in flight, so cancellation can reach a running task.
        self.tasks: dict[str, asyncio.Task] = {}
        #: Document ingestions in flight. Tracked separately from missions so a
        #: mission cancellation cannot abort an unrelated indexing job.
        self.ingestions: dict[str, asyncio.Task] = {}


def create_app(deps: RuntimeDeps | None = None) -> FastAPI:
    state = deps or RuntimeDeps()

    @asynccontextmanager
    async def lifespan(app: FastAPI):
        if deps is None:
            await _bootstrap(state)
        yield
        # Cancel anything still running so shutdown does not strand tasks.
        for task in [*state.tasks.values(), *state.ingestions.values()]:
            task.cancel()
        if state.pool is not None and deps is None:
            await state.pool.close()

    app = FastAPI(title="AgentOS Agent Runtime", lifespan=lifespan)

    async def authenticate(request: Request) -> bytes:
        body = await request.body()
        try:
            verify(
                secret=state.secret,
                signature=request.headers.get("X-AgentOS-Signature", ""),
                timestamp=request.headers.get("X-AgentOS-Timestamp", ""),
                request_id=request.headers.get("X-AgentOS-Request-ID", ""),
                body=body,
            )
        except SignatureError as exc:
            # Deliberately uninformative: a caller that cannot sign does not
            # get help diagnosing why.
            log.warning("rejected unauthenticated internal request: %s", exc)
            raise HTTPException(status_code=401, detail="unauthorized") from exc
        return body

    @app.get("/healthz")
    async def healthz() -> dict[str, str]:
        return {"status": "ok"}

    @app.get("/readyz")
    async def readyz() -> Any:
        if state.pool is None:
            return _error(503, "not_ready", "The runtime is still starting.", retryable=True)
        try:
            async with state.pool.connection() as conn:
                await conn.execute("SELECT 1")
        except Exception:
            return _error(503, "database_unavailable", "Database unreachable.", retryable=True)
        return {"status": "ok", "contract_version": CONTRACT_VERSION}

    @app.post("/internal/v1/missions/run")
    async def run_mission(request: Request) -> Any:
        body = await authenticate(request)
        try:
            payload = _parse(body)
        except ValueError as exc:
            return _error(400, "invalid_request", str(exc))

        try:
            context = _context_from_payload(payload)
        except (KeyError, ValueError) as exc:
            return _error(400, "invalid_request", f"Malformed mission request: {exc}")

        objective = payload.get("objective", "")
        if not objective:
            return _error(400, "invalid_request", "An objective is required.")

        key = str(context.mission_id)
        if key in state.tasks and not state.tasks[key].done():
            # Idempotent: a control-plane retry must not start a second run of
            # the same mission against the same thread.
            return {"contract_version": CONTRACT_VERSION, "status": "running", "accepted": False}

        state.tasks[key] = asyncio.create_task(
            _execute(state, context, objective=objective)
        )
        return {"contract_version": CONTRACT_VERSION, "status": "running", "accepted": True}

    @app.post("/internal/v1/missions/{mission_id}/resume")
    async def resume_mission(mission_id: str, request: Request) -> Any:
        body = await authenticate(request)
        try:
            payload = _parse(body)
            context = _context_from_payload(payload)
        except (ValueError, KeyError) as exc:
            return _error(400, "invalid_request", f"Malformed resume request: {exc}")

        decision = payload.get("decision")
        if decision not in ("approve", "reject", "edit"):
            return _error(400, "invalid_request", "Unknown approval decision.")
        if decision == "edit" and not isinstance(payload.get("edited_args"), dict):
            return _error(400, "invalid_request", "An edit decision requires edited_args.")

        state.tasks[str(context.mission_id)] = asyncio.create_task(
            _execute(
                state,
                context,
                resume=(decision, payload.get("message"), payload.get("edited_args")),
            )
        )
        return {"contract_version": CONTRACT_VERSION, "status": "running", "accepted": True}

    @app.post("/internal/v1/missions/{mission_id}/cancel")
    async def cancel_mission(mission_id: str, request: Request) -> Any:
        await authenticate(request)
        task = state.tasks.get(mission_id)
        if task is None or task.done():
            # Cancelling a mission that is not running is not an error: the
            # control plane is the authority on status, and this is idempotent.
            return {"contract_version": CONTRACT_VERSION, "status": "not_running"}
        task.cancel()
        return {"contract_version": CONTRACT_VERSION, "status": "cancelling"}

    @app.post("/internal/v1/documents/ingest")
    async def ingest_document(request: Request) -> Any:
        """Parse, chunk, embed and index one uploaded document version.

        Ingestion runs as a background task for the same reason a mission does:
        a large scanned PDF can take minutes through OCR, and the control plane
        must not hold a connection open for it. Progress is written to the
        document version row, which is what the knowledge base UI reads.
        """
        body = await authenticate(request)
        try:
            payload = _parse(body)
        except ValueError as exc:
            return _error(400, "invalid_request", str(exc))

        try:
            job = IngestionJob.from_payload(payload)
        except (KeyError, ValueError) as exc:
            return _error(400, "invalid_request", f"Malformed ingestion request: {exc}")

        if state.pool is None or state.embeddings is None:
            return _error(503, "not_ready", "The runtime is still starting.", retryable=True)

        key = str(job.document_version_id)
        existing = state.ingestions.get(key)
        if existing is not None and not existing.done():
            # Idempotent: a control-plane retry must not index the same bytes
            # twice and double the embedding bill.
            return {"contract_version": CONTRACT_VERSION, "status": "indexing", "accepted": False}

        state.ingestions[key] = asyncio.create_task(_ingest(state, job))
        return {"contract_version": CONTRACT_VERSION, "status": "indexing", "accepted": True}

    @app.post("/internal/v1/tools")
    async def list_tools(request: Request) -> Any:
        """Report the tools and specialists registered for a workspace.

        The control plane renders this directly, so the product's tool
        inventory is what the runtime would actually give an agent — including
        MCP tools discovered from that workspace's configured servers.
        """
        body = await authenticate(request)
        try:
            payload = _parse(body)
            workspace_id = uuid.UUID(payload["workspace_id"])
        except (ValueError, KeyError) as exc:
            return _error(400, "invalid_request", f"Malformed tool request: {exc}")

        if state.pool is None:
            return _error(503, "not_ready", "The runtime is still starting.", retryable=True)

        from agentos_agent.agents.supervisor import (
            ANALYSIS_TOOLS,
            KNOWLEDGE_TOOLS,
            REPORT_TOOLS,
            RESEARCH_TOOLS,
            VERIFICATION_TOOLS,
        )
        from agentos_agent.runtime import MissionRuntime

        runtime = MissionRuntime(
            pool=state.pool,
            embeddings=state.embeddings,
            model=state.model,
            checkpointer=state.checkpointer,
            search_provider=state.search_provider,
            storage=state.storage,
        )
        # A probe context: real workspace scope, no mission. It is used only to
        # resolve which MCP servers this workspace has configured.
        probe = MissionContext(
            mission_id=uuid.UUID(int=0),
            organization_id=uuid.UUID(int=0),
            workspace_id=workspace_id,
            thread_id="tool-inventory",
        )
        registry = await runtime.build_registry(probe)

        specialists = {
            "knowledge-agent": KNOWLEDGE_TOOLS,
            "research-agent": RESEARCH_TOOLS,
            "analysis-agent": ANALYSIS_TOOLS,
            "verification-agent": VERIFICATION_TOOLS,
            "report-agent": REPORT_TOOLS,
        }
        available = set(registry.names())
        return {
            "contract_version": CONTRACT_VERSION,
            "tools": [
                {
                    "name": spec.name,
                    "description": spec.description,
                    "source": spec.source,
                    "permission": spec.permission or "",
                    "timeout_seconds": spec.timeout_seconds,
                    "network": spec.network,
                    "tags": list(spec.tags),
                }
                for spec in sorted(registry.specs(), key=lambda s: s.name)
            ],
            "agents": [
                {"name": name, "description": "", "tools": [t for t in tools if t in available]}
                for name, tools in specialists.items()
            ],
            "models": _model_names(),
            "embedding_model": getattr(state.embeddings, "model", ""),
            "reranker": os.getenv("AGENTOS_RERANKER", ""),
            "search_provider": getattr(state.search_provider, "name", ""),
        }

    @app.post("/internal/v1/mcp/probe")
    async def probe_mcp(request: Request) -> Any:
        """Connect to one configured MCP server and enumerate its tools."""
        body = await authenticate(request)
        try:
            payload = _parse(body)
            workspace_id = uuid.UUID(payload["workspace_id"])
            server_id = uuid.UUID(payload["server_id"])
        except (ValueError, KeyError) as exc:
            return _error(400, "invalid_request", f"Malformed probe request: {exc}")

        if state.pool is None:
            return _error(503, "not_ready", "The runtime is still starting.", retryable=True)

        from agentos_agent.tools.mcp import probe_server

        status, detail, tools = await probe_server(state.pool, workspace_id, server_id)
        return {
            "contract_version": CONTRACT_VERSION,
            "status": status,
            "detail": detail,
            "tools": tools,
        }

    @app.post("/internal/v1/status")
    async def runtime_status(request: Request) -> Any:
        """Self-report for the control plane's diagnostics surface."""
        await authenticate(request)
        checks: dict[str, str] = {}

        if state.pool is None:
            checks["database"] = "unavailable"
        else:
            try:
                async with state.pool.connection() as conn:
                    await conn.execute("SELECT 1")
                checks["database"] = "ok"
            except Exception:  # noqa: BLE001
                checks["database"] = "unavailable"

        checks["checkpointer"] = "ok" if state.checkpointer is not None else "disabled"
        checks["model"] = "ok" if state.model is not None else "unavailable"
        checks["embeddings"] = "ok" if state.embeddings is not None else "unavailable"
        checks["search_provider"] = "ok" if state.search_provider is not None else "disabled"
        if state.storage is None:
            checks["object_storage"] = "disabled"
        else:
            checks["object_storage"] = "ok" if await state.storage.healthy() else "unavailable"

        overall = "ok" if all(v in ("ok", "disabled") for v in checks.values()) else "degraded"
        return {
            "contract_version": CONTRACT_VERSION,
            "status": overall,
            "checks": checks,
            "version": _package_version("agentos-agent"),
            "deepagents_version": _package_version("deepagents"),
            "langgraph_version": _package_version("langgraph"),
            "active_missions": sum(1 for t in state.tasks.values() if not t.done()),
        }

    return app


@dataclass(frozen=True, slots=True)
class IngestionJob:
    """One document version to index."""

    document_version_id: uuid.UUID
    organization_id: uuid.UUID
    workspace_id: uuid.UUID
    filename: str
    mime_type: str
    content_hash: str
    source_url: str

    @classmethod
    def from_payload(cls, payload: dict[str, Any]) -> "IngestionJob":
        source_url = payload.get("source_url") or ""
        if not source_url.startswith(("http://", "https://")):
            raise ValueError("source_url must be an http(s) URL")
        return cls(
            document_version_id=uuid.UUID(payload["document_version_id"]),
            organization_id=uuid.UUID(payload["organization_id"]),
            workspace_id=uuid.UUID(payload["workspace_id"]),
            filename=str(payload["filename"])[:300],
            mime_type=str(payload.get("mime_type") or ""),
            content_hash=str(payload.get("content_hash") or ""),
            source_url=source_url,
        )


async def _ingest(state: RuntimeDeps, job: IngestionJob) -> None:
    """Fetch, verify and index one document version."""
    from agentos_agent.ingestion.pipeline import IngestionPipeline
    from agentos_agent.retrieval.store import KnowledgeStore, content_hash
    from agentos_agent.storage import StorageError, fetch_source

    store = KnowledgeStore(state.pool)
    try:
        data = await fetch_source(job.source_url)
    except StorageError as exc:
        log.warning("ingestion: could not fetch %s: %s", job.filename, exc)
        await store.mark_failed(
            job.document_version_id,
            "The stored file could not be retrieved for indexing. Try re-indexing it.",
        )
        state.ingestions.pop(str(job.document_version_id), None)
        return

    # The hash the control plane recorded is checked before any expensive work.
    # A mismatch means storage and the database disagree, which is never
    # something to index.
    if job.content_hash and content_hash(data).hex() != job.content_hash.lower():
        await store.mark_failed(
            job.document_version_id, "Stored file does not match its recorded checksum."
        )
        state.ingestions.pop(str(job.document_version_id), None)
        return

    pipeline = IngestionPipeline(pool=state.pool, store=store, embeddings=state.embeddings)
    try:
        result = await pipeline.ingest(
            document_version_id=job.document_version_id,
            data=data,
            filename=job.filename,
            mime_type=job.mime_type,
        )
        log.info(
            "ingestion complete: %s status=%s chunks=%d ocr=%s",
            job.filename,
            result.status,
            result.chunk_count,
            result.ocr_applied,
        )
    except asyncio.CancelledError:
        await store.mark_failed(job.document_version_id, "Indexing was interrupted.")
        raise
    except Exception:
        log.exception("ingestion failed for %s", job.filename)
        await store.mark_failed(
            job.document_version_id,
            "Indexing failed because of an internal error. Try re-indexing this document.",
        )
    finally:
        state.ingestions.pop(str(job.document_version_id), None)


def _model_names() -> dict[str, str]:
    """Report the configured model per role, without exposing credentials."""
    default = os.getenv("AGENTOS_LLM_MODEL", "")
    return {
        role: os.getenv(f"AGENTOS_LLM_MODEL_{role.upper()}", default)
        for role in ("supervisor", "subagent", "verification", "planner")
    }


def _package_version(name: str) -> str:
    from importlib.metadata import PackageNotFoundError, version

    try:
        return version(name)
    except PackageNotFoundError:
        return ""


def _parse(body: bytes) -> dict[str, Any]:
    import json

    try:
        payload = json.loads(body or b"{}")
    except json.JSONDecodeError as exc:
        raise ValueError("body is not valid JSON") from exc
    if not isinstance(payload, dict):
        raise ValueError("body must be a JSON object")
    version = payload.get("contract_version")
    if version != CONTRACT_VERSION:
        # Refuse rather than guess: a version we do not implement may mean
        # something different by the same field names.
        raise ValueError(
            f"unsupported contract_version {version!r}; this runtime implements {CONTRACT_VERSION}"
        )
    return payload


def _context_from_payload(payload: dict[str, Any]) -> MissionContext:
    policy = payload.get("policy") or {}
    return MissionContext(
        mission_id=uuid.UUID(payload["mission_id"]),
        organization_id=uuid.UUID(payload["organization_id"]),
        workspace_id=uuid.UUID(payload["workspace_id"]),
        thread_id=payload["thread_id"],
        document_ids=tuple(uuid.UUID(d) for d in policy.get("document_ids") or ()),
        allow_external_research=bool(policy.get("allow_external_research", False)),
        require_approval_for_external=bool(policy.get("require_approval_for_external", True)),
        max_retrieval_rounds=int(policy.get("max_retrieval_rounds", 6)),
        granted_tools=frozenset(policy.get("granted_tools") or ()),
    )


async def _execute(
    state: RuntimeDeps,
    context: MissionContext,
    *,
    objective: str = "",
    resume: tuple[str, str | None, dict | None] | None = None,
) -> None:
    """Background mission execution."""
    from agentos_agent.runtime import MissionRuntime

    emitter = EventEmitter(
        pool=state.pool, workspace_id=context.workspace_id, redis=state.redis
    )
    runtime = MissionRuntime(
        pool=state.pool,
        embeddings=state.embeddings,
        model=state.model,
        checkpointer=state.checkpointer,
        search_provider=state.search_provider,
        storage=state.storage,
    )
    executor = MissionExecutor(runtime=runtime, emitter=emitter)

    try:
        if resume is not None:
            decision, message, edited_args = resume
            await executor.resume(
                context=context, decision=decision, message=message, edited_args=edited_args
            )
        else:
            await executor.run(objective=objective, context=context)
    except asyncio.CancelledError:
        # Cancellation is a user action with a distinct outcome: record it so
        # the mission is never mistaken for completed or failed.
        await emitter.emit(context.mission_id, "mission.cancelled", {})
        raise
    finally:
        state.tasks.pop(str(context.mission_id), None)


async def _bootstrap(state: RuntimeDeps) -> None:
    """Build real dependencies from the environment."""
    from psycopg_pool import AsyncConnectionPool

    from agentos_agent.llm import chat_model_from_env
    from agentos_agent.retrieval.embeddings import provider_from_env
    from agentos_agent.runtime import create_checkpointer
    from agentos_agent.storage import ObjectStorage, StorageConfig
    from agentos_agent.tools.research import provider_from_env as search_provider_from_env

    state.secret = os.environ["AGENTOS_AGENT_SHARED_KEY"]
    if len(state.secret) < 32:
        raise RuntimeError("AGENTOS_AGENT_SHARED_KEY must be at least 32 bytes")

    database_url = os.environ["AGENTOS_DATABASE_URL"]
    state.pool = AsyncConnectionPool(database_url, min_size=2, max_size=10, open=False)
    await state.pool.open(wait=True)

    state.checkpointer = await create_checkpointer(database_url)
    state.embeddings = provider_from_env()
    state.search_provider = search_provider_from_env()

    storage_config = StorageConfig.from_env()
    if storage_config is None:
        # Not fatal: missions still run and reports are still written to the
        # database. What is lost is the downloadable files, and the diagnostics
        # surface reports object storage as disabled rather than pretending.
        log.warning("object storage is not configured; generated files will not be produced")
    else:
        state.storage = ObjectStorage(storage_config)
    state.model = chat_model_from_env("supervisor")
    if state.model is None:
        # Fail at startup rather than accepting missions it cannot run: a
        # runtime with no model would take work and fail every mission.
        raise RuntimeError(
            "No model provider configured. Set AGENTOS_LLM_API_KEY (or OPENAI_API_KEY) "
            "and optionally AGENTOS_LLM_BASE_URL for an OpenAI-compatible endpoint."
        )

    redis_url = os.getenv("AGENTOS_REDIS_URL")
    if redis_url:
        try:
            import redis.asyncio as aioredis

            state.redis = aioredis.from_url(redis_url)
            await state.redis.ping()
        except Exception as exc:
            # Realtime fan-out is an optimisation; events stay durable in
            # PostgreSQL, so a missing Redis must not block startup.
            log.warning("Redis unavailable, realtime fan-out disabled: %s", exc)
            state.redis = None
