# Service contracts

The Go control plane and the Python agent runtime are independently deployable
services. Everything they exchange is defined here, once, as JSON Schema.

Both sides validate against these files in their own test suites, so a change to
one service that breaks the other fails CI rather than production. That is the
point: without a shared artifact, "the API" is whatever the two sides currently
happen to agree on, and drift is discovered by a user.

## Versioning

Every payload carries `contract_version`. The rules:

- **Additive changes** (new optional field) do not bump the version. Both sides
  ignore unknown fields on read.
- **Breaking changes** (removing or renaming a field, changing a type, changing
  the meaning of a value) bump the major version. The receiving side rejects a
  version it does not implement rather than guessing.
- The current version is `1`, declared in `version.json`.

## Direction of traffic

```
Go control plane ──── HTTP + HMAC ────▶ Python agent runtime
   (mission.run, mission.resume, mission.cancel, mission.state)

Python agent runtime ──── PostgreSQL (durable) ────▶ Go SSE gateway ──▶ browser
                     └─── Redis pub/sub (realtime) ─┘
```

Execution events do **not** travel back over HTTP. The runtime appends them to
`agent_events` in PostgreSQL, which is the durable source of truth, and
publishes the same envelope to Redis for low-latency fan-out. The Go gateway
serves history from PostgreSQL and live updates from Redis, so a client that
reconnects with `Last-Event-ID` gets a complete, gap-free stream. A Redis outage
costs latency, not data.

## Files

| File | Contents |
|---|---|
| `version.json` | The current contract version |
| `schemas/mission_run_request.json` | Go → Python: start a mission |
| `schemas/mission_resume_request.json` | Go → Python: resume after an interrupt |
| `schemas/mission_state_response.json` | Python → Go: current mission state |
| `schemas/agent_event.json` | Python → Go: one execution event |
| `schemas/error_response.json` | Python → Go: a structured failure |

## Authentication

Internal requests carry `X-AgentOS-Signature`: an HMAC-SHA256 over
`timestamp.request_id.body` using the shared service key, plus
`X-AgentOS-Timestamp` and `X-AgentOS-Request-ID`. Signatures older than the
skew window are rejected, so a captured request cannot be replayed later. The
runtime is never exposed publicly, and a browser holding a user token cannot
forge one of these calls.
