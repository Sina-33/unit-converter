import { useRef, useState, type DragEvent } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import {
  useDeleteDocument,
  useDocumentStats,
  useDocuments,
  useReindexDocument,
  useUploadDocument,
} from "../api/hooks";
import type { KnowledgeDocument } from "../api/types";
import { Icon } from "../components/Icon";
import { DocumentStatusBadge } from "../components/status";
import { Card, ConfirmDialog, Empty, LoadingBlock, Metric, PageHeader } from "../components/ui";
import { useToast } from "../providers/ToastProvider";
import { formatBytes, formatDateTime, formatNumber } from "../utils/format";

/**
 * The knowledge base.
 *
 * Every upload goes through the real ingestion pipeline: parse, chunk, embed,
 * index. The status column reflects the document_versions row as the pipeline
 * actually advances it, and the list polls while anything is still in flight.
 */
export function Knowledge() {
  const { t, i18n } = useTranslation();
  const { notify, notifyError } = useToast();
  const documents = useDocuments();
  const stats = useDocumentStats();
  const upload = useUploadDocument();
  const reindex = useReindexDocument();
  const remove = useDeleteDocument();

  const [dragActive, setDragActive] = useState(false);
  const [pending, setPending] = useState<string[]>([]);
  const [toDelete, setToDelete] = useState<KnowledgeDocument | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const accepted = stats.data?.accepted_formats ?? [".pdf", ".docx", ".txt", ".md", ".csv"];
  const maxBytes = stats.data?.max_upload_bytes ?? 50 * 1024 * 1024;

  const uploadFiles = async (files: FileList | File[]) => {
    for (const file of Array.from(files)) {
      setPending((current) => [...current, file.name]);
      try {
        const result = await upload.mutateAsync(file);
        if (result.duplicate) {
          notify(t("knowledge.duplicate"), { kind: "info" });
        }
      } catch (error) {
        notifyError(error, t("errors.uploadFailed"));
      } finally {
        setPending((current) => current.filter((name) => name !== file.name));
      }
    }
  };

  const onDrop = (event: DragEvent<HTMLDivElement>) => {
    event.preventDefault();
    setDragActive(false);
    if (event.dataTransfer.files.length > 0) void uploadFiles(event.dataTransfer.files);
  };

  const docs = documents.data?.documents ?? [];
  const s = stats.data?.stats ?? {};

  return (
    <>
      <PageHeader title={t("knowledge.title")} description={t("knowledge.subtitle")} />

      <div className="grid grid--metrics" style={{ marginBottom: "var(--space-5)" }}>
        <Metric label={t("knowledge.documents")} value={formatNumber(s.documents ?? 0, i18n.language)} />
        <Metric
          label={t("knowledge.indexed")}
          value={formatNumber(s.indexed ?? 0, i18n.language)}
          tone="success"
        />
        <Metric
          label={t("knowledge.processing")}
          value={formatNumber(s.processing ?? 0, i18n.language)}
        />
        <Metric
          label={t("knowledge.failed")}
          value={formatNumber(s.failed ?? 0, i18n.language)}
          tone={s.failed ? "danger" : "default"}
        />
        <Metric label={t("knowledge.chunks")} value={formatNumber(s.chunks ?? 0, i18n.language)} />
        <Metric label={t("knowledge.storage")} value={formatBytes(s.bytes ?? 0, i18n.language)} />
      </div>

      <Card style={{ marginBottom: "var(--space-5)" }}>
        <div className="card__body">
          <div
            className="dropzone"
            data-active={dragActive}
            onDragOver={(event) => {
              event.preventDefault();
              setDragActive(true);
            }}
            onDragLeave={() => setDragActive(false)}
            onDrop={onDrop}
            onClick={() => inputRef.current?.click()}
            role="button"
            tabIndex={0}
            onKeyDown={(event) => {
              if (event.key === "Enter" || event.key === " ") inputRef.current?.click();
            }}
          >
            <Icon name="upload" size={26} className="subtle" />
            <strong>{t("knowledge.dropHere")}</strong>
            <span className="xs muted">
              {t("knowledge.accepted", {
                size: formatBytes(maxBytes, i18n.language),
              })}
            </span>
            <input
              ref={inputRef}
              type="file"
              multiple
              accept={accepted.join(",")}
              style={{ display: "none" }}
              onChange={(event) => {
                if (event.target.files) void uploadFiles(event.target.files);
                event.target.value = "";
              }}
            />
          </div>
          {pending.length > 0 && (
            <div className="stack stack--tight" style={{ marginTop: "var(--space-3)" }}>
              {pending.map((name) => (
                <div key={name} className="row small muted">
                  <span className="spinner" />
                  {t("knowledge.uploading", { name })}
                </div>
              ))}
            </div>
          )}
        </div>
      </Card>

      <Card>
        {documents.isLoading ? (
          <LoadingBlock rows={5} />
        ) : docs.length === 0 ? (
          <Empty icon="knowledge" title={t("knowledge.empty")} body={t("knowledge.emptyBody")} />
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>{t("knowledge.filename")}</th>
                  <th>{t("knowledge.status")}</th>
                  <th className="num">{t("knowledge.pages")}</th>
                  <th className="num">{t("knowledge.chunks")}</th>
                  <th className="num">{t("knowledge.size")}</th>
                  <th>{t("knowledge.added")}</th>
                  <th aria-label={t("common.moreOptions")} />
                </tr>
              </thead>
              <tbody>
                {docs.map((doc) => (
                  <tr key={doc.id}>
                    <td>
                      <Link to={`/knowledge/${doc.id}`} style={{ fontWeight: 550 }}>
                        {doc.filename}
                      </Link>
                      {doc.latest_version?.ocr_applied && (
                        <div className="xs subtle">{t("knowledge.ocrApplied")}</div>
                      )}
                      {doc.latest_version?.status === "failed" && doc.latest_version.status_detail && (
                        <div className="xs" style={{ color: "var(--danger)" }}>
                          {doc.latest_version.status_detail}
                        </div>
                      )}
                    </td>
                    <td>
                      {doc.latest_version && <DocumentStatusBadge status={doc.latest_version.status} />}
                    </td>
                    <td className="num small muted">{doc.latest_version?.page_count ?? "—"}</td>
                    <td className="num small muted">{doc.latest_version?.chunk_count ?? 0}</td>
                    <td className="num small muted">
                      {formatBytes(doc.latest_version?.size_bytes ?? 0, i18n.language)}
                    </td>
                    <td className="small muted">{formatDateTime(doc.created_at, i18n.language)}</td>
                    <td>
                      <div className="row" style={{ gap: 4 }}>
                        <button
                          type="button"
                          className="icon-btn"
                          title={t("knowledge.reindex")}
                          onClick={() =>
                            reindex.mutate(doc.id, {
                              onError: (error) => notifyError(error, t("errors.generic")),
                            })
                          }
                        >
                          <Icon name="refresh" size={15} />
                        </button>
                        <button
                          type="button"
                          className="icon-btn"
                          title={t("common.delete")}
                          onClick={() => setToDelete(doc)}
                        >
                          <Icon name="trash" size={15} />
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>

      {toDelete && (
        <ConfirmDialog
          title={t("knowledge.deleteConfirm", { name: toDelete.filename })}
          body={t("knowledge.deleteConfirmBody")}
          confirmLabel={t("common.delete")}
          danger
          busy={remove.isPending}
          onCancel={() => setToDelete(null)}
          onConfirm={() =>
            remove.mutate(toDelete.id, {
              onSuccess: () => setToDelete(null),
              onError: (error) => notifyError(error, t("errors.generic")),
            })
          }
        />
      )}
    </>
  );
}
