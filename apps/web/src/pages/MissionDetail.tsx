import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useParams } from "react-router-dom";

import { download } from "../api/client";
import {
  ACTIVE_STATUSES,
  useCancelMission,
  useDecideApproval,
  useMission,
  useMissionAgentRuns,
  useMissionArtifacts,
  useMissionClaims,
  useMissionEvents,
  useMissionEvidence,
  useMissionReports,
  useMissionRetrievals,
  useMissionToolCalls,
} from "../api/hooks";
import type { Evidence } from "../api/types";
import { useMissionStream } from "../api/useMissionStream";
import { Icon } from "../components/Icon";
import { Markdown } from "../components/Markdown";
import { MissionStatusBadge, VerdictBadge } from "../components/status";
import { PlanView, Timeline } from "../components/Timeline";
import {
  Badge,
  Card,
  CardHeader,
  ConfirmDialog,
  Empty,
  ErrorBlock,
  LoadingBlock,
  Tabs,
} from "../components/ui";
import { useAuth } from "../providers/AuthProvider";
import { useToast } from "../providers/ToastProvider";
import {
  formatBytes,
  formatDateTime,
  formatDuration,
  formatLatency,
  formatScore,
} from "../utils/format";
import { RetrievalRunView } from "./Diagnostics";

type Tab =
  | "activity"
  | "plan"
  | "evidence"
  | "verification"
  | "report"
  | "files"
  | "agents"
  | "tools"
  | "retrieval";

