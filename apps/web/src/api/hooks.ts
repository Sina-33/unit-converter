import {
  useMutation,
  useQuery,
  useQueryClient,
  type UseQueryOptions,
} from "@tanstack/react-query";

import { request, tokens } from "./client";
import type {
  AgentEvent,
  AgentRun,
  Artifact,
  AuditEntry,
  Claim,
  EvaluationRun,
  Evidence,
  KnowledgeDocument,
  MCPServer,
  Mission,
  MissionStatus,
  Organization,
  Report,
  RetrievalRun,
  Role,
  SystemStatus,
  ToolCall,
  ToolInventory,
  UsageSummary,
  Workspace,
  WorkspaceCounters,
} from "./types";

/**
 * Query keys are namespaced by workspace so switching tenants cannot show the
 * previous workspace's cached data for even one frame.
 */
export const keys = {
  me: ["me"] as const,
  organizations: ["organizations"] as const,
  workspace: (id: string | null) => ["workspace", id] as const,
  overview: (ws: string | null) => ["overview", ws] as const,
  usage: (ws: string | null, days: number) => ["usage", ws, days] as const,
  missions: (ws: string | null) => ["missions", ws] as const,
  mission: (ws: string | null, id: string) => ["mission", ws, id] as const,
  missionEvents: (ws: string | null, id: string) => ["mission-events", ws, id] as const,
  missionEvidence: (ws: string | null, id: string) => ["mission-evidence", ws, id] as const,
  missionClaims: (ws: string | null, id: string) => ["mission-claims", ws, id] as const,
  missionReports: (ws: string | null, id: string) => ["mission-reports", ws, id] as const,
  missionArtifacts: (ws: string | null, id: string) => ["mission-artifacts", ws, id] as const,
  missionAgents: (ws: string | null, id: string) => ["mission-agents", ws, id] as const,
  missionTools: (ws: string | null, id: string) => ["mission-tools", ws, id] as const,
  missionRetrievals: (ws: string | null, id: string) => ["mission-retrievals", ws, id] as const,
  documents: (ws: string | null) => ["documents", ws] as const,
  document: (ws: string | null, id: string) => ["document", ws, id] as const,
  documentStats: (ws: string | null) => ["document-stats", ws] as const,
  reports: (ws: string | null) => ["reports", ws] as const,
  report: (ws: string | null, id: string) => ["report", ws, id] as const,
  artifacts: (ws: string | null) => ["artifacts", ws] as const,
  toolInventory: (ws: string | null) => ["tools", ws] as const,
  mcpServers: (ws: string | null) => ["mcp", ws] as const,
  systemStatus: (ws: string | null) => ["system-status", ws] as const,
  evaluations: (ws: string | null) => ["evaluations", ws] as const,
  evaluation: (ws: string | null, id: string) => ["evaluation", ws, id] as const,
  auditLog: (ws: string | null) => ["audit", ws] as const,
  diagnostics: (ws: string | null) => ["diagnostics", ws] as const,
};

const ws = () => tokens.workspaceId;

/** Missions that are still moving are polled; finished ones are not. */
export const ACTIVE_STATUSES: MissionStatus[] = [
  "queued",
  "planning",
  "running",
  "awaiting_approval",
];

export function useOrganizations() {
  return useQuery({
    queryKey: keys.organizations,
    queryFn: () =>
      request<{ organizations: Organization[] }>("/organizations", { workspace: false }).then(
        (r) => r.organizations,
      ),
    staleTime: 60_000,
  });
}

export function useCurrentWorkspace(workspaceId: string | null) {
  return useQuery({
    queryKey: keys.workspace(workspaceId),
    queryFn: () =>
      request<{ workspace: Omit<Workspace, "role" | "organization_id">; role: Role }>(
        "/workspace",
      ).then((r) => ({ ...r.workspace, role: r.role }) as Workspace),
    enabled: Boolean(workspaceId),
    staleTime: 60_000,
  });
}

