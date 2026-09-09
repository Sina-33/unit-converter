import { useTranslation } from "react-i18next";
import { Link, useParams } from "react-router-dom";

import { download } from "../api/client";
import { useDocument } from "../api/hooks";
import { Icon } from "../components/Icon";
import { DocumentStatusBadge } from "../components/status";
import { Card, CardHeader, ErrorBlock, LoadingBlock } from "../components/ui";
import { useToast } from "../providers/ToastProvider";
import { formatBytes, formatDateTime } from "../utils/format";

export function DocumentDetail() {
  const { documentId = "" } = useParams();
  const { t, i18n } = useTranslation();
  const { notifyError } = useToast();
  const query = useDocument(documentId);

  if (query.isLoading) return <LoadingBlock rows={5} />;
  if (query.isError || !query.data) {
    return <ErrorBlock message={t("errors.notFoundBody")} onRetry={() => void query.refetch()} />;
  }

  const { document, versions } = query.data;

  return (
    <>
      <div className="page-header">
        <div>
          <Link to="/knowledge" className="btn btn--ghost btn--sm" style={{ marginBottom: 6 }}>
            <Icon name="chevronRight" size={14} style={{ transform: "rotate(180deg)" }} />
            {t("nav.knowledge")}
          </Link>
          <h1>{document.filename}</h1>
          <p>{document.mime_type}</p>
        </div>
        <div className="page-header__actions">
          <button
            type="button"
            className="btn btn--secondary"
            onClick={() =>
              void download(
                `/documents/${document.id}/download`,
                document.filename,
              ).catch((error) => notifyError(error, t("errors.generic")))
            }
          >
            <Icon name="download" size={16} />
            {t("knowledge.downloadOriginal")}
          </button>
        </div>
      </div>

      <Card>
        <CardHeader icon="knowledge" title={t("knowledge.history")} />
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>{t("knowledge.version")}</th>
                <th>{t("knowledge.status")}</th>
                <th>{t("knowledge.parser")}</th>
                <th className="num">{t("knowledge.pages")}</th>
                <th className="num">{t("knowledge.chunks")}</th>
                <th className="num">{t("knowledge.size")}</th>
                <th>{t("knowledge.added")}</th>
              </tr>
            </thead>
            <tbody>
              {versions.filter(Boolean).map((version) => (
                <tr key={version!.id}>
                  <td>v{version!.version}</td>
                  <td>
                    <DocumentStatusBadge status={version!.status} />
                    {version!.status_detail && (
                      <div className="xs" style={{ color: "var(--danger)", marginTop: 4 }}>
                        {version!.status_detail}
                      </div>
                    )}
                  </td>
                  <td className="small muted">
                    {version!.parser || "—"}
                    {version!.ocr_applied && ` · ${t("knowledge.ocrApplied")}`}
                  </td>
                  <td className="num small muted">{version!.page_count ?? "—"}</td>
                  <td className="num small muted">{version!.chunk_count}</td>
                  <td className="num small muted">{formatBytes(version!.size_bytes, i18n.language)}</td>
                  <td className="small muted">{formatDateTime(version!.created_at, i18n.language)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Card>
    </>
  );
}
