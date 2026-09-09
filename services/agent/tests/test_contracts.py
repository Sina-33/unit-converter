"""Contract tests.

Both services validate against the same JSON Schema files in packages/contracts.
These tests assert the Python side produces and accepts exactly what the schemas
declare, so a change here that would break the Go side fails in CI instead of in
production. The Go suite runs the mirror of these tests against the same files.
"""

from __future__ import annotations

import json
import pathlib
import uuid
from datetime import UTC, datetime

import pytest
from jsonschema import Draft202012Validator

from agentos_agent.events import CONTRACT_VERSION, AgentEvent
from agentos_agent.service.app import _context_from_payload, _parse

CONTRACTS = pathlib.Path(__file__).resolve().parents[3] / "packages" / "contracts"


def schema(name: str) -> dict:
    return json.loads((CONTRACTS / "schemas" / f"{name}.json").read_text())


def validator(name: str) -> Draft202012Validator:
    return Draft202012Validator(schema(name))


def test_declared_version_matches_the_implementation():
    declared = json.loads((CONTRACTS / "version.json").read_text())["version"]
    assert declared == CONTRACT_VERSION


def test_every_schema_is_valid_json_schema():
    for path in sorted((CONTRACTS / "schemas").glob("*.json")):
        Draft202012Validator.check_schema(json.loads(path.read_text()))


def test_emitted_events_satisfy_the_event_schema():
    """Whatever the runtime emits must validate, or the Go decoder will break
    on data that is already durable in the database."""
    check = validator("agent_event")
    for event_type in schema("agent_event")["properties"]["type"]["enum"]:
        event = AgentEvent(
            mission_id=uuid.uuid4(),
            type=event_type,
            seq=1,
            payload={"detail": "x"},
            created_at=datetime.now(UTC),
        )
        check.validate(event.to_contract())


def test_event_without_an_agent_run_is_valid():
    event = AgentEvent(mission_id=uuid.uuid4(), type="mission.started", seq=1)
    validator("agent_event").validate(event.to_contract())


def test_unknown_event_type_is_rejected_by_the_schema():
    """The enum is the guard against a typo shipping as a silent no-op."""
    event = AgentEvent(mission_id=uuid.uuid4(), type="mission.exploded", seq=1)
    assert not validator("agent_event").is_valid(event.to_contract())


def test_run_request_from_the_schema_is_accepted_by_the_runtime():
    """A payload the schema calls valid must parse into a MissionContext."""
    payload = {
        "contract_version": 1,
        "mission_id": str(uuid.uuid4()),
        "organization_id": str(uuid.uuid4()),
        "workspace_id": str(uuid.uuid4()),
        "thread_id": "thread-1",
        "objective": "Review the proposal.",
        "policy": {
            "allow_external_research": True,
            "require_approval_for_external": True,
            "max_retrieval_rounds": 8,
            "document_ids": [str(uuid.uuid4())],
            "granted_tools": ["web_research"],
        },
    }
    validator("mission_run_request").validate(payload)

    parsed = _parse(json.dumps(payload).encode())
    context = _context_from_payload(parsed)
    assert context.allow_external_research is True
    assert context.max_retrieval_rounds == 8
    assert len(context.document_ids) == 1
    assert context.may_use("web_research")


def test_policy_defaults_fail_closed():
    """A policy omitting the optional flags must not grant anything."""
    payload = {
        "contract_version": 1,
        "mission_id": str(uuid.uuid4()),
        "organization_id": str(uuid.uuid4()),
        "workspace_id": str(uuid.uuid4()),
        "thread_id": "t",
        "objective": "x",
        "policy": {"allow_external_research": False, "require_approval_for_external": True},
    }
    validator("mission_run_request").validate(payload)
    context = _context_from_payload(payload)
    assert context.allow_external_research is False
    assert context.require_approval_for_external is True
    assert context.granted_tools == frozenset()
    assert context.document_id_list() is None


def test_run_request_rejects_unknown_fields():
    """additionalProperties is false on purpose: a misspelled security flag
    must fail loudly rather than default to off."""
    payload = {
        "contract_version": 1,
        "mission_id": str(uuid.uuid4()),
        "organization_id": str(uuid.uuid4()),
        "workspace_id": str(uuid.uuid4()),
        "thread_id": "t",
        "objective": "x",
        "policy": {
            "allow_external_research": False,
            "require_approval_for_external": True,
            "allow_external_reserch": True,
        },
    }
    assert not validator("mission_run_request").is_valid(payload)


def test_resume_request_requires_args_for_edit():
    check = validator("mission_resume_request")
    base = {
        "contract_version": 1,
        "mission_id": str(uuid.uuid4()),
        "thread_id": "t",
        "interrupt_id": "i",
    }
    assert check.is_valid({**base, "decision": "approve"})
    assert check.is_valid({**base, "decision": "reject", "message": "no"})
    assert not check.is_valid({**base, "decision": "edit"})
    assert check.is_valid({**base, "decision": "edit", "edited_args": {"query": "x"}})
    assert not check.is_valid({**base, "decision": "delete"})


def test_state_response_shape():
    check = validator("mission_state_response")
    check.validate(
        {
            "contract_version": 1,
            "mission_id": str(uuid.uuid4()),
            "status": "awaiting_approval",
            "last_seq": 12,
            "output": None,
            "pending_approval": {
                "interrupt_id": "int-1",
                "kind": "tool_approval",
                "prompt": "Approve the web_research action?",
                "tool_name": "web_research",
                "tool_args": {"query": "market rates"},
            },
        }
    )
    assert not check.is_valid(
        {"contract_version": 1, "mission_id": str(uuid.uuid4()), "status": "thinking"}
    )


def test_error_response_shape():
    validator("error_response").validate(
        {
            "contract_version": 1,
            "error": {"code": "invalid_request", "message": "bad", "retryable": False},
        }
    )


@pytest.mark.parametrize("bad_version", [0, 2, 99, "1", None])
def test_runtime_refuses_versions_it_does_not_implement(bad_version):
    payload = {"contract_version": bad_version, "mission_id": str(uuid.uuid4())}
    with pytest.raises(ValueError, match="contract_version"):
        _parse(json.dumps(payload).encode())