export function useOverview() {
  return useQuery({
    queryKey: keys.overview(ws()),
    queryFn: () =>
      request<{ counters: WorkspaceCounters }>("/overview").then((r) => r.counters),
    refetchInterval: 20_000,
  });
}

export function useUsage(days = 30) {
  return useQuery({
    queryKey: keys.usage(ws(), days),
    queryFn: () => request<UsageSummary>(`/usage?days=${days}`),
  });
}

export function useMissions() {
  return useQuery({
    queryKey: keys.missions(ws()),
    queryFn: () =>
      request<{ missions: Mission[] }>("/missions?limit=50").then((r) => r.missions),
    // A short poll keeps the list honest even when the user is not watching a
    // particular mission's stream.
    refetchInterval: (query) => {
      const missions = query.state.data as Mission[] | undefined;
      return missions?.some((m) => ACTIVE_STATUSES.includes(m.status)) ? 6_000 : 30_000;
    },
  });
}

export interface MissionDetail {
  mission: Mission;
  pending_approval?: {
    id: string;
    interrupt_id: string;
    kind: string;
    prompt: string;
    created_at: string;
  };
}

export function useMission(id: string, options?: Partial<UseQueryOptions<MissionDetail>>) {
  return useQuery({
    queryKey: keys.mission(ws(), id),
    queryFn: () => request<MissionDetail>(`/missions/${id}`),
    ...options,
  });
}

export function useMissionEvents(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.missionEvents(ws(), id),
    queryFn: () =>
      request<{ events: AgentEvent[] }>(`/missions/${id}/events?limit=500`).then(
        (r) => r.events,
      ),
    enabled,
  });
}

export function useMissionEvidence(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.missionEvidence(ws(), id),
    queryFn: () =>
      request<{ evidence: Evidence[] }>(`/missions/${id}/evidence`).then((r) => r.evidence),
    enabled,
  });
}

export function useMissionClaims(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.missionClaims(ws(), id),
    queryFn: () => request<{ claims: Claim[] }>(`/missions/${id}/claims`).then((r) => r.claims),
    enabled,
  });
}

export function useMissionReports(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.missionReports(ws(), id),
    queryFn: () =>
      request<{ reports: Report[] }>(`/missions/${id}/reports`).then((r) => r.reports),
    enabled,
  });
}

export function useMissionArtifacts(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.missionArtifacts(ws(), id),
    queryFn: () =>
      request<{ artifacts: Artifact[] }>(`/missions/${id}/artifacts`).then((r) => r.artifacts),
    enabled,
  });
}

export function useMissionAgentRuns(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.missionAgents(ws(), id),
    queryFn: () =>
      request<{ agent_runs: AgentRun[] }>(`/missions/${id}/agent-runs`).then(
        (r) => r.agent_runs,
      ),
    enabled,
  });
}

export function useMissionToolCalls(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.missionTools(ws(), id),
    queryFn: () =>
      request<{ tool_calls: ToolCall[] }>(`/missions/${id}/tool-calls`).then(
        (r) => r.tool_calls,
      ),
    enabled,
  });
}

export function useMissionRetrievals(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.missionRetrievals(ws(), id),
    queryFn: () =>
      request<{ retrieval_runs: RetrievalRun[] }>(`/missions/${id}/retrievals`).then(
        (r) => r.retrieval_runs,
      ),
    enabled,
    retry: false,
  });
}

export interface CreateMissionInput {
  objective: string;
  title?: string;
  document_ids?: string[];
  allow_external_research?: boolean;
}

export function useCreateMission() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateMissionInput) =>
      request<Mission>("/missions", {
        method: "POST",
        body: input,
        // Lets a retried submission after a dropped connection return the
        // original mission rather than starting a second run.
        headers: { "Idempotency-Key": crypto.randomUUID() },
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: keys.missions(ws()) });
      void client.invalidateQueries({ queryKey: keys.overview(ws()) });
    },
  });
}

