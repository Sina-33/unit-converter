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
        self.secret = ""
        #: Missions in flight, so cancellation can reach a running task.
        self.tasks: dict[str, asyncio.Task] = {}


def create_app(deps: RuntimeDeps | None = None) -> FastAPI:
    state = deps or RuntimeDeps()

    @asynccontextmanager
    async def lifespan(app: FastAPI):
        if deps is None:
            await _bootstrap(state)
        yield
        # Cancel anything still running so shutdown does not strand tasks.
        for task in list(state.tasks.values()):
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

    return app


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

    state.secret = os.environ["AGENTOS_AGENT_SHARED_KEY"]
    if len(state.secret) < 32:
        raise RuntimeError("AGENTOS_AGENT_SHARED_KEY must be at least 32 bytes")

    database_url = os.environ["AGENTOS_DATABASE_URL"]
    state.pool = AsyncConnectionPool(database_url, min_size=2, max_size=10, open=False)
    await state.pool.open(wait=True)

    state.checkpointer = await create_checkpointer(database_url)
    state.embeddings = provider_from_env()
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
