# AgentOS

An AI operations platform for businesses: a user states an objective, attaches
documents or selects company knowledge, and an autonomous agent decides how to
do the work — planning, delegating to specialists, retrieving evidence,
verifying claims and producing a cited deliverable.

> **Status: in progress.** This repository is being built incrementally, and
> this README documents only what is actually implemented and tested. Nothing
> below is aspirational. See [Roadmap](#roadmap) for what is not built yet.

## Architecture

```
React + TypeScript web app          (not yet built)
        |  HTTPS / REST / SSE
Go control plane  services/api      (auth, tenancy, RBAC — implemented)
        |  authenticated internal API + events
Python agent runtime  services/agent (Deep Agents + LangGraph — not yet built)
        |
PostgreSQL + pgvector | Redis | S3-compatible object storage
```

Go is the primary application backend: it owns identity, tenancy,
authorization, mission lifecycle, document metadata, event persistence and the
SSE gateway. Python exists only because the Deep Agents / LangGraph runtime
lives in that ecosystem; it is not a backend that Go proxies to.

## What works today

**Database schema** (`migrations/`) — verified against PostgreSQL 16 with
pgvector 0.6:

- Identity and tenancy: users, organizations, members with a DB-level role
  enum, workspaces, hashed refresh tokens with rotation families.
- Knowledge base: documents, immutable versions (re-upload creates a version so
  existing citations keep pointing at the text they were drawn from),
  pages, structure-aware chunks carrying page range and heading path, and
  embeddings in a separate model-keyed table so re-indexing under a new
  embedding model is additive rather than destructive.
- Retrieval is hybrid by construction: an HNSW index over
  `vector_cosine_ops` for semantic search, and a generated `tsvector` column
  with a GIN index for lexical search. The generated column cannot drift out of
  sync with the content it indexes.
- Mission execution: plans, agent runs (self-referencing for sub-agent trees),
  tool calls, retrieval runs recording the full agentic round (rewrite,
  sub-queries, fusion, rerank, sufficiency), per-result rank provenance,
  evidence snapshots, claims and claim verifications, approvals keyed by
  LangGraph interrupt id, reports, artifacts, an append-only event log with a
  per-mission sequence for SSE resume, audit logs and usage records.

**Ingestion and retrieval** (`services/agent/`):

- Parsers for PDF, DOCX, Markdown, TXT and CSV that return typed structural
  blocks, not flat text. Scanned PDFs go through a real OCR fallback
  (tesseract); OCR output only replaces a text layer it meaningfully beats.
- Page numbers are preserved where the format has them and left absent where it
  does not — DOCX pagination is renderer-dependent, so no page is claimed. A
  citation never names a page it cannot support.
- Structure-aware chunking: a heading is never separated from the content
  beneath it, tables stay atomic with their header row, oversized blocks split
  on sentence boundaries, and every chunk carries its heading path and page
  range.
- Hybrid, agent-controlled retrieval. One `retrieve()` call is one round: plan
  queries (LLM rewrite plus decomposition, heuristic fallback when no model is
  configured), search pgvector and PostgreSQL FTS concurrently for every query,
  fuse with reciprocal rank fusion, optionally rerank, then judge sufficiency.
  The agent decides whether to run another round — that control loop is what
  makes retrieval agentic rather than a fixed chain.
- RRF is used because cosine similarity and `ts_rank_cd` live on unrelated
  scales; fusing on rank position avoids an arbitrary normalisation. For the
  same reason, sufficiency is judged on the raw signals, not the fused score.
- Every round is persisted to `retrieval_runs`/`retrieval_results`, so RAG
  diagnostics show what actually happened rather than a reconstruction.
- Embedding and reranking are provider abstractions. A missing reranker
  degrades to fusion order rather than failing retrieval; a missing embedding
  key falls back to local hashing embeddings that are honestly labelled as
  lexical-only and not production representative.

**Deep Agents runtime** (`services/agent/agentos_agent/agents/`):

- The official LangChain Deep Agents runtime — `deepagents==0.7.13` on
  `langgraph==1.2.11` — instantiated in `agents/supervisor.py` via
  `create_deep_agent`. See
  [docs/deep-agent-rag-implementation.md](docs/deep-agent-rag-implementation.md)
  for a file-by-file verification guide.
- A supervisor plus five specialists (knowledge, research, analysis,
  verification, report), each with its own prompt and a narrowed tool set.
  Capability separation is structural: the knowledge agent has no web tool and
  the research agent cannot read internal documents, so neither can blur
  internal and external provenance even if a prompt fails.
- Retrieval is agent-controlled: the agent chooses queries, reads the
  sufficiency signal from the tool result and searches again. The round cap is
  enforced in code, not asked for in a prompt.
- Tool registry with per-tool permission, timeout, audit and network metadata,
  applied by a wrapper so a new tool cannot forget them. MCP servers are
  discovered at runtime and registered through that same registry; an
  unreachable server degrades rather than failing the mission.
- Durable execution on the LangGraph Postgres checkpointer, with
  human-in-the-loop approval that pauses before an external call and resumes
  from the checkpoint — the same mechanism that survives a service restart.
- Prompt-injection defence is structural first: a frozen `MissionContext`,
  permissions from the control plane, SQL-level document scoping. Prompt framing
  reinforces it in all six prompts. Injected content is surfaced as a finding
  rather than stripped.

**Mission API and event pipeline** (`services/api/`, `services/agent/`,
`packages/contracts/`):

- The wire format between the two services lives in `packages/contracts` as
  versioned JSON Schema. Both sides validate against the same files in their
  own test suites, so drift fails CI instead of production.
- Internal calls are HMAC-signed over timestamp, request id and exact body.
  Tampering invalidates the signature and stale timestamps are refused, so a
  captured request cannot be replayed. The runtime is never publicly exposed.
- The execution policy the runtime receives is derived server-side from
  workspace settings and the caller's role. A request can narrow it but never
  widen it — a test asserts that a mission cannot grant itself external
  research the workspace forbids.
- Mission lifecycle: create (idempotent under retry), list (keyset paginated),
  get, cancel and approve. Cancellation intent is persisted before dispatch, so
  a runtime restart still honours it, and a mission is never reported cancelled
  while it is still running.
- Events: the runtime appends them to PostgreSQL and republishes to Redis. The
  SSE gateway replays history from PostgreSQL, then follows Redis — but
  re-reads by sequence number on every notification rather than trusting the
  message body. Pub/sub guarantees no ordering, no delivery and no
  de-duplication, so this keeps the stream gap-free, and a Redis outage
  degrades to polling instead of going silent.
- `Last-Event-ID` resume is exact: the SSE id is the mission's own event
  sequence, so a browser refresh mid-mission replays precisely what it missed.
- Every event corresponds to something the graph actually did. No synthetic
  progress, and no payload carries model reasoning — only operational state.

**Go control plane** (`services/api/`):

- Typed domain errors mapped to HTTP status without leaking causes to clients.
- Fail-closed RBAC: an unregistered permission is owner-only by default.
- argon2id password hashing (OWASP parameters, encoded per-hash so they can be
  raised later) and HS256 access tokens with the signing method pinned against
  alg-confusion attacks.
- Refresh tokens stored only as SHA-256 hashes, rotated on every use, with
  reuse detection that revokes the entire rotation family.
- Access tokens carry no role: authorization is re-read from the database on
  every request, so revoking a membership takes effect immediately rather than
  at token expiry.
- Tenant isolation enforced in exactly one place — `TenancyService.ResolveScope`
  joins workspace to membership, so an unauthorized workspace id is
  indistinguishable from a nonexistent one and no handler can forget the check.
- Transport: request/correlation ids, context-aware structured logging, panic
  recovery, CORS allowlist that never reflects an unknown origin, security
  headers, per-key token-bucket rate limiting with bounded memory, bounded
  request timeouts, strict JSON decoding that rejects unknown fields, and
  graceful shutdown.
- Audit trail written on a bounded background worker with keyset pagination.

## Tests

Integration tests run against a real PostgreSQL instance, each on its own
freshly migrated database. They cover cross-tenant access denial, role
escalation refusal, login user-enumeration resistance, refresh rotation and
reuse detection, unknown-field rejection, CORS origin refusal and audit RBAC.

```bash
createdb agentos    # or point at any PostgreSQL 16+ with pgvector
export AGENTOS_TEST_DATABASE_URL="postgres://user:pass@localhost:5432/postgres?sslmode=disable"
export AGENTOS_MIGRATIONS_DIR="$PWD/migrations"
cd services/api && go test -race ./...
```

Python tests (parsers, chunking, fusion, and end-to-end retrieval):

```bash
cd services/agent
python -m venv .venv && .venv/bin/pip install -e ".[dev,ocr]"
.venv/bin/python -m pytest tests/ -q
```

Without `AGENTOS_TEST_DATABASE_URL` the integration tests skip and the unit
tests still run. OCR tests skip when tesseract is not installed.

## Roadmap

Not yet implemented, in build order: document upload endpoints and object
storage, report and artifact generation, the React product interface with i18n
and themes, the evaluation harness, demo data, and Docker deployment.

Known gap worth naming: the test suite runs with local hashing embeddings, so
retrieval *quality* under a real embedding model is untested. Every code path is
exercised, but judging whether retrieval surfaces the right passage for a
paraphrased question needs a real provider and the evaluation harness.