export function MissionDetail() {
  const { missionId = "" } = useParams();
  const { t, i18n } = useTranslation();
  const { workspace } = useAuth();
  const { notify, notifyError } = useToast();
  const isAdmin = workspace?.role === "admin" || workspace?.role === "owner";

  const [tab, setTab] = useState<Tab>("activity");
  const [confirmCancel, setConfirmCancel] = useState(false);

  const detail = useMission(missionId, {
    // Polled while the mission is live: the stream carries events, but status
    // transitions and approvals are control-plane state.
    refetchInterval: (query) => {
      const data = query.state.data;
      return data && ACTIVE_STATUSES.includes(data.mission.status) ? 5_000 : false;
    },
  });
  const mission = detail.data?.mission;
  const pendingApproval = detail.data?.pending_approval;

  const seedEvents = useMissionEvents(missionId, Boolean(mission));
  const { events, state: streamState } = useMissionStream({
    missionId,
    seed: seedEvents.data,
    status: mission?.status,
  });

  const evidence = useMissionEvidence(missionId, tab === "evidence" || tab === "verification");
  const claims = useMissionClaims(missionId, tab === "verification");
  const reports = useMissionReports(missionId, tab === "report");
  const artifacts = useMissionArtifacts(missionId, tab === "files" || tab === "report");
  const agentRuns = useMissionAgentRuns(missionId, tab === "agents");
  const toolCalls = useMissionToolCalls(missionId, tab === "tools");
  const retrievals = useMissionRetrievals(missionId, tab === "retrieval" && isAdmin);

  const cancel = useCancelMission();
  const decide = useDecideApproval();

  if (detail.isLoading) return <LoadingBlock rows={6} />;
  if (detail.isError || !mission) {
    return <ErrorBlock message={t("errors.notFoundBody")} onRetry={() => void detail.refetch()} />;
  }

  const isActive = ACTIVE_STATUSES.includes(mission.status);

  const tabs: { id: Tab; label: string; count?: number }[] = [
    { id: "activity", label: t("mission.tabs.activity"), count: events.length },
    { id: "plan", label: t("mission.tabs.plan") },
    { id: "evidence", label: t("mission.tabs.evidence"), count: evidence.data?.length },
    { id: "verification", label: t("mission.tabs.verification"), count: claims.data?.length },
    { id: "report", label: t("mission.tabs.report"), count: reports.data?.length },
    { id: "files", label: t("mission.tabs.files"), count: artifacts.data?.length },
    { id: "agents", label: t("mission.tabs.agents") },
    { id: "tools", label: t("mission.tabs.tools") },
    ...(isAdmin ? [{ id: "retrieval" as Tab, label: t("mission.tabs.retrieval") }] : []),
  ];

  const onDecide = async (decision: "approve" | "reject") => {
    try {
      await decide.mutateAsync({ missionId, decision });
      notify(decision === "approve" ? t("approvals.approved") : t("approvals.rejected"), {
        kind: "success",
      });
    } catch (error) {
      notifyError(error, t("errors.generic"));
    }
  };

  return (
    <>
      <div className="page-header">
        <div style={{ minWidth: 0 }}>
          <div className="row" style={{ gap: "var(--space-3)", marginBottom: 6 }}>
            <Link to="/missions" className="btn btn--ghost btn--sm">
              <Icon name="chevronRight" size={14} style={{ transform: "rotate(180deg)" }} />
              {t("nav.missions")}
            </Link>
            <MissionStatusBadge status={mission.status} />
            {isActive && (
              <Badge tone={streamState === "open" ? "success" : "warning"} live={streamState === "open"}>
                {streamState === "open"
                  ? t("mission.live")
                  : streamState === "error"
                    ? t("mission.reconnecting")
                    : t("mission.streamClosed")}
              </Badge>
            )}
          </div>
          <h1>{mission.title}</h1>
          <p>{mission.objective}</p>
          <div className="row row--wrap xs subtle" style={{ gap: "var(--space-4)", marginTop: 8 }}>
            <span>
              {t("mission.created")}: {formatDateTime(mission.created_at, i18n.language)}
            </span>
            <span>
              {t("mission.duration")}:{" "}
              {formatDuration(mission.started_at ?? mission.created_at, mission.finished_at)}
            </span>
            {mission.policy.allow_external_research && (
              <span>{t("mission.externalResearch")}</span>
            )}
            {mission.policy.document_count > 0 && (
              <span>{t("mission.scopeSelected", { count: mission.policy.document_count })}</span>
            )}
          </div>
          {mission.status_detail && (
            <div className="panel" style={{ marginTop: "var(--space-3)", maxWidth: "72ch" }}>
              <div className="row" style={{ gap: "var(--space-2)" }}>
                <Icon name="info" size={15} className="subtle" />
                <span className="small muted">{mission.status_detail}</span>
              </div>
            </div>
          )}
        </div>
        <div className="page-header__actions">
          {isActive && (
            <button
              type="button"
              className="btn btn--secondary"
              onClick={() => setConfirmCancel(true)}
              disabled={cancel.isPending}
            >
              <Icon name="stop" size={15} />
              {t("mission.cancel")}
            </button>
          )}
        </div>
      </div>

      {pendingApproval && (
        <Card
          interactive
          style={{ marginBottom: "var(--space-5)", borderColor: "var(--warning)" }}
        >
          <CardHeader icon="approval" title={t("events.approval.required")} />
          <div className="card__body stack">
            <p className="mt-0">{pendingApproval.prompt}</p>
            <div className="row row--wrap">
              <button
                type="button"
                className="btn"
                onClick={() => void onDecide("approve")}
                disabled={decide.isPending}
              >
                {decide.isPending && <span className="spinner" />}
                {t("approvals.approve")}
              </button>
              <button
                type="button"
                className="btn btn--secondary"
                onClick={() => void onDecide("reject")}
                disabled={decide.isPending}
              >
                {t("approvals.reject")}
              </button>
              <span className="xs subtle">
                {t("approvals.requestedAt")}:{" "}
                {formatDateTime(pendingApproval.created_at, i18n.language)}
              </span>
            </div>
          </div>
        </Card>
      )}

      <Card>
        <div className="card__header" style={{ padding: 0 }}>
          <Tabs<Tab> tabs={tabs} active={tab} onChange={setTab} />
        </div>

        <div className="card__body">
          {tab === "activity" &&
            (events.length === 0 ? (
              <Empty icon="clock" title={t("mission.noEvents")} body={t("mission.noEventsBody")} />
            ) : (
              <Timeline events={events} />
            ))}

          {tab === "plan" && <PlanView events={events} />}

          {tab === "evidence" &&
            (evidence.isLoading ? (
              <LoadingBlock />
            ) : (evidence.data ?? []).length === 0 ? (
              <Empty
                icon="database"
                title={t("mission.noEvidence")}
                body={t("mission.noEvidenceBody")}
              />
            ) : (
              <div>
                {(evidence.data ?? []).map((item) => (
                  <EvidenceCard key={item.id} evidence={item} />
                ))}
              </div>
            ))}

          {tab === "verification" &&
            (claims.isLoading ? (
              <LoadingBlock />
            ) : (claims.data ?? []).length === 0 ? (
              <Empty
                icon="approval"
                title={t("mission.noClaims")}
                body={t("mission.noClaimsBody")}
              />
            ) : (
              <div className="stack">
                {(claims.data ?? []).map((claim) => {
                  const cited = (evidence.data ?? []).filter((item) =>
                    claim.evidence_ids.includes(item.id),
                  );
                  return (
                    <div key={claim.id} className="panel stack stack--tight">
                      <div className="row row--between row--top" style={{ gap: "var(--space-3)" }}>
                        <strong style={{ fontWeight: 550 }}>{claim.text}</strong>
                        <VerdictBadge state={claim.state} />
                      </div>
                      {claim.rationale && (
                        <p className="small muted mt-0" style={{ marginBottom: 0 }}>
                          {claim.rationale}
                        </p>
                      )}
                      <div className="row row--wrap xs subtle">
                        <span>
                          {t("mission.importance")}: {claim.importance}
                        </span>
                        {typeof claim.confidence === "number" && (
                          <span>
                            {t("mission.confidence")}: {Math.round(claim.confidence * 100)}%
                          </span>
                        )}
                        <span>
                          {t("mission.citedEvidence")}: {claim.evidence_ids.length}
                        </span>
                      </div>
                      {cited.length > 0 && (
                        <div style={{ marginTop: "var(--space-2)" }}>
                          {cited.map((item) => (
                            <EvidenceCard key={item.id} evidence={item} compact />
                          ))}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            ))}

          {tab === "report" &&
            (reports.isLoading ? (
              <LoadingBlock />
            ) : (reports.data ?? []).length === 0 ? (
              <Empty icon="report" title={t("mission.noReport")} body={t("mission.noReportBody")} />
            ) : (
              <div className="stack stack--loose">
                {(reports.data ?? []).map((report) => (
                  <div key={report.id}>
                    <div className="row row--between row--wrap" style={{ marginBottom: "var(--space-4)" }}>
                      <div>
                        <h2 style={{ fontSize: "var(--text-lg)" }}>{report.title}</h2>
                        <span className="xs subtle">
                          {report.kind.replace(/_/g, " ")} ·{" "}
                          {formatDateTime(report.created_at, i18n.language)}
                        </span>
                      </div>
                      <div className="row" style={{ gap: "var(--space-2)" }}>
                        {(artifacts.data ?? [])
                          .filter((artifact) => artifact.report_id === report.id)
                          .map((artifact) => (
                            <button
                              key={artifact.id}
                              type="button"
                              className="btn btn--secondary btn--sm"
                              onClick={() =>
                                void download(
                                  `/artifacts/${artifact.id}/download`,
                                  artifact.filename,
                                ).catch((error) => notifyError(error, t("errors.generic")))
                              }
                            >
                              <Icon name="download" size={14} />
                              {artifact.filename.split(".").pop()?.toUpperCase()}
                            </button>
                          ))}
                      </div>
                    </div>
                    <Markdown>{report.body_markdown}</Markdown>
                  </div>
                ))}
              </div>
            ))}

          {tab === "files" &&
            (artifacts.isLoading ? (
              <LoadingBlock />
            ) : (artifacts.data ?? []).length === 0 ? (
              <Empty icon="file" title={t("mission.noFiles")} body={t("artifacts.emptyBody")} />
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>{t("artifacts.filename")}</th>
                      <th>{t("artifacts.type")}</th>
                      <th className="num">{t("artifacts.size")}</th>
                      <th aria-label={t("common.download")} />
                    </tr>
                  </thead>
                  <tbody>
                    {(artifacts.data ?? []).map((artifact) => (
                      <tr key={artifact.id}>
                        <td style={{ fontWeight: 550 }}>{artifact.filename}</td>
                        <td className="small muted">{artifact.mime_type}</td>
                        <td className="num small muted">
                          {formatBytes(artifact.size_bytes, i18n.language)}
                        </td>
                        <td>
                          <button
                            type="button"
                            className="btn btn--secondary btn--sm"
                            onClick={() =>
                              void download(
                                `/artifacts/${artifact.id}/download`,
                                artifact.filename,
                              ).catch((error) => notifyError(error, t("errors.generic")))
                            }
                          >
                            <Icon name="download" size={14} />
                            {t("common.download")}
                          </button>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ))}

          {tab === "agents" &&
            (agentRuns.isLoading ? (
              <LoadingBlock />
            ) : (agentRuns.data ?? []).length === 0 ? (
              <Empty icon="agent" title={t("mission.noAgents")} body={t("mission.noEventsBody")} />
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>{t("tools.specialists")}</th>
                      <th>{t("diagnostics.status")}</th>
                      <th>{t("mission.duration")}</th>
                      <th>{t("mission.objectiveLabel")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(agentRuns.data ?? []).map((run) => (
                      <tr key={run.id}>
                        <td>
                          <strong>{run.agent_name}</strong>
                          <div className="xs subtle">
                            {run.agent_kind === "supervisor"
                              ? t("mission.agentSupervisor")
                              : t("mission.agentSub")}
                          </div>
                        </td>
                        <td>
                          <Badge tone={run.status === "completed" ? "success" : "info"}>
                            {run.status}
                          </Badge>
                        </td>
                        <td className="small muted nums">
                          {formatDuration(run.started_at, run.finished_at)}
                        </td>
                        <td className="small muted">{run.task ?? "—"}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ))}

          {tab === "tools" &&
            (toolCalls.isLoading ? (
              <LoadingBlock />
            ) : (toolCalls.data ?? []).length === 0 ? (
              <Empty icon="tool" title={t("mission.noTools")} body={t("mission.noEventsBody")} />
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>{t("tools.toolName")}</th>
                      <th>{t("tools.source")}</th>
                      <th>{t("diagnostics.status")}</th>
                      <th className="num">{t("mission.toolDuration")}</th>
                      <th>{t("approvals.arguments")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(toolCalls.data ?? []).map((call) => (
                      <tr key={call.id}>
                        <td className="mono">{call.tool_name}</td>
                        <td className="small muted">{call.source}</td>
                        <td>
                          <Badge tone={call.status === "failed" ? "danger" : "success"}>
                            {call.status}
                          </Badge>
                        </td>
                        <td className="num small muted">{formatLatency(call.duration_ms)}</td>
                        <td className="xs muted mono" style={{ maxWidth: "40ch" }}>
                          {call.arguments ? JSON.stringify(call.arguments).slice(0, 160) : "—"}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ))}

          {tab === "retrieval" &&
            (retrievals.isLoading ? (
              <LoadingBlock />
            ) : (retrievals.data ?? []).length === 0 ? (
              <Empty
                icon="diagnostics"
                title={t("mission.noRetrieval")}
                body={t("diagnostics.emptyBody")}
              />
            ) : (
              <div className="stack stack--loose">
                {(retrievals.data ?? []).map((run) => (
                  <RetrievalRunView key={run.id} run={run} />
                ))}
              </div>
            ))}
        </div>
      </Card>

      {confirmCancel && (
        <ConfirmDialog
          title={t("mission.cancelConfirm")}
          body={t("mission.cancelConfirmBody")}
          confirmLabel={t("mission.cancel")}
          danger
          busy={cancel.isPending}
          onCancel={() => setConfirmCancel(false)}
          onConfirm={() => {
            cancel.mutate(missionId, {
              onSuccess: () => setConfirmCancel(false),
              onError: (error) => notifyError(error, t("errors.generic")),
            });
          }}
        />
      )}
    </>
  );
}

/**
 * One citable passage.
 *
 * Collapsed by default and expandable in place: a mission can gather fifty of
 * these, and the point of the panel is to let a reader verify a specific claim,
 * not to read the corpus.
 */
function EvidenceCard({ evidence, compact = false }: { evidence: Evidence; compact?: boolean }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);

  const locator = [
    evidence.section,
    evidence.page_start
      ? evidence.page_end && evidence.page_end !== evidence.page_start
        ? t("mission.pages", { from: evidence.page_start, to: evidence.page_end })
        : t("mission.page", { page: evidence.page_start })
      : null,
  ]
    .filter(Boolean)
    .join(" · ");

  return (
    <div className="evidence" data-open={open}>
      <button
        type="button"
        className="evidence__head"
        onClick={() => setOpen((value) => !value)}
        aria-expanded={open}
      >
        <Icon name="chevronRight" size={14} className="evidence__chevron" />
        <span className="evidence__source">
          <strong>{evidence.filename || evidence.title || evidence.url}</strong>
          <span>
            {locator || (evidence.url ? new URL(evidence.url).hostname : "")}
            {typeof evidence.retrieval_score === "number" &&
              ` · ${t("mission.score")} ${formatScore(evidence.retrieval_score)}`}
          </span>
        </span>
        <Badge tone={evidence.source_kind === "external" ? "warning" : "primary"}>
          {evidence.source_kind === "external"
            ? t("mission.sourceExternal")
            : t("mission.sourceInternal")}
        </Badge>
      </button>
      {open && (
        <>
          <div className="evidence__excerpt">{evidence.excerpt}</div>
          {!compact && evidence.document_id && (
            <div style={{ padding: "0 var(--space-4) var(--space-4)" }}>
              <Link
                to={`/knowledge/${evidence.document_id}`}
                className="btn btn--ghost btn--sm"
                style={{ paddingLeft: 0 }}
              >
                <Icon name="link" size={14} />
                {t("mission.openDocument")}
              </Link>
            </div>
          )}
          {evidence.url && (
            <div style={{ padding: "0 var(--space-4) var(--space-4)" }}>
              <a
                href={evidence.url}
                target="_blank"
                rel="noopener noreferrer"
                className="btn btn--ghost btn--sm"
                style={{ paddingLeft: 0 }}
              >
                <Icon name="link" size={14} />
                {evidence.url}
              </a>
            </div>
          )}
        </>
      )}
    </div>
  );
}
