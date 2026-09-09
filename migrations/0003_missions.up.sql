-- Mission execution: plans, agent runs, tool calls, retrieval, evidence,
-- verification, approvals, artifacts, audit and usage.

CREATE TYPE mission_status AS ENUM (
    'queued', 'planning', 'running', 'awaiting_approval',
    'completed', 'failed', 'cancelled'
);

CREATE TABLE missions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    workspace_id    UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    created_by      UUID        REFERENCES users(id) ON DELETE SET NULL,
    title           TEXT        NOT NULL,
    objective       TEXT        NOT NULL,
    status          mission_status NOT NULL DEFAULT 'queued',
    status_detail   TEXT,
    -- LangGraph thread id; the durable handle used to resume execution.
    thread_id       TEXT        NOT NULL UNIQUE,
    -- Per-mission policy: allow_external_research, granted tools, doc scope.
    policy          JSONB       NOT NULL DEFAULT '{}'::jsonb,
    -- Client-supplied idempotency key, unique per workspace.
    idempotency_key TEXT,
    cancel_requested_at TIMESTAMPTZ,
    started_at      TIMESTAMPTZ,
    finished_at     TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX uq_mission_idem ON missions (workspace_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX idx_missions_workspace ON missions (workspace_id, created_at DESC);
CREATE INDEX idx_missions_status ON missions (status)
    WHERE status IN ('queued', 'planning', 'running', 'awaiting_approval');

CREATE TABLE mission_steps (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id   UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    step_key     TEXT        NOT NULL,
    position     INTEGER     NOT NULL,
    title        TEXT        NOT NULL,
    status       TEXT        NOT NULL DEFAULT 'pending',
    assigned_to  TEXT,
    detail       JSONB       NOT NULL DEFAULT '{}'::jsonb,
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (mission_id, step_key)
);

CREATE TABLE agent_runs (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id   UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    parent_id    UUID        REFERENCES agent_runs(id) ON DELETE CASCADE,
    agent_name   TEXT        NOT NULL,
    agent_kind   TEXT        NOT NULL, -- 'supervisor' | 'subagent'
    task         TEXT,
    status       TEXT        NOT NULL DEFAULT 'running',
    model        TEXT,
    input_tokens  INTEGER,
    output_tokens INTEGER,
    error        TEXT,
    started_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ
);
CREATE INDEX idx_agent_runs_mission ON agent_runs (mission_id, started_at);
CREATE INDEX idx_agent_runs_parent ON agent_runs (parent_id);

CREATE TABLE tool_calls (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id   UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    agent_run_id UUID        REFERENCES agent_runs(id) ON DELETE CASCADE,
    tool_name    TEXT        NOT NULL,
    source       TEXT        NOT NULL DEFAULT 'builtin', -- builtin | mcp | http
    arguments    JSONB       NOT NULL DEFAULT '{}'::jsonb,
    result_summary TEXT,
    status       TEXT        NOT NULL DEFAULT 'running',
    error        TEXT,
    duration_ms  INTEGER,
    started_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ
);
CREATE INDEX idx_tool_calls_mission ON tool_calls (mission_id, started_at);

-- One retrieval_run is one full agentic retrieval round: rewrite, multi-query,
-- hybrid search, fusion, optional rerank, selection.
CREATE TABLE retrieval_runs (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id    UUID        REFERENCES missions(id) ON DELETE CASCADE,
    workspace_id  UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    agent_run_id  UUID        REFERENCES agent_runs(id) ON DELETE CASCADE,
    round         INTEGER     NOT NULL DEFAULT 1,
    original_query TEXT       NOT NULL,
    rewritten_query TEXT,
    sub_queries   TEXT[]      NOT NULL DEFAULT '{}',
    filters       JSONB       NOT NULL DEFAULT '{}'::jsonb,
    strategy      TEXT        NOT NULL DEFAULT 'hybrid_rrf',
    reranker      TEXT,
    vector_hits   INTEGER     NOT NULL DEFAULT 0,
    lexical_hits  INTEGER     NOT NULL DEFAULT 0,
    selected_count INTEGER    NOT NULL DEFAULT 0,
    sufficient    BOOLEAN,
    latency_ms    INTEGER,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_retrieval_runs_mission ON retrieval_runs (mission_id, created_at);

CREATE TABLE retrieval_results (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    retrieval_run_id UUID        NOT NULL REFERENCES retrieval_runs(id) ON DELETE CASCADE,
    chunk_id         UUID        REFERENCES document_chunks(id) ON DELETE SET NULL,
    rank             INTEGER     NOT NULL,
    vector_rank      INTEGER,
    lexical_rank     INTEGER,
    vector_score     REAL,
    lexical_score    REAL,
    fusion_score     REAL        NOT NULL,
    rerank_score     REAL,
    selected         BOOLEAN     NOT NULL DEFAULT FALSE
);
CREATE INDEX idx_retrieval_results_run ON retrieval_results (retrieval_run_id, rank);

-- Evidence is the durable, citable record: it survives chunk re-indexing
-- because it snapshots the excerpt and locator it was drawn from.
CREATE TABLE evidence (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id          UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    workspace_id        UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    source_kind         TEXT        NOT NULL, -- 'internal' | 'external'
    chunk_id            UUID        REFERENCES document_chunks(id) ON DELETE SET NULL,
    document_id         UUID        REFERENCES documents(id) ON DELETE SET NULL,
    document_version_id UUID        REFERENCES document_versions(id) ON DELETE SET NULL,
    filename            TEXT,
    page_start          INTEGER,
    page_end            INTEGER,
    section             TEXT,
    excerpt             TEXT        NOT NULL,
    url                 TEXT,
    title               TEXT,
    published_at        TIMESTAMPTZ,
    retrieval_score     REAL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_evidence_mission ON evidence (mission_id);

CREATE TYPE verification_state AS ENUM (
    'verified', 'partially_supported', 'unsupported',
    'conflicting_evidence', 'insufficient_evidence', 'human_review_required'
);

CREATE TABLE claims (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id  UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    text        TEXT        NOT NULL,
    importance  TEXT        NOT NULL DEFAULT 'normal',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_claims_mission ON claims (mission_id);

CREATE TABLE claim_verifications (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    claim_id    UUID        NOT NULL REFERENCES claims(id) ON DELETE CASCADE,
    state       verification_state NOT NULL,
    rationale   TEXT        NOT NULL,
    confidence  REAL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_claim_verifications_claim ON claim_verifications (claim_id);

CREATE TABLE claim_evidence (
    claim_verification_id UUID NOT NULL REFERENCES claim_verifications(id) ON DELETE CASCADE,
    evidence_id           UUID NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    stance                TEXT NOT NULL, -- 'supports' | 'contradicts' | 'neutral'
    PRIMARY KEY (claim_verification_id, evidence_id)
);

CREATE TABLE approvals (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id   UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    interrupt_id TEXT        NOT NULL,
    kind         TEXT        NOT NULL,
    prompt       TEXT        NOT NULL,
    payload      JSONB       NOT NULL DEFAULT '{}'::jsonb,
    status       TEXT        NOT NULL DEFAULT 'pending',
    decided_by   UUID        REFERENCES users(id) ON DELETE SET NULL,
    decision_note TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    decided_at   TIMESTAMPTZ,
    UNIQUE (mission_id, interrupt_id)
);
CREATE INDEX idx_approvals_pending ON approvals (mission_id) WHERE status = 'pending';

CREATE TABLE reports (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id  UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    workspace_id UUID       NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    kind        TEXT        NOT NULL,
    title       TEXT        NOT NULL,
    body_markdown TEXT      NOT NULL,
    structured  JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_reports_mission ON reports (mission_id);

CREATE TABLE generated_artifacts (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id   UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    report_id    UUID        REFERENCES reports(id) ON DELETE SET NULL,
    filename     TEXT        NOT NULL,
    mime_type    TEXT        NOT NULL,
    size_bytes   BIGINT      NOT NULL,
    storage_key  TEXT        NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_artifacts_mission ON generated_artifacts (mission_id);

-- Append-only execution event log. seq is per-mission and gap-free enough to
-- drive SSE resume via Last-Event-ID.
CREATE TABLE agent_events (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mission_id   UUID        NOT NULL REFERENCES missions(id) ON DELETE CASCADE,
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    seq          BIGINT      NOT NULL,
    type         TEXT        NOT NULL,
    agent_run_id UUID        REFERENCES agent_runs(id) ON DELETE SET NULL,
    payload      JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (mission_id, seq)
);
CREATE INDEX idx_agent_events_mission_seq ON agent_events (mission_id, seq);

CREATE TABLE audit_logs (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID        REFERENCES organizations(id) ON DELETE CASCADE,
    workspace_id    UUID        REFERENCES workspaces(id) ON DELETE SET NULL,
    actor_user_id   UUID        REFERENCES users(id) ON DELETE SET NULL,
    action          TEXT        NOT NULL,
    resource_type   TEXT        NOT NULL,
    resource_id     TEXT,
    request_id      TEXT,
    ip              INET,
    metadata        JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_audit_org_time ON audit_logs (organization_id, created_at DESC);

CREATE TABLE usage_records (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    workspace_id    UUID        REFERENCES workspaces(id) ON DELETE SET NULL,
    mission_id      UUID        REFERENCES missions(id) ON DELETE SET NULL,
    kind            TEXT        NOT NULL, -- llm_tokens | embedding_tokens | ...
    model           TEXT,
    quantity        BIGINT      NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_usage_org_time ON usage_records (organization_id, created_at DESC);
