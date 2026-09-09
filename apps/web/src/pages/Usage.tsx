import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import { useUsage } from "../api/hooks";
import { Card, CardHeader, Empty, LoadingBlock, PageHeader } from "../components/ui";
import { formatCompact, formatDate } from "../utils/format";

const KIND_COLORS: Record<string, string> = {
  document_bytes: "var(--chart-1)",
  llm_tokens: "var(--chart-2)",
  embedding_tokens: "var(--chart-3)",
  missions: "var(--chart-4)",
};

export function Usage() {
  const { t, i18n } = useTranslation();
  const [days, setDays] = useState(30);
  const usage = useUsage(days);

  const byDay = useMemo(() => {
    const map = new Map<string, Record<string, number>>();
    for (const bucket of usage.data?.buckets ?? []) {
      const key = bucket.day.slice(0, 10);
      const row = map.get(key) ?? {};
      row[bucket.kind] = bucket.quantity;
      map.set(key, row);
    }
    return [...map.entries()].sort(([a], [b]) => a.localeCompare(b));
  }, [usage.data]);

  const kinds = useMemo(
    () => [...new Set((usage.data?.buckets ?? []).map((b) => b.kind))],
    [usage.data],
  );

  const maxValue = useMemo(
    () =>
      Math.max(
        1,
        ...byDay.map(([, row]) => kinds.reduce((sum, kind) => sum + (row[kind] ?? 0), 0)),
      ),
    [byDay, kinds],
  );

  const chartWidth = 720;
  const chartHeight = 220;
  const barWidth = byDay.length > 0 ? Math.min(28, (chartWidth - 20) / byDay.length - 4) : 0;

  return (
    <>
      <PageHeader
        title={t("usage.title")}
        description={t("usage.subtitle")}
        actions={
          <div className="row" style={{ gap: 6 }}>
            {[7, 30, 90].map((option) => (
              <button
                key={option}
                type="button"
                className={`btn btn--sm ${days === option ? "" : "btn--secondary"}`}
                onClick={() => setDays(option)}
              >
                {t(option === 7 ? "usage.last7" : option === 30 ? "usage.last30" : "usage.last90")}
              </button>
            ))}
          </div>
        }
      />

      <Card style={{ marginBottom: "var(--space-5)" }}>
        <CardHeader icon="usage" title={t("usage.title")} />
        {usage.isLoading ? (
          <LoadingBlock rows={4} />
        ) : byDay.length === 0 ? (
          <Empty icon="usage" title={t("usage.empty")} body={t("usage.emptyBody")} />
        ) : (
          <div className="card__body">
            <svg
              className="chart"
              viewBox={`0 0 ${chartWidth} ${chartHeight + 24}`}
              role="img"
              aria-label={t("usage.title")}
            >
              {[0, 0.25, 0.5, 0.75, 1].map((fraction) => (
                <line
                  key={fraction}
                  className="grid-line"
                  x1={0}
                  x2={chartWidth}
                  y1={chartHeight - fraction * chartHeight}
                  y2={chartHeight - fraction * chartHeight}
                />
              ))}
              {byDay.map(([day, row], index) => {
                let offset = 0;
                const x = 10 + index * (barWidth + 4);
                return (
                  <g key={day}>
                    {kinds.map((kind) => {
                      const value = row[kind] ?? 0;
                      const height = (value / maxValue) * chartHeight;
                      const y = chartHeight - offset - height;
                      offset += height;
                      if (value === 0) return null;
                      return (
                        <rect
                          key={kind}
                          className="bar"
                          x={x}
                          y={y}
                          width={barWidth}
                          height={height}
                          fill={KIND_COLORS[kind] ?? "var(--chart-5)"}
                          rx={2}
                        >
                          <title>
                            {kind}: {value}
                          </title>
                        </rect>
                      );
                    })}
                    {index % Math.ceil(byDay.length / 8 || 1) === 0 && (
                      <text x={x + barWidth / 2} y={chartHeight + 16} textAnchor="middle">
                        {formatDate(day, i18n.language).slice(0, 6)}
                      </text>
                    )}
                  </g>
                );
              })}
            </svg>
            <div className="row row--wrap" style={{ gap: "var(--space-4)", marginTop: "var(--space-3)" }}>
              {kinds.map((kind) => (
                <div key={kind} className="row" style={{ gap: 6 }}>
                  <span
                    style={{
                      width: 10,
                      height: 10,
                      borderRadius: 2,
                      background: KIND_COLORS[kind] ?? "var(--chart-5)",
                    }}
                  />
                  <span className="xs muted">
                    {t(`usage.kinds.${kind}`, kind.replace(/_/g, " "))}
                  </span>
                </div>
              ))}
            </div>
          </div>
        )}
      </Card>

      {usage.data && Object.keys(usage.data.totals).length > 0 && (
        <div className="grid grid--metrics">
          {Object.entries(usage.data.totals).map(([kind, total]) => (
            <div key={kind} className="card metric">
              <div className="metric__label" style={{ textTransform: "capitalize" }}>
                {t(`usage.kinds.${kind}`, kind.replace(/_/g, " "))}
              </div>
              <div className="metric__value">{formatCompact(total, i18n.language)}</div>
            </div>
          ))}
        </div>
      )}
    </>
  );
}
