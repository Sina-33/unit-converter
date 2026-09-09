import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { download } from "../api/client";
import { useArtifacts } from "../api/hooks";
import { Icon } from "../components/Icon";
import { Card, Empty, LoadingBlock, PageHeader } from "../components/ui";
import { useToast } from "../providers/ToastProvider";
import { formatBytes, formatDateTime } from "../utils/format";

export function Artifacts() {
  const { t, i18n } = useTranslation();
  const { notifyError } = useToast();
  const artifacts = useArtifacts();

  return (
    <>
      <PageHeader title={t("artifacts.title")} description={t("artifacts.subtitle")} />
      <Card>
        {artifacts.isLoading ? (
          <LoadingBlock rows={4} />
        ) : (artifacts.data ?? []).length === 0 ? (
          <Empty icon="file" title={t("artifacts.empty")} body={t("artifacts.emptyBody")} />
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{t("artifacts.filename")}</th>
                  <th>{t("artifacts.type")}</th>
                  <th className="num">{t("artifacts.size")}</th>
                  <th>{t("artifacts.created")}</th>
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
                    <td className="small muted">{formatDateTime(artifact.created_at, i18n.language)}</td>
                    <td>
                      <div className="row" style={{ gap: 4 }}>
                        <button
                          type="button"
                          className="icon-btn"
                          title={t("common.download")}
                          onClick={() =>
                            void download(`/artifacts/${artifact.id}/download`, artifact.filename).catch(
                              (error) => notifyError(error, t("errors.generic")),
                            )
                          }
                        >
                          <Icon name="download" size={15} />
                        </button>
                        <Link
                          to={`/missions/${artifact.mission_id}`}
                          className="icon-btn"
                          title={t("reports.openMission")}
                        >
                          <Icon name="link" size={15} />
                        </Link>
                      </div>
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
