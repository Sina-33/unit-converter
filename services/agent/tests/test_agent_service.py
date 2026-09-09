"""Agent runtime HTTP service tests, including the contract boundary."""

from __future__ import annotations

import json
import time
import uuid

import pytest
from fastapi.testclient import TestClient
from langgraph.checkpoint.memory import InMemorySaver

from agentos_agent.service.app import RuntimeDeps, create_app
from agentos_agent.service.auth import sign
from tests.scripted_model import ScriptedChatModel

SECRET = "0123456789abcdef0123456789abcdef"


@pytest.fixture
def deps(pool, embeddings):
    state = RuntimeDeps()
    state.pool = pool
    state.embeddings = embeddings
    state.model = ScriptedChatModel(steps=[], fallback="Done.")
    state.checkpointer = InMemorySaver()
    state.secret = SECRET
    return state


@pytest.fixture
def client(deps):
    with TestClient(create_app(deps)) as test_client:
        yield test_client


def signed(client, path: str, payload: dict, *, secret: str = SECRET) -> object:
    body = json.dumps(payload).encode()
    timestamp = str(time.time())
    request_id = f"req-{uuid.uuid4().hex[:8]}"
    return client.post(
        path,
        content=body,
        headers={
            "Content-Type": "application/json",
            "X-AgentOS-Timestamp": timestamp,
            "X-AgentOS-Request-ID": request_id,
            "X-AgentOS-Signature": sign(
                secret=secret, timestamp=timestamp, request_id=request_id, body=body
            ),
        },
    )


def run_payload(tenant, **overrides) -> dict:
    payload = {
        "contract_version": 1,
        "mission_id": str(uuid.uuid4()),
        "organization_id": str(tenant["organization_id"]),
        "workspace_id": str(tenant["workspace_id"]),
        "thread_id": f"thread-{uuid.uuid4()}",
        "objective": "Summarise our SLA.",
        "policy": {"allow_external_research": False, "require_approval_for_external": True},
    }
    payload.update(overrides)
    return payload


def test_health_needs_no_signature(client):
    assert client.get("/healthz").status_code == 200


def test_readiness_reports_database_state(client):
    response = client.get("/readyz")
    assert response.status_code == 200
    assert response.json()["contract_version"] == 1


def test_unsigned_request_is_rejected(client, tenant):
    response = client.post("/internal/v1/missions/run", json=run_payload(tenant))
    assert response.status_code == 401


def test_request_signed_with_the_wrong_key_is_rejected(client, tenant):
    response = signed(client, "/internal/v1/missions/run", run_payload(tenant), secret="f" * 32)
    assert response.status_code == 401


def test_tampered_body_is_rejected(client, tenant):
    """Signing one payload and sending another must fail — this is what stops
    a middlebox or attacker from rewriting workspace_id in flight."""
    payload = run_payload(tenant)
    body = json.dumps(payload).encode()
    timestamp = str(time.time())
    request_id = "req-1"
    signature = sign(secret=SECRET, timestamp=timestamp, request_id=request_id, body=body)

    payload["workspace_id"] = str(uuid.uuid4())
    response = client.post(
        "/internal/v1/missions/run",
        content=json.dumps(payload).encode(),
        headers={
            "X-AgentOS-Timestamp": timestamp,
            "X-AgentOS-Request-ID": request_id,
            "X-AgentOS-Signature": signature,
        },
    )
    assert response.status_code == 401


def test_unsupported_contract_version_is_refused(client, tenant):
    """A version we do not implement must be refused, not interpreted."""
    response = signed(
        client, "/internal/v1/missions/run", run_payload(tenant, contract_version=99)
    )
    assert response.status_code == 400
    body = response.json()
    assert body["error"]["code"] == "invalid_request"
    assert "contract_version" in body["error"]["message"]


def test_missing_contract_version_is_refused(client, tenant):
    payload = run_payload(tenant)
    del payload["contract_version"]
    response = signed(client, "/internal/v1/missions/run", payload)
    assert response.status_code == 400


def test_malformed_uuid_is_refused_not_crashed(client, tenant):
    response = signed(
        client, "/internal/v1/missions/run", run_payload(tenant, workspace_id="not-a-uuid")
    )
    assert response.status_code == 400
    assert response.json()["error"]["code"] == "invalid_request"


def test_empty_objective_is_refused(client, tenant):
    response = signed(client, "/internal/v1/missions/run", run_payload(tenant, objective=""))
    assert response.status_code == 400


def test_error_responses_match_the_contract(client, tenant):
    """Every error must be shaped as the contract promises, so the Go side can
    decode one type rather than guessing."""
    response = signed(client, "/internal/v1/missions/run", run_payload(tenant, objective=""))
    body = response.json()
    assert body["contract_version"] == 1
    assert set(body["error"]) >= {"code", "message"}
    assert isinstance(body["error"]["message"], str)


def test_accepted_run_returns_immediately(client, tenant):
    """A mission takes minutes; the call must not block on it."""
    response = signed(client, "/internal/v1/missions/run", run_payload(tenant))
    assert response.status_code == 200
    body = response.json()
    assert body["accepted"] is True
    assert body["status"] == "running"


def test_resume_requires_a_known_decision(client, tenant):
    payload = run_payload(tenant)
    payload["interrupt_id"] = "int-1"
    payload["decision"] = "maybe"
    response = signed(
        client, f"/internal/v1/missions/{payload['mission_id']}/resume", payload
    )
    assert response.status_code == 400


def test_edit_decision_requires_arguments(client, tenant):
    payload = run_payload(tenant)
    payload["interrupt_id"] = "int-1"
    payload["decision"] = "edit"
    response = signed(
        client, f"/internal/v1/missions/{payload['mission_id']}/resume", payload
    )
    assert response.status_code == 400
    assert "edited_args" in response.json()["error"]["message"]


def test_cancelling_an_unknown_mission_is_idempotent(client):
    """The control plane owns status; cancelling something not running here is
    a no-op, not an error."""
    response = signed(
        client, f"/internal/v1/missions/{uuid.uuid4()}/cancel", {"contract_version": 1}
    )
    assert response.status_code == 200
    assert response.json()["status"] == "not_running"