export function useCancelMission() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => request<Mission>(`/missions/${id}/cancel`, { method: "POST" }),
    onSuccess: (_data, id) => {
      void client.invalidateQueries({ queryKey: keys.mission(ws(), id) });
      void client.invalidateQueries({ queryKey: keys.missions(ws()) });
    },
  });
}

export function useDecideApproval() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: {
      missionId: string;
      decision: "approve" | "reject" | "edit";
      note?: string;
      edited_args?: Record<string, unknown>;
    }) =>
      request<void>(`/missions/${input.missionId}/approval`, {
        method: "POST",
        body: {
          decision: input.decision,
          note: input.note ?? "",
          edited_args: input.edited_args ?? null,
        },
      }),
    onSuccess: (_data, input) => {
      void client.invalidateQueries({ queryKey: keys.mission(ws(), input.missionId) });
      void client.invalidateQueries({ queryKey: keys.overview(ws()) });
    },
  });
}

export function useDocuments() {
  return useQuery({
    queryKey: keys.documents(ws()),
    queryFn: () =>
      request<{ documents: KnowledgeDocument[]; total: number }>("/documents?limit=200"),
    // Indexing is asynchronous, so the list polls while anything is still
    // in flight and settles once everything is terminal.
    refetchInterval: (query) => {
      const data = query.state.data as { documents: KnowledgeDocument[] } | undefined;
      const pending = data?.documents.some(
        (d) =>
          d.latest_version &&
          !["indexed", "failed"].includes(d.latest_version.status),
      );
      return pending ? 3_000 : false;
    },
  });
}

export function useDocument(id: string) {
  return useQuery({
    queryKey: keys.document(ws(), id),
    queryFn: () =>
      request<{ document: KnowledgeDocument; versions: KnowledgeDocument["latest_version"][] }>(
        `/documents/${id}`,
      ),
  });
}

export function useDocumentStats() {
  return useQuery({
    queryKey: keys.documentStats(ws()),
    queryFn: () =>
      request<{
        stats: Record<string, number>;
        accepted_formats: string[];
        max_upload_bytes: number;
      }>("/documents/stats"),
  });
}

export function useUploadDocument() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: async (file: File) => {
      const form = new FormData();
      form.append("file", file);
      return request<{ document: KnowledgeDocument; duplicate: boolean }>(
        "/uploads/documents",
        { method: "POST", body: form },
      );
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: keys.documents(ws()) });
      void client.invalidateQueries({ queryKey: keys.documentStats(ws()) });
    },
  });
}

export function useReindexDocument() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => request<void>(`/documents/${id}/reindex`, { method: "POST" }),
    onSuccess: () => void client.invalidateQueries({ queryKey: keys.documents(ws()) }),
  });
}

export function useDeleteDocument() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => request<void>(`/documents/${id}`, { method: "DELETE" }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: keys.documents(ws()) });
      void client.invalidateQueries({ queryKey: keys.documentStats(ws()) });
    },
  });
}

export function useReports() {
  return useQuery({
    queryKey: keys.reports(ws()),
    queryFn: () =>
      request<{ reports: Report[]; total: number }>("/reports?limit=50").then((r) => r.reports),
  });
}

export function useReport(id: string) {
  return useQuery({
    queryKey: keys.report(ws(), id),
    queryFn: () => request<Report>(`/reports/${id}`),
  });
}

export function useArtifacts() {
  return useQuery({
    queryKey: keys.artifacts(ws()),
    queryFn: () =>
      request<{ artifacts: Artifact[]; total: number }>("/artifacts?limit=100").then(
        (r) => r.artifacts,
      ),
  });
}

export function useToolInventory() {
  return useQuery({
    queryKey: keys.toolInventory(ws()),
    queryFn: () => request<ToolInventory>("/tools"),
    retry: false,
    staleTime: 60_000,
  });
}

