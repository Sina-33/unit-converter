import { useTranslation } from "react-i18next";
import { Link, useParams } from "react-router-dom";

import { useReport, useReports } from "../api/hooks";
import { Icon } from "../components/Icon";
import { Markdown } from "../components/Markdown";
import { Card, Empty, ErrorBlock, LoadingBlock, PageHeader } from "../components/ui";
import { formatDateTime } from "../utils/format";

export function Reports() {
  const { t, i18n } = useTranslation();
  const reports = useReports();

  return (
    <>
      <PageHeader title={t("reports.title")} description={t("reports.subtitle")} />
      <Card>
        {reports.isLoading ? (
          <LoadingBlock rows={4} />
        ) : (reports.data ?? []).length === 0 ? (
          <Empty icon="report" title={t("reports.empty")} body={t("reports.emptyBody")} />
        ) : (
          <div className="card__body card__body--flush">
            {(reports.data ?? []).map((report) => (
              <Link
                key={report.id}
                to={`/reports/${report.id}`}
                className="list-item"
                style={{ textDecoration: "none", color: "inherit" }}
              >
                <div className="list-item__main">
                  <div className="list-item__title">{report.title}</div>
                  <div className="list-item__meta">
                    <span style={{ textTransform: "capitalize" }}>{report.kind.replace(/_/g, " ")}</span>
                    <span>{formatDateTime(report.created_at, i18n.language)}</span>
                  </div>
                </div>
                <Icon name="chevronRight" size={15} className="subtle" />
              </Link>
            ))}
          </div>
        )}
      </Card>
    </>
  );
}

export function ReportDetail() {
  const { reportId = "" } = useParams();
  const { t, i18n } = useTranslation();
  const query = useReport(reportId);

  if (query.isLoading) return <LoadingBlock rows={6} />;
  if (query.isError || !query.data) {
    return <ErrorBlock message={t("errors.notFoundBody")} onRetry={() => void query.refetch()} />;
  }
  const report = query.data;

  return (
    <>
      <div className="page-header">
        <div>
          <Link to="/reports" className="btn btn--ghost btn--sm" style={{ marginBottom: 6 }}>
            <Icon name="chevronRight" size={14} style={{ transform: "rotate(180deg)" }} />
            {t("nav.reports")}
          </Link>
          <h1>{report.title}</h1>
          <p>
            {report.kind.replace(/_/g, " ")} · {formatDateTime(report.created_at, i18n.language)}
          </p>
        </div>
        <div className="page-header__actions">
          <Link to={`/missions/${report.mission_id}`} className="btn btn--secondary">
            {t("reports.openMission")}
          </Link>
        </div>
      </div>
      <Card>
        <div className="card__body">
          <Markdown>{report.body_markdown}</Markdown>
        </div>
      </Card>
    </>
  );
}
