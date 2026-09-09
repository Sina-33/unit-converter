import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import {
  useDocumentStats,
  useMissions,
  useOverview,
  useReports,
  useSystemStatus,
} from "../api/hooks";
import { Icon } from "../components/Icon";
import { MissionStatusBadge } from "../components/status";
import { Card, CardHeader, Empty, LoadingBlock, Metric, PageHeader } from "../components/ui";
import { useAuth } from "../providers/AuthProvider";
import { formatBytes, formatNumber, formatRelative } from "../utils/format";

export function Dashboard() {
  const { t, i18n } = useTranslation();
  const { workspace } = useAuth();
  const overview = useOverview();
  const missions = useMissions();
  const stats = useDocumentStats();
  const reports = useReports();
  const isAdmin = workspace?.role === "admin" || workspace?.role === "owner";
  const system = useSystemStatus(isAdmin);

  const counters = overview.data;
  const locale = i18n.language;
  const recent = (missions.data ?? []).slice(0, 6);
  const pending = counters?.pending_approvals ?? 0;

  return (
    <>
      <PageHeader
        title={t("dashboard.title")}
        description={t("dashboard.subtitle")}
        actions={
          <Link to="/missions/new" className="btn">
            <Icon name="plus" size={16} />
            {t("dashboard.startMission")}
          </Link>
        }
      />

      {pending > 0 && (
        <Card
          className="card--interactive"
          interactive
          style={{ marginBottom: "var(--space-5)", borderColor: "var(--warning)" }}
        >
          <div className="card__body row row--wrap" style={{ gap: "var(--space-4)" }}>
            <Icon name="approval" size={22} style={{ color: "var(--warning)" }} />
            <div className="grow">
              <strong>{t("dashboard.approvalsWaiting", { count: pending })}</strong>
              <p className="muted small mt-0" style={{ marginBottom: 0 }}>
                {t("approvals.subtitle")}
              </p>
            </div>
            <Link to="/approvals" className="btn btn--secondary btn--sm">
              {t("dashboard.reviewNow")}
            </Link>
          </div>
        </Card>
      )}

      <div className="grid grid--metrics" style={{ marginBottom: "var(--space-6)" }}>
        <Metric
          label={t("dashboard.activeMissions")}
          value={counters ? formatNumber(counters.missions_active, locale) : "—"}
          meta={
            counters
              ? `${formatNumber(counters.missions_total, locale)} ${t("common.of")} ${t("nav.missions").toLowerCase()}`
              : undefined
          }
          tone={counters && counters.missions_active > 0 ? "success" : "default"}
        />
        <Metric
          label={t("dashboard.completedMissions")}
          value={counters ? formatNumber(counters.missions_completed, locale) : "—"}
        />
        <Metric
          label={t("dashboard.pendingApprovals")}
          value={counters ? formatNumber(counters.pending_approvals, locale) : "—"}
          tone={pending > 0 ? "warning" : "default"}
        />
        <Metric
          label={t("dashboard.documents")}
          value={counters ? formatNumber(counters.documents, locale) : "—"}
          meta={
            counters
              ? `${formatNumber(counters.indexed_chunks, locale)} ${t("dashboard.indexedChunks").toLowerCase()}`
              : undefined
          }
        />
        <Metric
          label={t("dashboard.evidence")}
          value={counters ? formatNumber(counters.evidence_records, locale) : "—"}
          meta={
            counters
              ? `${formatNumber(counters.retrieval_rounds, locale)} ${t("dashboard.retrievalRounds").toLowerCase()}`
              : undefined
          }
        />
        <Metric
          label={t("dashboard.artifacts")}
          value={counters ? formatNumber(counters.artifacts, locale) : "—"}
          meta={
            counters
              ? `${formatNumber(counters.reports, locale)} ${t("dashboard.reports").toLowerCase()}`
              : undefined
          }
        />
      </div>

      <div className="grid grid--split">
        <Card>
          <CardHeader
            icon="mission"
            title={t("dashboard.recentMissions")}
            actions={
              <Link to="/missions" className="btn btn--ghost btn--sm">
                {t("dashboard.viewAll")}
              </Link>
            }
          />
          {missions.isLoading ? (
            <LoadingBlock rows={4} />
          ) : recent.length === 0 ? (
            <Empty
              icon="mission"
              title={t("dashboard.noMissions")}
              body={t("dashboard.noMissionsBody")}
              action={
                <Link to="/missions/new" className="btn btn--sm">
                  {t("dashboard.startMission")}
                </Link>
              }
            />
          ) : (
            <div className="card__body card__body--flush">
              {recent.map((mission) => (
                <Link
                  key={mission.id}
                  to={`/missions/${mission.id}`}
                  className="list-item"
                  style={{ textDecoration: "none", color: "inherit" }}
                >
                  <div className="list-item__main">
                    <div className="list-item__title">{mission.title}</div>
                    <div className="list-item__meta">
                      <span>{formatRelative(mission.created_at, t)}</span>
                      {mission.policy.document_count > 0 && (
                        <span>
                          {t("mission.scopeSelected", { count: mission.policy.document_count })}
                        </span>
                      )}
                      {mission.policy.allow_external_research && (
                        <span>{t("mission.externalResearch")}</span>
                      )}
                    </div>
                  </div>
                  <MissionStatusBadge status={mission.status} />
                </Link>
              ))}
            </div>
          )}
        </Card>

        <div className="stack">
          <Card>
            <CardHeader icon="knowledge" title={t("dashboard.knowledgeHealth")} />
            <div className="card__body stack stack--tight">
              {stats.isLoading ? (
                <LoadingBlock rows={3} />
              ) : (
                <>
                  <StatRow
                    label={t("knowledge.indexed")}
                    value={formatNumber(stats.data?.stats.indexed ?? 0, locale)}
                  />
                  <StatRow
                    label={t("knowledge.processing")}
                    value={formatNumber(stats.data?.stats.processing ?? 0, locale)}
                  />
                  <StatRow
                    label={t("knowledge.failed")}
                    value={formatNumber(stats.data?.stats.failed ?? 0, locale)}
                    tone={stats.data?.stats.failed ? "danger" : undefined}
                  />
                  <StatRow
                    label={t("knowledge.chunks")}
                    value={formatNumber(stats.data?.stats.chunks ?? 0, locale)}
                  />
                  <StatRow
                    label={t("knowledge.storage")}
                    value={formatBytes(stats.data?.stats.bytes ?? 0, locale)}
                  />
                  <Link
                    to="/knowledge"
                    className="btn btn--secondary btn--sm btn--block"
                    style={{ marginTop: "var(--space-2)" }}
                  >
                    {t("nav.knowledge")}
                  </Link>
                </>
              )}
            </div>
          </Card>

          <Card>
            <CardHeader icon="report" title={t("nav.reports")} />
            {reports.isLoading ? (
              <LoadingBlock rows={2} />
            ) : (reports.data ?? []).length === 0 ? (
              <div className="card__body">
                <p className="muted small mt-0" style={{ marginBottom: 0 }}>
                  {t("reports.emptyBody")}
                </p>
              </div>
            ) : (
              <div className="card__body card__body--flush">
                {(reports.data ?? []).slice(0, 4).map((report) => (
                  <Link
                    key={report.id}
                    to={`/reports/${report.id}`}
                    className="list-item"
                    style={{ textDecoration: "none", color: "inherit" }}
                  >
                    <div className="list-item__main">
                      <div className="list-item__title">{report.title}</div>
                      <div className="list-item__meta">
                        <span>{report.kind.replace(/_/g, " ")}</span>
                        <span>{formatRelative(report.created_at, t)}</span>
                      </div>
                    </div>
                    <Icon name="chevronRight" size={15} className="subtle" />
                  </Link>
                ))}
              </div>
            )}
          </Card>

          {isAdmin && system.data && (
            <Card>
              <CardHeader icon="shield" title={t("diagnostics.system")} />
              <div className="card__body stack stack--tight">
                {system.data.components.map((component) => (
                  <StatRow
                    key={component.name}
                    label={component.name.replace(/_/g, " ")}
                    value={component.status}
                    tone={
                      component.status === "ok"
                        ? "success"
                        : component.status === "disabled"
                          ? undefined
                          : "danger"
                    }
                  />
                ))}
                <Link
                  to="/diagnostics"
                  className="btn btn--secondary btn--sm btn--block"
                  style={{ marginTop: "var(--space-2)" }}
                >
                  {t("nav.diagnostics")}
                </Link>
              </div>
            </Card>
          )}
        </div>
      </div>
    </>
  );
}

function StatRow({
  label,
  value,
  tone,
}: {
  label: string;
  value: string;
  tone?: "success" | "danger";
}) {
  return (
    <div className="row row--between small">
      <span className="muted" style={{ textTransform: "capitalize" }}>
        {label}
      </span>
      <strong
        className="nums"
        style={{
          color:
            tone === "success" ? "var(--success)" : tone === "danger" ? "var(--danger)" : undefined,
        }}
      >
        {value}
      </strong>
    </div>
  );
}
