import { useTranslation } from "react-i18next";

import { useAuditLog } from "../api/hooks";
import { Card, Empty, ErrorBlock, LoadingBlock, PageHeader } from "../components/ui";
import { useAuth } from "../providers/AuthProvider";
import { formatDateTime } from "../utils/format";

export function Audit() {
  const { t, i18n } = useTranslation();
  const { workspace } = useAuth();
  const isAdmin = workspace?.role === "admin" || workspace?.role === "owner";
  const entries = useAuditLog(isAdmin);

  if (!isAdmin) {
    return (
      <>
        <PageHeader title={t("audit.title")} description={t("audit.subtitle")} />
        <Card>
          <div className="card__body">
            <ErrorBlock message={t("audit.restricted")} />
          </div>
        </Card>
      </>
    );
  }

  return (
    <>
      <PageHeader title={t("audit.title")} description={t("audit.subtitle")} />
      <Card>
        {entries.isLoading ? (
          <LoadingBlock rows={6} />
        ) : (entries.data ?? []).length === 0 ? (
          <Empty icon="audit" title={t("audit.empty")} body={t("audit.emptyBody")} />
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{t("audit.action")}</th>
                  <th>{t("audit.actor")}</th>
                  <th>{t("audit.resource")}</th>
                  <th>{t("audit.when")}</th>
                </tr>
              </thead>
              <tbody>
                {(entries.data ?? []).map((entry) => (
                  <tr key={entry.id}>
                    <td style={{ fontWeight: 550 }}>
                      {t(`audit.actions.${entry.action}`, entry.action.replace(/_/g, " "))}
                    </td>
                    <td className="small muted">{entry.actor_email ?? "—"}</td>
                    <td className="small muted mono">
                      {entry.resource_type}
                      {entry.resource_id ? `:${entry.resource_id.slice(0, 8)}` : ""}
                    </td>
                    <td className="small muted">{formatDateTime(entry.created_at, i18n.language)}</td>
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
