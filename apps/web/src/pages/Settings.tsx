import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";

import { useInviteMember, useUpdateWorkspaceSettings } from "../api/hooks";
import type { Role } from "../api/types";
import { Icon } from "../components/Icon";
import { Card, CardHeader, PageHeader } from "../components/ui";
import { LANGUAGES, persistLanguage, type LanguageCode } from "../i18n";
import { useAuth } from "../providers/AuthProvider";
import { THEMES, useTheme, type ModePreference } from "../providers/ThemeProvider";
import { useToast } from "../providers/ToastProvider";

const ROLES: Role[] = ["viewer", "member", "admin", "owner"];

export function Settings() {
  const { t, i18n } = useTranslation();
  const { workspace, organization, refreshTenancy } = useAuth();
  const { theme, mode, setTheme, setMode } = useTheme();
  const { notify, notifyError } = useToast();
  const invite = useInviteMember();
  const updateSettings = useUpdateWorkspaceSettings();

  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<Role>("member");
  const isAdmin = workspace?.role === "admin" || workspace?.role === "owner";

  const togglePolicy = async (field: "allow_external_research" | "require_approval_for_external") => {
    if (!workspace) return;
    try {
      await updateSettings.mutateAsync({
        allow_external_research: workspace.settings.allow_external_research,
        require_approval_for_external: workspace.settings.require_approval_for_external,
        enabled_tools: workspace.settings.enabled_tools,
        [field]: !workspace.settings[field],
      });
      await refreshTenancy();
      notify(t("common.save"), { kind: "success" });
    } catch (error) {
      notifyError(error, t("errors.generic"));
    }
  };

  const submitInvite = async (event: FormEvent) => {
    event.preventDefault();
    if (!organization) return;
    try {
      await invite.mutateAsync({ organizationId: organization.id, email: inviteEmail, role: inviteRole });
      notify(t("settings.inviteSent"), { kind: "success" });
      setInviteEmail("");
    } catch (error) {
      notifyError(error, t("errors.generic"));
    }
  };

  return (
    <>
      <PageHeader title={t("settings.title")} description={t("settings.subtitle")} />

      <div className="grid grid--split">
        <div className="stack">
          <Card>
            <CardHeader icon="knowledge" title={t("settings.workspace")} />
            <div className="card__body stack stack--tight">
              <Row label={t("settings.workspaceName")} value={workspace?.name ?? "—"} />
              <Row label={t("settings.organization")} value={organization?.name ?? "—"} />
              <Row
                label={t("settings.yourRole")}
                value={workspace ? t(`settings.roles.${workspace.role}`) : "—"}
              />
            </div>
          </Card>

          <Card>
            <CardHeader icon="shield" title={t("settings.policy")} />
            <div className="card__body stack stack--tight">
              <label className="checkbox">
                <input
                  type="checkbox"
                  checked={workspace?.settings.allow_external_research ?? false}
                  disabled={!isAdmin || updateSettings.isPending}
                  onChange={() => void togglePolicy("allow_external_research")}
                />
                <span className="checkbox__text">
                  <strong>{t("settings.allowExternal")}</strong>
                  <span>{t("settings.allowExternalBody")}</span>
                </span>
              </label>
              <label className="checkbox">
                <input
                  type="checkbox"
                  checked={workspace?.settings.require_approval_for_external ?? true}
                  disabled={!isAdmin || updateSettings.isPending}
                  onChange={() => void togglePolicy("require_approval_for_external")}
                />
                <span className="checkbox__text">
                  <strong>{t("settings.requireApproval")}</strong>
                  <span>{t("settings.requireApprovalBody")}</span>
                </span>
              </label>
              {!isAdmin && <p className="xs subtle mt-0">{t("settings.roleHint.viewer")}</p>}
            </div>
          </Card>

          {isAdmin && organization && (
            <Card>
              <CardHeader icon="agent" title={t("settings.members")} />
              <div className="card__body">
                <form className="row row--wrap" style={{ gap: "var(--space-2)" }} onSubmit={submitInvite}>
                  <label className="field grow" style={{ minWidth: 220 }}>
                    <span className="sr-only">{t("settings.inviteEmail")}</span>
                    <input
                      className="input"
                      type="email"
                      value={inviteEmail}
                      onChange={(e) => setInviteEmail(e.target.value)}
                      placeholder={t("settings.inviteEmail")}
                      required
                    />
                  </label>
                  <label className="field">
                    <span className="sr-only">{t("settings.inviteRole")}</span>
                    <select
                      className="select"
                      value={inviteRole}
                      onChange={(e) => setInviteRole(e.target.value as Role)}
                    >
                      {ROLES.map((role) => (
                        <option key={role} value={role}>
                          {t(`settings.roles.${role}`)}
                        </option>
                      ))}
                    </select>
                  </label>
                  <button type="submit" className="btn" disabled={invite.isPending}>
                    {invite.isPending && <span className="spinner" />}
                    <Icon name="plus" size={14} />
                    {t("settings.invite")}
                  </button>
                </form>
              </div>
            </Card>
          )}
        </div>

        <Card>
          <CardHeader icon="palette" title={t("settings.appearance")} />
          <div className="card__body stack">
            <div className="field">
              <span className="field__label">{t("settings.colourTheme")}</span>
              <div className="grid" style={{ gridTemplateColumns: "repeat(2, 1fr)", gap: "var(--space-2)" }}>
                {THEMES.map((entry) => (
                  <button
                    key={entry.id}
                    type="button"
                    className="panel row"
                    style={{
                      gap: "var(--space-2)",
                      cursor: "pointer",
                      borderColor: theme === entry.id ? "var(--primary)" : undefined,
                      textAlign: "left",
                    }}
                    onClick={() => setTheme(entry.id)}
                  >
                    <span className="swatch" aria-hidden="true">
                      {entry.swatch.map((colour) => (
                        <i key={colour} style={{ background: colour }} />
                      ))}
                    </span>
                    <span className="grow small">{t(`settings.themes.${entry.id}`)}</span>
                    {theme === entry.id && <Icon name="check" size={14} />}
                  </button>
                ))}
              </div>
            </div>

            <div className="field">
              <span className="field__label">{t("settings.mode")}</span>
              <div className="row" style={{ gap: "var(--space-2)" }}>
                {(["light", "dark", "system"] as ModePreference[]).map((option) => (
                  <button
                    key={option}
                    type="button"
                    className={`btn btn--sm ${mode === option ? "" : "btn--secondary"}`}
                    onClick={() => setMode(option)}
                  >
                    {t(
                      option === "light"
                        ? "settings.modeLight"
                        : option === "dark"
                          ? "settings.modeDark"
                          : "settings.modeSystem",
                    )}
                  </button>
                ))}
              </div>
            </div>

            <div className="field">
              <span className="field__label">{t("nav.language")}</span>
              <div className="row" style={{ gap: "var(--space-2)" }}>
                {LANGUAGES.map((language) => (
                  <button
                    key={language.code}
                    type="button"
                    className={`btn btn--sm ${
                      i18n.language.startsWith(language.code) ? "" : "btn--secondary"
                    }`}
                    onClick={() => {
                      void i18n.changeLanguage(language.code as LanguageCode);
                      persistLanguage(language.code as LanguageCode);
                    }}
                  >
                    {language.label}
                  </button>
                ))}
              </div>
            </div>
          </div>
        </Card>
      </div>
    </>
  );
}

function Row({ label, value }: { label: string; value: string }) {
  return (
    <div className="row row--between small">
      <span className="muted">{label}</span>
      <strong>{value}</strong>
    </div>
  );
}
