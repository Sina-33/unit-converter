import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";

import {
  useCreateMCPServer,
  useDeleteMCPServer,
  useMCPServers,
  useProbeMCPServer,
  useToolInventory,
  useUpdateMCPServer,
} from "../api/hooks";
import { Icon } from "../components/Icon";
import {
  Badge,
  Card,
  CardHeader,
  ConfirmDialog,
  Empty,
  ErrorBlock,
  LoadingBlock,
  Modal,
  PageHeader,
} from "../components/ui";
import { useToast } from "../providers/ToastProvider";
import { formatDateTime } from "../utils/format";

/**
 * Tools & integrations.
 *
 * The built-in tool list and specialist assignments are read directly from the
 * agent runtime's `/internal/v1/tools` introspection, proxied through the Go
 * control plane — this page cannot show a tool that does not actually exist in
 * the registry the supervisor builds.
 */
export function Tools() {
  const { t, i18n } = useTranslation();
  const { notify, notifyError } = useToast();
  const inventory = useToolInventory();
  const servers = useMCPServers();
  const createServer = useCreateMCPServer();
  const probeServer = useProbeMCPServer();
  const deleteServer = useDeleteMCPServer();
  const updateServer = useUpdateMCPServer();

  const [showAdd, setShowAdd] = useState(false);
  const [removing, setRemoving] = useState<string | null>(null);

  return (
    <>
      <PageHeader title={t("tools.title")} description={t("tools.subtitle")} />

      <div className="grid grid--split">
        <div className="stack">
          <Card>
            <CardHeader icon="tool" title={t("tools.builtin")} />
            {inventory.isLoading ? (
              <LoadingBlock rows={4} />
            ) : inventory.isError ? (
              <div className="card__body">
                <ErrorBlock message={t("errors.loadFailed")} onRetry={() => void inventory.refetch()} />
              </div>
            ) : (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th>{t("tools.toolName")}</th>
                      <th>{t("tools.source")}</th>
                      <th>{t("tools.network")}</th>
                      <th className="num">{t("tools.timeout")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(inventory.data?.tools ?? []).map((tool) => (
                      <tr key={tool.name}>
                        <td>
                          <span className="mono small">{tool.name}</span>
                          {tool.description && (
                            <div className="xs muted" style={{ maxWidth: "44ch" }}>
                              {tool.description}
                            </div>
                          )}
                        </td>
                        <td>
                          <Badge tone={tool.source.startsWith("mcp") ? "accent" : "primary"}>
                            {tool.source}
                          </Badge>
                        </td>
                        <td>{tool.network ? <Badge tone="warning">{t("common.yes")}</Badge> : "—"}</td>
                        <td className="num small muted">
                          {tool.timeout_seconds ? `${tool.timeout_seconds}s` : "—"}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card>

          <Card>
            <CardHeader icon="agent" title={t("tools.specialists")} />
            {inventory.isLoading ? (
              <LoadingBlock rows={3} />
            ) : (
              <div className="card__body card__body--flush">
                {(inventory.data?.agents ?? []).map((agent) => (
                  <div key={agent.name} className="list-item">
                    <div className="list-item__main">
                      <div className="list-item__title mono">{agent.name}</div>
                      <div className="list-item__meta">
                        {agent.tools.map((toolName) => (
                          <span key={toolName} className="mono">
                            {toolName}
                          </span>
                        ))}
                      </div>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </Card>
        </div>

        <div className="stack">
          <Card>
            <CardHeader icon="database" title={t("tools.models")} />
            <div className="card__body stack stack--tight">
              {Object.entries(inventory.data?.models ?? {}).map(([role, model]) => (
                <div key={role} className="row row--between small">
                  <span className="muted" style={{ textTransform: "capitalize" }}>
                    {role}
                  </span>
                  <span className="mono">{model || t("tools.notConfigured")}</span>
                </div>
              ))}
              <div className="row row--between small">
                <span className="muted">{t("tools.embeddingModel")}</span>
                <span className="mono">{inventory.data?.embedding_model || t("tools.notConfigured")}</span>
              </div>
              <div className="row row--between small">
                <span className="muted">{t("tools.reranker")}</span>
                <span className="mono">{inventory.data?.reranker || t("tools.notConfigured")}</span>
              </div>
              <div className="row row--between small">
                <span className="muted">{t("tools.searchProvider")}</span>
                <span className="mono">
                  {inventory.data?.search_provider || t("tools.notConfigured")}
                </span>
              </div>
            </div>
          </Card>

          <Card>
            <CardHeader
              icon="link"
              title={t("tools.mcpServers")}
              actions={
                <button type="button" className="btn btn--sm" onClick={() => setShowAdd(true)}>
                  <Icon name="plus" size={14} />
                  {t("tools.addServer")}
                </button>
              }
            />
            {servers.isLoading ? (
              <LoadingBlock rows={2} />
            ) : (servers.data ?? []).length === 0 ? (
              <Empty icon="link" title={t("tools.noServers")} body={t("tools.noServersBody")} />
            ) : (
              <div className="card__body card__body--flush">
                {(servers.data ?? []).map((server) => (
                  <div key={server.id} className="list-item" style={{ alignItems: "flex-start" }}>
                    <div className="list-item__main">
                      <div className="row" style={{ gap: "var(--space-2)" }}>
                        <strong>{server.name}</strong>
                        <Badge
                          tone={
                            server.last_status === "connected"
                              ? "success"
                              : server.last_status === "unreachable"
                                ? "danger"
                                : "neutral"
                          }
                        >
                          {server.last_status === "connected"
                            ? t("tools.statusConnected")
                            : server.last_status === "unreachable"
                              ? t("tools.statusUnreachable")
                              : t("tools.statusUnknown")}
                        </Badge>
                        {!server.enabled && <Badge>{t("common.disabled")}</Badge>}
                      </div>
                      <div className="list-item__meta">
                        <span className="mono">{server.url}</span>
                      </div>
                      {server.tool_count > 0 && (
                        <div className="xs muted" style={{ marginTop: 4 }}>
                          {t("tools.discovered", { count: server.tool_count })}
                        </div>
                      )}
                      {server.last_checked_at && (
                        <div className="xs subtle" style={{ marginTop: 2 }}>
                          {t("tools.lastChecked")}: {formatDateTime(server.last_checked_at, i18n.language)}
                        </div>
                      )}
                      {server.last_error && (
                        <div className="xs" style={{ color: "var(--danger)", marginTop: 2 }}>
                          {server.last_error}
                        </div>
                      )}
                    </div>
                    <div className="row" style={{ gap: 4 }}>
                      <button
                        type="button"
                        className="btn btn--secondary btn--sm"
                        disabled={probeServer.isPending}
                        onClick={() =>
                          probeServer.mutate(server.id, {
                            onSuccess: (result) => {
                              notify(
                                result.last_status === "connected"
                                  ? t("tools.statusConnected")
                                  : t("tools.statusUnreachable"),
                                { kind: result.last_status === "connected" ? "success" : "error" },
                              );
                            },
                            onError: (error) => notifyError(error, t("errors.generic")),
                          })
                        }
                      >
                        {probeServer.isPending ? <span className="spinner" /> : <Icon name="refresh" size={14} />}
                        {t("tools.test")}
                      </button>
                      <button
                        type="button"
                        className="icon-btn"
                        title={server.enabled ? t("common.disabled") : t("common.enabled")}
                        onClick={() =>
                          updateServer.mutate(
                            { id: server.id, enabled: !server.enabled },
                            { onError: (error) => notifyError(error, t("errors.generic")) },
                          )
                        }
                      >
                        <Icon name={server.enabled ? "stop" : "play"} size={14} />
                      </button>
                      <button
                        type="button"
                        className="icon-btn"
                        title={t("tools.removeServer")}
                        onClick={() => setRemoving(server.id)}
                      >
                        <Icon name="trash" size={14} />
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            )}
          </Card>
        </div>
      </div>

      {showAdd && (
        <AddServerModal
          onClose={() => setShowAdd(false)}
          onCreate={async (input) => {
            try {
              await createServer.mutateAsync(input);
              setShowAdd(false);
            } catch (error) {
              notifyError(error, t("errors.generic"));
            }
          }}
          busy={createServer.isPending}
        />
      )}

      {removing && (
        <ConfirmDialog
          title={t("tools.removeConfirm", {
            name: servers.data?.find((s) => s.id === removing)?.name ?? "",
          })}
          body={t("tools.removeConfirmBody")}
          confirmLabel={t("common.remove")}
          danger
          busy={deleteServer.isPending}
          onCancel={() => setRemoving(null)}
          onConfirm={() =>
            deleteServer.mutate(removing, {
              onSuccess: () => setRemoving(null),
              onError: (error) => notifyError(error, t("errors.generic")),
            })
          }
        />
      )}
    </>
  );
}

function AddServerModal({
  onClose,
  onCreate,
  busy,
}: {
  onClose: () => void;
  onCreate: (input: { name: string; url: string; transport: string }) => Promise<void>;
  busy: boolean;
}) {
  const { t } = useTranslation();
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [transport, setTransport] = useState("streamable_http");

  const submit = (event: FormEvent) => {
    event.preventDefault();
    void onCreate({ name: name.trim(), url: url.trim(), transport });
  };

  return (
    <Modal
      title={t("tools.addServer")}
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn btn--secondary" onClick={onClose}>
            {t("common.cancel")}
          </button>
          <button type="submit" form="add-mcp-form" className="btn" disabled={busy}>
            {busy && <span className="spinner" />}
            {t("common.save")}
          </button>
        </>
      }
    >
      <form id="add-mcp-form" className="stack" onSubmit={submit}>
        <label className="field">
          <span className="field__label">{t("tools.serverName")}</span>
          <input className="input" value={name} onChange={(e) => setName(e.target.value)} required />
        </label>
        <label className="field">
          <span className="field__label">{t("tools.serverUrl")}</span>
          <input
            className="input"
            type="url"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
            placeholder="https://"
            required
          />
        </label>
        <label className="field">
          <span className="field__label">{t("tools.transport")}</span>
          <select className="select" value={transport} onChange={(e) => setTransport(e.target.value)}>
            <option value="streamable_http">Streamable HTTP</option>
            <option value="sse">SSE</option>
          </select>
        </label>
        <p className="xs subtle mt-0">{t("tools.headersHint")}</p>
      </form>
    </Modal>
  );
}
