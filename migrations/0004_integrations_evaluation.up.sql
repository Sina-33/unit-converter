-- Tool integrations (MCP), evaluation results, and the indexes the product
-- surfaces added after the first three migrations rely on.

-- ---------------------------------------------------------------- MCP servers
-- MCP server configuration is tenant data, not process configuration: two
-- workspaces in the same deployment legitimately connect to different tool
-- servers, and an operator must be able to revoke one without a redeploy.
--
-- The Go control plane owns writes (authorization, audit); the agent runtime
-- reads the enabled rows for the workspace it is executing for.
CREATE TABLE mcp_servers (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID        NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    workspace_id    UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT        NOT NULL,
    transport       TEXT        NOT NULL DEFAULT 'streamable_http',
    url             TEXT        NOT NULL,
    -- Header values are secrets (bearer tokens, API keys). They are never
    -- returned by the API: the control plane writes them and the runtime reads
    -- them, and every read path in Go selects the key names only.
    headers         JSONB       NOT NULL DEFAULT '{}'::jsonb,
    enabled         BOOLEAN     NOT NULL DEFAULT TRUE,
    -- Optional allowlist. Empty means "every tool the server advertises";
    -- populated means only these, so a server that grows a new dangerous tool
    -- cannot quietly acquire it mid-deployment.
    allowed_tools   TEXT[]      NOT NULL DEFAULT '{}',
    timeout_seconds INTEGER     NOT NULL DEFAULT 30,
    last_status     TEXT,
    last_error      TEXT,
    last_checked_at TIMESTAMPTZ,
    tool_count      INTEGER     NOT NULL DEFAULT 0,
    created_by      UUID        REFERENCES users(id) ON DELETE SET NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (workspace_id, name)
);
CREATE INDEX idx_mcp_servers_workspace ON mcp_servers (workspace_id) WHERE enabled;

CREATE TABLE mcp_tools (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    mcp_server_id   UUID        NOT NULL REFERENCES mcp_servers(id) ON DELETE CASCADE,
    name            TEXT        NOT NULL,
    description     TEXT        NOT NULL DEFAULT '',
    input_schema    JSONB       NOT NULL DEFAULT '{}'::jsonb,
    discovered_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (mcp_server_id, name)
);

-- ----------------------------------------------------------------- evaluation
-- Evaluation results are persisted rather than printed, so quality is a trend
-- the product can show rather than a number that scrolled past in CI.
CREATE TABLE evaluation_runs (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID        REFERENCES organizations(id) ON DELETE CASCADE,
    workspace_id    UUID        REFERENCES workspaces(id) ON DELETE CASCADE,
    suite           TEXT        NOT NULL,
    dataset_version TEXT        NOT NULL DEFAULT 'v1',
    -- Which models and retrieval settings produced these numbers. Without it a
    -- score is not comparable to the next one.
    configuration   JSONB       NOT NULL DEFAULT '{}'::jsonb,
    metrics         JSONB       NOT NULL DEFAULT '{}'::jsonb,
    passed          INTEGER     NOT NULL DEFAULT 0,
    failed          INTEGER     NOT NULL DEFAULT 0,
    total           INTEGER     NOT NULL DEFAULT 0,
    status          TEXT        NOT NULL DEFAULT 'running',
    detail          TEXT,
    started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at     TIMESTAMPTZ
);
CREATE INDEX idx_eval_runs_workspace ON evaluation_runs (workspace_id, started_at DESC);

CREATE TABLE evaluation_results (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    evaluation_run_id UUID        NOT NULL REFERENCES evaluation_runs(id) ON DELETE CASCADE,
    case_id           TEXT        NOT NULL,
    category          TEXT        NOT NULL,
    passed            BOOLEAN     NOT NULL,
    score             REAL,
    expected          JSONB       NOT NULL DEFAULT '{}'::jsonb,
    observed          JSONB       NOT NULL DEFAULT '{}'::jsonb,
    detail            TEXT,
    latency_ms        INTEGER,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (evaluation_run_id, case_id)
);
CREATE INDEX idx_eval_results_run ON evaluation_results (evaluation_run_id, category);

-- ------------------------------------------------------------------- indexes
-- The product lists reports and artifacts per workspace by recency; without
-- these the list degrades to a sequential scan as a workspace accumulates work.
CREATE INDEX idx_reports_workspace_time ON reports (workspace_id, created_at DESC);
CREATE INDEX idx_artifacts_workspace_time ON generated_artifacts (workspace_id, created_at DESC);
CREATE INDEX idx_retrieval_runs_workspace ON retrieval_runs (workspace_id, created_at DESC);
CREATE INDEX idx_evidence_workspace ON evidence (workspace_id, created_at DESC);
CREATE INDEX idx_claims_mission_time ON claims (mission_id, created_at);
CREATE INDEX idx_usage_workspace_time ON usage_records (workspace_id, created_at DESC);

-- Mission listings filter by creator on the "my missions" view.
CREATE INDEX idx_missions_creator ON missions (workspace_id, created_by, created_at DESC);