export function useMCPServers() {
  return useQuery({
    queryKey: keys.mcpServers(ws()),
    queryFn: () => request<{ servers: MCPServer[] }>("/integrations/mcp").then((r) => r.servers),
  });
}

export function useCreateMCPServer() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: {
      name: string;
      url: string;
      transport: string;
      headers?: Record<string, string>;
      allowed_tools?: string[];
    }) => request<MCPServer>("/integrations/mcp", { method: "POST", body: input }),
    onSuccess: () => void client.invalidateQueries({ queryKey: keys.mcpServers(ws()) }),
  });
}

export function useProbeMCPServer() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) =>
      request<MCPServer>(`/integrations/mcp/${id}/probe`, { method: "POST" }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: keys.mcpServers(ws()) });
      void client.invalidateQueries({ queryKey: keys.toolInventory(ws()) });
    },
  });
}

export function useDeleteMCPServer() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => request<void>(`/integrations/mcp/${id}`, { method: "DELETE" }),
    onSuccess: () => void client.invalidateQueries({ queryKey: keys.mcpServers(ws()) }),
  });
}

export function useUpdateMCPServer() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { id: string; enabled?: boolean }) =>
      request<MCPServer>(`/integrations/mcp/${input.id}`, {
        method: "PATCH",
        body: { enabled: input.enabled ?? null, url: null, headers: null, allowed_tools: null },
      }),
    onSuccess: () => void client.invalidateQueries({ queryKey: keys.mcpServers(ws()) }),
  });
}

export function useSystemStatus(enabled = true) {
  return useQuery({
    queryKey: keys.systemStatus(ws()),
    queryFn: () => request<SystemStatus>("/diagnostics/system"),
    enabled,
    refetchInterval: 30_000,
    retry: false,
  });
}

export function useWorkspaceRetrievals(enabled = true) {
  return useQuery({
    queryKey: keys.diagnostics(ws()),
    queryFn: () =>
      request<{ retrieval_runs: RetrievalRun[] }>("/diagnostics/retrievals?limit=40").then(
        (r) => r.retrieval_runs,
      ),
    enabled,
    retry: false,
  });
}

export function useEvaluations(enabled = true) {
  return useQuery({
    queryKey: keys.evaluations(ws()),
    queryFn: () => request<{ runs: EvaluationRun[] }>("/evaluations").then((r) => r.runs),
    enabled,
    retry: false,
  });
}

export function useEvaluation(id: string, enabled = true) {
  return useQuery({
    queryKey: keys.evaluation(ws(), id),
    queryFn: () => request<EvaluationRun>(`/evaluations/${id}`),
    enabled,
    retry: false,
  });
}

export function useAuditLog(enabled = true) {
  return useQuery({
    queryKey: keys.auditLog(ws()),
    queryFn: () =>
      request<{ entries: AuditEntry[]; next_cursor: string | null }>("/audit-log?limit=100").then(
        (r) => r.entries,
      ),
    enabled,
    retry: false,
  });
}

export function useInviteMember() {
  return useMutation({
    mutationFn: (input: { organizationId: string; email: string; role: Role }) =>
      request<void>(`/organizations/${input.organizationId}/members`, {
        method: "POST",
        workspace: false,
        body: { email: input.email, role: input.role },
      }),
  });
}

export function useUpdateWorkspaceSettings() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (settings: {
      allow_external_research: boolean;
      require_approval_for_external: boolean;
      enabled_tools?: string[];
    }) => request<{ workspace: Workspace }>("/workspace", { method: "PATCH", body: settings }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ["workspace"] });
      void client.invalidateQueries({ queryKey: keys.organizations });
    },
  });
}

export function useCreateWorkspace() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { organizationId: string; name: string; slug: string }) =>
      request<Workspace>(`/organizations/${input.organizationId}/workspaces`, {
        method: "POST",
        workspace: false,
        body: { name: input.name, slug: input.slug, settings: null },
      }),
    onSuccess: () => void client.invalidateQueries({ queryKey: keys.organizations }),
  });
}
