import { useTranslation } from "react-i18next";

import { useSystemStatus, useWorkspaceRetrievals } from "../api/hooks";
import type { RetrievalRun } from "../api/types";
import { Icon } from "../components/Icon";
import { Card, CardHeader, Empty, ErrorBlock, LoadingBlock, PageHeader } from "../components/ui";
import { useAuth } from "../providers/AuthProvider";
import { formatDateTime, formatLatency, formatScore } from "../utils/format";

/**
 * RAG diagnostics.
 *
 * Everything here is read straight from `retrieval_runs` / `retrieval_results`:
 * the exact query the agent issued, how the planner rewrote it, what each index
 * returned, and what survived reciprocal-rank fusion. Nothing is reconstructed
 * or approximated — this is the pipeline's actual internal state, which is
 * what lets a reviewer confirm retrieval is real.
 */
export function Diagnostics() {
  const { t, i18n } = useTranslation();
  const { workspace } = useAuth();
  const isAdmin = workspace?.role === "admin" || workspace?.role === "owner";

  const system = useSystemStatus(isAdmin);
  const retrievals = useWorkspaceRetrievals(isAdmin);

  if (!isAdmin) {
    return (
      <>
        <PageHeader title={t("diagnostics.title")} description={t("diagnostics.subtitle")} />
        <Card>
          <div className="card__body">
            <ErrorBlock message={t("diagnostics.restricted")} />
          </div>
        </Card>
      </>
    );
  }

  return (
    <>
      <PageHeader title={t("diagnostics.title")} description={t("diagnostics.subtitle")} />

      <Card style={{ marginBottom: "var(--space-5)" }}>
        <CardHeader icon="shield" title={t("diagnostics.system")} />
        {system.isLoading ? (
          <LoadingBlock rows={4} />
        ) : system.isError || !system.data ? (
          <div className="card__body">
            <ErrorBlock message={t("errors.loadFailed")} onRetry={() => void system.refetch()} />
          </div>
        ) : (
          <>
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>{t("diagnostics.component")}</th>
                    <th>{t("diagnostics.status")}</th>
                    <th className="num">{t("diagnostics.latency")}</th>
                    <th>{t("mission.statusDetail")}</th>
                  </tr>
                </thead>
                <tbody>
                  {system.data.components.map((component) => (
                    <tr key={component.name}>
                      <td style={{ textTransform: "capitalize" }}>{component.name.replace(/_/g, " ")}</td>
                      <td>
                        <span
                          className={`badge ${
                            component.status === "ok"
                              ? "badge--success"
                              : component.status === "disabled"
                                ? ""
                                : "badge--danger"
                          }`}
                        >
                          {component.status}
                        </span>
                      </td>
                      <td className="num small muted">{formatLatency(component.latency_ms)}</td>
                      <td className="small muted">{component.detail ?? "—"}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {system.data.agent_runtime && (
              <div className="card__body" style={{ borderTop: "1px solid var(--border)" }}>
                <div className="grid grid--metrics">
                  <div>
                    <div className="xs muted">{t("diagnostics.runtime")}</div>
                    <strong>{system.data.agent_runtime.version || "—"}</strong>
                  </div>
                  <div>
                    <div className="xs muted">deepagents</div>
                    <strong className="mono">
                      {system.data.agent_runtime.deepagents_version || "—"}
                    </strong>
                  </div>
                  <div>
                    <div className="xs muted">langgraph</div>
                    <strong className="mono">
                      {system.data.agent_runtime.langgraph_version || "—"}
                    </strong>
                  </div>
                  <div>
                    <div className="xs muted">{t("diagnostics.activeMissions")}</div>
                    <strong>{system.data.agent_runtime.active_missions}</strong>
                  </div>
                </div>
              </div>
            )}
            {system.data.schema_migrations.length > 0 && (
              <div className="card__body" style={{ borderTop: "1px solid var(--border)" }}>
                <div className="xs muted" style={{ marginBottom: 6 }}>
                  {t("diagnostics.schema")}
                </div>
                <div className="row row--wrap xs mono subtle">
                  {system.data.schema_migrations.map((m) => (
                    <span key={m.version}>
                      {m.version}_{m.name}
                    </span>
                  ))}
                </div>
              </div>
            )}
          </>
        )}
      </Card>

      <Card>
        <CardHeader icon="database" title={t("diagnostics.retrieval")} />
        {retrievals.isLoading ? (
          <LoadingBlock rows={3} />
        ) : (retrievals.data ?? []).length === 0 ? (
          <Empty icon="database" title={t("diagnostics.empty")} body={t("diagnostics.emptyBody")} />
        ) : (
          <div className="card__body stack stack--loose">
            {(retrievals.data ?? []).map((run) => (
              <RetrievalRunView key={run.id} run={run} showTime locale={i18n.language} />
            ))}
          </div>
        )}
      </Card>
    </>
  );
}

/** One retrieval round, exported for reuse on the mission detail page. */
export function RetrievalRunView({
  run,
  showTime = false,
  locale,
}: {
  run: RetrievalRun;
  showTime?: boolean;
  locale?: string;
}) {
  const { t } = useTranslation();

  return (
    <div className="panel">
      <div className="row row--between row--wrap" style={{ marginBottom: "var(--space-3)" }}>
        <div>
          <strong>{t("diagnostics.round", { n: run.round })}</strong>
          {showTime && locale && (
            <span className="xs subtle" style={{ marginLeft: 8 }}>
              {formatDateTime(run.created_at, locale)}
            </span>
          )}
        </div>
        <div className="row xs subtle" style={{ gap: "var(--space-3)" }}>
          <span>{run.strategy}</span>
          {run.reranker && <span>· {run.reranker}</span>}
          {typeof run.latency_ms === "number" && <span>· {formatLatency(run.latency_ms)}</span>}
        </div>
      </div>

      <div className="stack stack--tight" style={{ marginBottom: "var(--space-3)" }}>
        <div className="row" style={{ gap: "var(--space-2)" }}>
          <Icon name="search" size={14} className="subtle" />
          <span className="small">
            <strong>{t("diagnostics.originalQuery")}:</strong> {run.original_query}
          </span>
        </div>
        {run.rewritten_query && run.rewritten_query !== run.original_query && (
          <div className="row" style={{ gap: "var(--space-2)" }}>
            <Icon name="refresh" size={14} className="subtle" />
            <span className="small">
              <strong>{t("diagnostics.rewrittenQuery")}:</strong> {run.rewritten_query}
            </span>
          </div>
        )}
        {run.sub_queries.length > 0 && (
          <div className="row row--wrap" style={{ gap: "var(--space-2)" }}>
            <span className="xs muted">{t("diagnostics.subQueries")}:</span>
            {run.sub_queries.map((q) => (
              <span key={q} className="badge">
                {q}
              </span>
            ))}
          </div>
        )}
      </div>

      <div className="row row--wrap xs muted" style={{ gap: "var(--space-4)", marginBottom: "var(--space-3)" }}>
        <span>
          {t("diagnostics.vectorHits")}: <strong className="nums">{run.vector_hits}</strong>
        </span>
        <span>
          {t("diagnostics.lexicalHits")}: <strong className="nums">{run.lexical_hits}</strong>
        </span>
        <span>
          {t("diagnostics.selected")}: <strong className="nums">{run.selected_count}</strong>
        </span>
        {run.sufficient !== undefined && run.sufficient !== null && (
          <span
            className={`badge ${run.sufficient ? "badge--success" : "badge--warning"}`}
            style={{ marginLeft: "auto" }}
          >
            {t("diagnostics.sufficient")}: {run.sufficient ? t("common.yes") : t("common.no")}
          </span>
        )}
      </div>

      {run.results.length > 0 && (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th className="num">{t("diagnostics.rank")}</th>
                <th>{t("mission.tabs.evidence")}</th>
                <th className="num">{t("diagnostics.vectorRank")}</th>
                <th className="num">{t("diagnostics.lexicalRank")}</th>
                <th className="num">{t("diagnostics.fusionScore")}</th>
                <th className="num">{t("diagnostics.rerankScore")}</th>
                <th>{t("diagnostics.wasSelected")}</th>
              </tr>
            </thead>
            <tbody>
              {run.results.map((result) => (
                <tr key={`${run.id}-${result.rank}`}>
                  <td className="num">{result.rank}</td>
                  <td className="small">
                    {result.filename || "—"}
                    {result.section && <span className="muted"> · {result.section}</span>}
                    {result.page_start && <span className="muted"> · p.{result.page_start}</span>}
                  </td>
                  <td className="num small muted">{result.vector_rank ?? "—"}</td>
                  <td className="num small muted">{result.lexical_rank ?? "—"}</td>
                  <td className="num small nums">{formatScore(result.fusion_score, 4)}</td>
                  <td className="num small nums">
                    {result.rerank_score !== undefined ? formatScore(result.rerank_score, 3) : "—"}
                  </td>
                  <td>{result.selected ? <Icon name="check" size={14} style={{ color: "var(--success)" }} /> : ""}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
