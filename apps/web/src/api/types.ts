/**
 * Wire types for the AgentOS control-plane API.
 *
 * These mirror the Go response structs. They are written by hand rather than
 * generated because the API surface is small and stable, and a generator would
 * add a build step that has to run before anyone can read the code.
 */

export type MissionStatus =
  | "queued"
  | "planning"
  | "running"
  | "awaiting_approval"
  | "completed"
  | "failed"
  | "cancelled";

export type DocumentStatus =
  | "pending"
  | "parsing"
  | "chunking"
  | "embedding"
  | "indexed"
  | "failed";

export type VerificationState =
  | "verified"
  | "partially_supported"
  | "unsupported"
  | "conflicting_evidence"
  | "insufficient_evidence"
  | "human_review_required";

export type Role = "owner" | "admin" | "member" | "viewer";

export interface User {
  id: string;
  email: string;
  display_name: string;
}

export interface Workspace {
  id: string;
  slug: string;
  name: string;
  organization_id: string;
  role: Role;
  settings: {
    allow_external_research: boolean;
    require_approval_for_external: boolean;
    enabled_tools?: string[];
  };
}

export interface Organization {
  id: string;
  slug: string;
  name: string;
  role: Role;
  workspaces: { id: string; slug: string; name: string }[];
}

export interface Session {
  access_token: string;
  refresh_token: string;
  expires_in: number;
  user: User;
}

export interface Mission {
  id: string;
  title: string;
  objective: string;
  status: MissionStatus;
  status_detail?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
  policy: { allow_external_research: boolean; document_count: number };
}

export interface AgentEvent {
  id: string;
  mission_id: string;
  seq: number;
  type: string;
  payload: Record<string, unknown>;
  created_at: string;
}

export interface Approval {
  id: string;
  mission_id: string;
  interrupt_id: string;
  kind: string;
  prompt: string;
  status: "pending" | "approved" | "rejected" | "edited";
  created_at: string;
  decided_at?: string;
  tool_name?: string;
  tool_args?: Record<string, unknown>;
}

export interface DocumentVersion {
  id: string;
  version: number;
  status: DocumentStatus;
  status_detail?: string;
  size_bytes: number;
  page_count?: number;
  chunk_count: number;
  parser?: string;
  ocr_applied: boolean;
  content_hash: string;
  indexed_at?: string;
  created_at: string;
}

export interface KnowledgeDocument {
  id: string;
  filename: string;
  mime_type: string;
  source_type: string;
  created_at: string;
  latest_version?: DocumentVersion;
}

export interface Evidence {
  id: string;
  source_kind: "internal" | "external";
  filename?: string;
  section?: string;
  page_start?: number;
  page_end?: number;
  excerpt: string;
  url?: string;
  title?: string;
  retrieval_score?: number;
  document_id?: string;
  chunk_id?: string;
  created_at: string;
}

export interface Claim {
  id: string;
  text: string;
  importance: string;
  state: VerificationState;
  rationale?: string;
  confidence?: number;
  evidence_ids: string[];
  verified_at?: string;
}

export interface Report {
  id: string;
  mission_id: string;
  kind: string;
  title: string;
  body_markdown: string;
  structured?: Record<string, unknown>;
  created_at: string;
}

export interface Artifact {
  id: string;
  mission_id: string;
  report_id?: string;
  filename: string;
  mime_type: string;
  size_bytes: number;
  created_at: string;
}

export interface AgentRun {
  id: string;
  parent_id?: string;
  agent_name: string;
  agent_kind: string;
  task?: string;
  status: string;
  model?: string;
  error?: string;
  started_at: string;
  finished_at?: string;
}

export interface ToolCall {
  id: string;
  tool_name: string;
  source: string;
  arguments?: Record<string, unknown>;
  result_summary?: string;
  status: string;
  error?: string;
  duration_ms?: number;
  started_at: string;
}

export interface RetrievalResult {
  rank: number;
  chunk_id?: string;
  filename?: string;
  section?: string;
  page_start?: number;
  vector_rank?: number;
  lexical_rank?: number;
  vector_score?: number;
  lexical_score?: number;
  fusion_score: number;
  rerank_score?: number;
  selected: boolean;
  excerpt?: string;
}

export interface RetrievalRun {
  id: string;
  mission_id?: string;
  round: number;
  original_query: string;
  rewritten_query?: string;
  sub_queries: string[];
  strategy: string;
  reranker?: string;
  vector_hits: number;
  lexical_hits: number;
  selected_count: number;
  sufficient?: boolean;
  latency_ms?: number;
  created_at: string;
  results: RetrievalResult[];
}

export interface WorkspaceCounters {
  missions_total: number;
  missions_active: number;
  missions_completed: number;
  missions_failed: number;
  pending_approvals: number;
  documents: number;
  indexed_chunks: number;
  reports: number;
  artifacts: number;
  evidence_records: number;
  retrieval_rounds: number;
  tool_calls: number;
}

export interface UsageSummary {
  buckets: { day: string; kind: string; quantity: number }[];
  totals: Record<string, number>;
  days: number;
  from: string;
}

export interface ToolDescriptor {
  name: string;
  description: string;
  source: string;
  permission?: string;
  timeout_seconds?: number;
  network: boolean;
  tags?: string[];
}

export interface AgentSpec {
  name: string;
  description: string;
  tools: string[];
}

export interface ToolInventory {
  tools: ToolDescriptor[];
  agents: AgentSpec[];
  models: Record<string, string>;
  embedding_model: string;
  reranker?: string;
  search_provider?: string;
}

export interface MCPServer {
  id: string;
  name: string;
  transport: string;
  url: string;
  header_names: string[];
  enabled: boolean;
  allowed_tools: string[];
  timeout_seconds: number;
  last_status?: string;
  last_error?: string;
  last_checked_at?: string;
  tool_count: number;
  created_at: string;
  tools?: { name: string; description: string }[];
}

export interface ComponentStatus {
  name: string;
  status: "ok" | "degraded" | "unavailable" | "disabled";
  detail?: string;
  latency_ms: number;
}

export interface SystemStatus {
  status: string;
  checked_at: string;
  components: ComponentStatus[];
  schema_migrations: { version: string; name: string; applied_at: string }[];
  agent_runtime?: {
    status: string;
    checks: Record<string, string>;
    version?: string;
    deepagents_version?: string;
    langgraph_version?: string;
    active_missions: number;
  };
}

export interface EvaluationResultRow {
  case_id: string;
  category: string;
  passed: boolean;
  score?: number;
  expected?: Record<string, unknown>;
  observed?: Record<string, unknown>;
  detail?: string;
  latency_ms?: number;
}

export interface EvaluationRun {
  id: string;
  suite: string;
  dataset_version: string;
  configuration?: Record<string, unknown>;
  metrics?: Record<string, number>;
  passed: number;
  failed: number;
  total: number;
  status: string;
  detail?: string;
  started_at: string;
  finished_at?: string;
  results?: EvaluationResultRow[];
}

export interface AuditEntry {
  id: string;
  action: string;
  resource_type: string;
  resource_id?: string;
  actor_email?: string;
  request_id?: string;
  metadata?: Record<string, unknown>;
  created_at: string;
}

export interface ApiErrorBody {
  error: {
    code: string;
    message: string;
    fields?: Record<string, string>;
    request_id?: string;
  };
}
