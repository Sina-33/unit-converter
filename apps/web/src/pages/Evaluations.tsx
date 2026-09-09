import { useTranslation } from "react-i18next";
import { Link, useParams } from "react-router-dom";

import { useEvaluation, useEvaluations } from "../api/hooks";
import { Badge, Card, CardHeader, Empty, ErrorBlock, LoadingBlock, PageHeader } from "../components/ui";
import { useAuth } from "../providers/AuthProvider";
import { formatDateTime, formatScore } from "../utils/format";

export function Evaluations() {
  const { t, i18n } = useTranslation();
  const { workspace } = useAuth();
  const isAdmin = workspace?.role === "admin" || workspace?.role === "owner";
  const runs = useEvaluations(isAdmin);

  if (!isAdmin) {
    return (
      <>
        <PageHeader title={t("evaluations.title")} description={t("evaluations.subtitle")} />
        <Card>
          <div className="card__body">
            <ErrorBlock message={t("evaluations.restricted")} />
          </div>
        </Card>
      </>
    );
  }

  return (
    <>
      <PageHeader title={t("evaluations.title")} description={t("evaluations.subtitle")} />
      <Card>
        {runs.isLoading ? (
          <LoadingBlock rows={4} />
        ) : (runs.data ?? []).length === 0 ? (
          <Empty icon="evaluation" title={t("evaluations.empty")} body={t("evaluations.emptyBody")} />
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{t("evaluations.suite")}</th>
                  <th>{t("diagnostics.status")}</th>
                  <th className="num">{t("evaluations.passed")}</th>
                  <th className="num">{t("evaluations.failed")}</th>
                  <th className="num">{t("evaluations.total")}</th>
                  <th>{t("evaluations.started")}</th>
                  <th aria-label={t("common.open")} />
                </tr>
              </thead>
              <tbody>
                {(runs.data ?? []).map((run) => (
                  <tr key={run.id}>
                    <td style={{ fontWeight: 550 }}>{run.suite}</td>
                    <td>
                      <Badge tone={run.status === "completed" ? "success" : run.status === "failed" ? "danger" : "info"}>
                        {run.status}
                      </Badge>
                    </td>
                    <td className="num nums" style={{ color: "var(--success)" }}>
                      {run.passed}
                    </td>
                    <td className="num nums" style={{ color: run.failed > 0 ? "var(--danger)" : undefined }}>
                      {run.failed}
                    </td>
                    <td className="num nums">{run.total}</td>
                    <td className="small muted">{formatDateTime(run.started_at, i18n.language)}</td>
                    <td>
                      <Link to={`/evaluations/${run.id}`} className="btn btn--secondary btn--sm">
                        {t("evaluations.viewRun")}
                      </Link>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
    </>
  );
}

export function EvaluationDetail() {
  const { runId = "" } = useParams();
  const { t, i18n } = useTranslation();
  const { workspace } = useAuth();
  const isAdmin = workspace?.role === "admin" || workspace?.role === "owner";
  const query = useEvaluation(runId, isAdmin);

  if (query.isLoading) return <LoadingBlock rows={6} />;
  if (query.isError || !query.data) {
    return <ErrorBlock message={t("errors.notFoundBody")} onRetry={() => void query.refetch()} />;
  }
  const run = query.data;

  return (
    <>
      <PageHeader
        title={run.suite}
        description={`${formatDateTime(run.started_at, i18n.language)} · ${run.dataset_version}`}
      />

      <div className="grid grid--metrics" style={{ marginBottom: "var(--space-5)" }}>
        <div className="card metric">
          <div className="metric__label">{t("evaluations.passed")}</div>
          <div className="metric__value" style={{ color: "var(--success)" }}>
            {run.passed}
          </div>
        </div>
        <div className="card metric">
          <div className="metric__label">{t("evaluations.failed")}</div>
          <div className="metric__value" style={{ color: run.failed > 0 ? "var(--danger)" : undefined }}>
            {run.failed}
          </div>
        </div>
        <div className="card metric">
          <div className="metric__label">{t("evaluations.total")}</div>
          <div className="metric__value">{run.total}</div>
        </div>
      </div>

      {run.metrics && Object.keys(run.metrics).length > 0 && (
        <Card style={{ marginBottom: "var(--space-5)" }}>
          <CardHeader icon="evaluation" title={t("evaluations.metrics")} />
          <div className="card__body grid grid--metrics">
            {Object.entries(run.metrics).map(([key, value]) => (
              <div key={key}>
                <div className="xs muted" style={{ textTransform: "capitalize" }}>
                  {key.replace(/_/g, " ")}
                </div>
                <strong className="nums">{formatScore(Number(value), 3)}</strong>
              </div>
            ))}
          </div>
        </Card>
      )}

      <Card>
        <CardHeader icon="check" title={t("evaluations.case")} />
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>{t("evaluations.case")}</th>
                <th>{t("evaluations.category")}</th>
                <th>{t("diagnostics.status")}</th>
                <th className="num">{t("evaluations.score")}</th>
                <th>{t("evaluations.detail")}</th>
              </tr>
            </thead>
            <tbody>
              {(run.results ?? []).map((result) => (
                <tr key={result.case_id}>
                  <td className="mono small">{result.case_id}</td>
                  <td className="small muted">{result.category}</td>
                  <td>
                    <Badge tone={result.passed ? "success" : "danger"}>
                      {result.passed ? t("common.yes") : t("common.no")}
                    </Badge>
                  </td>
                  <td className="num nums">{formatScore(result.score)}</td>
                  <td className="small muted" style={{ maxWidth: "40ch" }}>
                    {result.detail ?? "—"}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Card>
    </>
  );
}
