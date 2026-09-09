import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { ACTIVE_STATUSES, useMissions } from "../api/hooks";
import type { MissionStatus } from "../api/types";
import { Icon } from "../components/Icon";
import { MissionStatusBadge } from "../components/status";
import { Card, Empty, LoadingBlock, PageHeader, Tabs } from "../components/ui";
import { formatDateTime, formatDuration, formatRelative, truncate } from "../utils/format";

type Filter = "all" | "active" | "completed" | "failed";

export function Missions() {
  const { t, i18n } = useTranslation();
  const missions = useMissions();
  const [filter, setFilter] = useState<Filter>("all");
  const [query, setQuery] = useState("");

  const filtered = useMemo(() => {
    const all = missions.data ?? [];
    const byStatus = all.filter((mission) => {
      if (filter === "active") return ACTIVE_STATUSES.includes(mission.status);
      if (filter === "completed") return mission.status === "completed";
      if (filter === "failed")
        return (["failed", "cancelled"] as MissionStatus[]).includes(mission.status);
      return true;
    });
    const needle = query.trim().toLowerCase();
    if (!needle) return byStatus;
    return byStatus.filter(
      (mission) =>
        mission.title.toLowerCase().includes(needle) ||
        mission.objective.toLowerCase().includes(needle),
    );
  }, [missions.data, filter, query]);

  const counts = useMemo(() => {
    const all = missions.data ?? [];
    return {
      all: all.length,
      active: all.filter((m) => ACTIVE_STATUSES.includes(m.status)).length,
      completed: all.filter((m) => m.status === "completed").length,
      failed: all.filter((m) => m.status === "failed" || m.status === "cancelled").length,
    };
  }, [missions.data]);

  return (
    <>
      <PageHeader
        title={t("nav.missions")}
        description={t("dashboard.subtitle")}
        actions={
          <Link to="/missions/new" className="btn">
            <Icon name="plus" size={16} />
            {t("mission.new")}
          </Link>
        }
      />

      <Card>
        <div className="card__header" style={{ gap: "var(--space-4)", flexWrap: "wrap" }}>
          <Tabs<Filter>
            active={filter}
            onChange={setFilter}
            tabs={[
              { id: "all", label: t("dashboard.viewAll"), count: counts.all },
              { id: "active", label: t("dashboard.activeMissions"), count: counts.active },
              { id: "completed", label: t("dashboard.completedMissions"), count: counts.completed },
              { id: "failed", label: t("dashboard.failedMissions"), count: counts.failed },
            ]}
          />
          <div className="grow" />
          <label className="field" style={{ minWidth: 220 }}>
            <span className="sr-only">{t("common.search")}</span>
            <input
              className="input"
              type="search"
              placeholder={t("common.search")}
              value={query}
              onChange={(event) => setQuery(event.target.value)}
            />
          </label>
        </div>

        {missions.isLoading ? (
          <LoadingBlock rows={5} />
        ) : filtered.length === 0 ? (
          <Empty
            icon="mission"
            title={t("dashboard.noMissions")}
            body={t("dashboard.noMissionsBody")}
            action={
              <Link to="/missions/new" className="btn btn--sm">
                {t("mission.new")}
              </Link>
            }
          />
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{t("mission.titleField")}</th>
                  <th>{t("diagnostics.status")}</th>
                  <th>{t("mission.created")}</th>
                  <th>{t("mission.duration")}</th>
                  <th aria-label={t("common.open")} />
                </tr>
              </thead>
              <tbody>
                {filtered.map((mission) => (
                  <tr key={mission.id}>
                    <td>
                      <Link to={`/missions/${mission.id}`} style={{ fontWeight: 550 }}>
                        {mission.title}
                      </Link>
                      <div className="xs muted clamp-2" style={{ marginTop: 2, maxWidth: "62ch" }}>
                        {truncate(mission.objective, 180)}
                      </div>
                    </td>
                    <td>
                      <MissionStatusBadge status={mission.status} />
                      {mission.status_detail && (
                        <div className="xs muted" style={{ marginTop: 4, maxWidth: "34ch" }}>
                          {mission.status_detail}
                        </div>
                      )}
                    </td>
                    <td className="small muted" title={formatDateTime(mission.created_at, i18n.language)}>
                      {formatRelative(mission.created_at, t)}
                    </td>
                    <td className="small muted nums">
                      {formatDuration(mission.started_at ?? mission.created_at, mission.finished_at)}
                    </td>
                    <td>
                      <Link
                        to={`/missions/${mission.id}`}
                        className="icon-btn"
                        aria-label={t("common.open")}
                      >
                        <Icon name="chevronRight" size={15} />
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
