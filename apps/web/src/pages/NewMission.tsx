import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import { useCreateMission, useDocuments } from "../api/hooks";
import { Icon } from "../components/Icon";
import { DocumentStatusBadge } from "../components/status";
import { Card, CardHeader, LoadingBlock, PageHeader } from "../components/ui";
import { useAuth } from "../providers/AuthProvider";
import { useToast } from "../providers/ToastProvider";

/**
 * Mission composer.
 *
 * The user supplies an objective and, optionally, a document scope. Everything
 * else — whether to plan, which specialists to use, how many retrieval rounds,
 * whether to verify — is the supervisor's decision, so this form does not ask.
 */
export function NewMission() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const { workspace } = useAuth();
  const { notifyError } = useToast();
  const documents = useDocuments();
  const create = useCreateMission();

  const [objective, setObjective] = useState("");
  const [title, setTitle] = useState("");
  const [selected, setSelected] = useState<string[]>([]);
  const [external, setExternal] = useState(false);

  const externalAllowed = workspace?.settings.allow_external_research ?? false;
  const requiresApproval = workspace?.settings.require_approval_for_external ?? true;

  const indexed = (documents.data?.documents ?? []).filter(
    (doc) => doc.latest_version?.status === "indexed",
  );

  const examples = [
    t("mission.objectivePlaceholder"),
    "Analyse our security policy and data privacy policy against the requirements in the Acme proposal. List every requirement we cannot evidence, rank the gaps by risk, and cite the exact section for each finding.",
    "Read the SLA and the support policy, find any contradictions between them, and produce a risk register with an owner suggested for each item.",
  ];

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (objective.trim().length < 10) return;
    try {
      const mission = await create.mutateAsync({
        objective: objective.trim(),
        title: title.trim() || undefined,
        document_ids: selected.length > 0 ? selected : undefined,
        allow_external_research: external && externalAllowed,
      });
      navigate(`/missions/${mission.id}`);
    } catch (error) {
      notifyError(error, t("errors.generic"));
    }
  };

  const toggle = (id: string) =>
    setSelected((current) =>
      current.includes(id) ? current.filter((value) => value !== id) : [...current, id],
    );

  return (
    <>
      <PageHeader title={t("mission.newTitle")} description={t("mission.newSubtitle")} />

      <form onSubmit={submit}>
        <div className="grid grid--split">
          <div className="stack">
            <Card>
              <div className="card__body stack">
                <label className="field">
                  <span className="field__label">{t("mission.objective")}</span>
                  <textarea
                    className="textarea"
                    style={{ minHeight: 190 }}
                    value={objective}
                    onChange={(event) => setObjective(event.target.value)}
                    placeholder={t("mission.objectivePlaceholder")}
                    maxLength={20000}
                    required
                  />
                  <span className="field__hint">
                    {objective.length.toLocaleString()} / 20,000
                  </span>
                </label>

                <label className="field">
                  <span className="field__label">
                    {t("mission.titleField")}{" "}
                    <span className="subtle" style={{ fontWeight: 400 }}>
                      ({t("common.optional")})
                    </span>
                  </span>
                  <input
                    className="input"
                    value={title}
                    onChange={(event) => setTitle(event.target.value)}
                    placeholder={t("mission.titlePlaceholder")}
                    maxLength={200}
                  />
                </label>
              </div>
            </Card>

            <Card>
              <CardHeader icon="spark" title={t("mission.examples")} />
              <div className="card__body stack stack--tight">
                {examples.map((example) => (
                  <button
                    key={example.slice(0, 40)}
                    type="button"
                    className="panel"
                    style={{ textAlign: "left", cursor: "pointer" }}
                    onClick={() => setObjective(example)}
                  >
                    <span className="small">{example}</span>
                  </button>
                ))}
              </div>
            </Card>
          </div>

          <div className="stack">
            <Card>
              <CardHeader icon="knowledge" title={t("mission.scope")} />
              <div className="card__body stack stack--tight">
                <p className="muted small mt-0">
                  {selected.length === 0
                    ? t("mission.scopeAll")
                    : t("mission.scopeSelected", { count: selected.length })}
                </p>
                {documents.isLoading ? (
                  <LoadingBlock rows={3} />
                ) : indexed.length === 0 ? (
                  <p className="muted small">{t("knowledge.emptyBody")}</p>
                ) : (
                  <div
                    className="stack stack--tight scroll-y"
                    style={{ maxHeight: 260, paddingRight: 4 }}
                  >
                    {indexed.map((doc) => (
                      <label key={doc.id} className="checkbox">
                        <input
                          type="checkbox"
                          checked={selected.includes(doc.id)}
                          onChange={() => toggle(doc.id)}
                        />
                        <span className="checkbox__text grow" style={{ minWidth: 0 }}>
                          <strong className="truncate">{doc.filename}</strong>
                          <span>
                            {doc.latest_version?.chunk_count} {t("knowledge.chunks").toLowerCase()}
                            {doc.latest_version?.page_count
                              ? ` · ${doc.latest_version.page_count} ${t("knowledge.pages").toLowerCase()}`
                              : ""}
                          </span>
                        </span>
                        {doc.latest_version && (
                          <DocumentStatusBadge status={doc.latest_version.status} />
                        )}
                      </label>
                    ))}
                  </div>
                )}
                {selected.length > 0 && (
                  <button
                    type="button"
                    className="btn btn--ghost btn--sm"
                    onClick={() => setSelected([])}
                  >
                    {t("mission.scopeAll")}
                  </button>
                )}
              </div>
            </Card>

            <Card>
              <CardHeader icon="globe" title={t("mission.externalResearch")} />
              <div className="card__body stack stack--tight">
                <label className="checkbox">
                  <input
                    type="checkbox"
                    checked={external && externalAllowed}
                    disabled={!externalAllowed}
                    onChange={(event) => setExternal(event.target.checked)}
                  />
                  <span className="checkbox__text">
                    <strong>{t("mission.externalResearch")}</strong>
                    <span>
                      {externalAllowed
                        ? t("mission.externalResearchHint")
                        : t("mission.externalResearchBlocked")}
                    </span>
                  </span>
                </label>
                {external && externalAllowed && requiresApproval && (
                  <div className="panel row" style={{ gap: "var(--space-2)" }}>
                    <Icon name="approval" size={16} style={{ color: "var(--warning)" }} />
                    <span className="xs muted">{t("mission.requiresApproval")}</span>
                  </div>
                )}
              </div>
            </Card>

            <button
              type="submit"
              className="btn btn--lg btn--block"
              disabled={create.isPending || objective.trim().length < 10}
            >
              {create.isPending && <span className="spinner" />}
              {create.isPending ? t("mission.launching") : t("mission.launch")}
            </button>
          </div>
        </div>
      </form>
    </>
  );
}
