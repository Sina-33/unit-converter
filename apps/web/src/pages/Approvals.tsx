import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { useDecideApproval, useMissions } from "../api/hooks";
import { Icon } from "../components/Icon";
import { Card, Empty, LoadingBlock, PageHeader } from "../components/ui";
import { useToast } from "../providers/ToastProvider";
import { formatDateTime } from "../utils/format";

/**
 * Approvals inbox.
 *
 * Backed by the same mission list rather than a separate endpoint: a pending
 * approval is mission state (`awaiting_approval`), and the mission detail's
 * pending_approval already carries the prompt. Aggregating here means opening
 * each mission is a fetch this page has already made once.
 */
export function Approvals() {
  const { t, i18n } = useTranslation();
  const { notify, notifyError } = useToast();
  const missions = useMissions();
  const decide = useDecideApproval();

  const waiting = (missions.data ?? []).filter((m) => m.status === "awaiting_approval");

  const onDecide = async (missionId: string, decision: "approve" | "reject") => {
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
      <PageHeader title={t("approvals.title")} description={t("approvals.subtitle")} />
      <Card>
        {missions.isLoading ? (
          <LoadingBlock rows={3} />
        ) : waiting.length === 0 ? (
          <Empty icon="approval" title={t("approvals.none")} body={t("approvals.noneBody")} />
        ) : (
          <div className="card__body card__body--flush">
            {waiting.map((mission) => (
              <div key={mission.id} className="list-item">
                <div className="list-item__main">
                  <Link to={`/missions/${mission.id}`} className="list-item__title">
                    {mission.title}
                  </Link>
                  <div className="list-item__meta">
                    <span>{t("approvals.requestedAt")}: {formatDateTime(mission.created_at, i18n.language)}</span>
                  </div>
                </div>
                <div className="row" style={{ gap: "var(--space-2)" }}>
                  <button
                    type="button"
                    className="btn btn--sm"
                    onClick={() => void onDecide(mission.id, "approve")}
                    disabled={decide.isPending}
                  >
                    {t("approvals.approve")}
                  </button>
                  <button
                    type="button"
                    className="btn btn--secondary btn--sm"
                    onClick={() => void onDecide(mission.id, "reject")}
                    disabled={decide.isPending}
                  >
                    {t("approvals.reject")}
                  </button>
                  <Link to={`/missions/${mission.id}`} className="icon-btn" aria-label={t("common.open")}>
                    <Icon name="chevronRight" size={15} />
                  </Link>
                </div>
              </div>
            ))}
          </div>
        )}
      </Card>
    </>
  );
}
