import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Navigate } from "react-router-dom";

import { ApiError } from "../api/client";
import { Icon } from "../components/Icon";
import { LANGUAGES, persistLanguage, type LanguageCode } from "../i18n";
import { useAuth } from "../providers/AuthProvider";
import { THEMES, useTheme } from "../providers/ThemeProvider";

/**
 * Sign in and registration on one screen.
 *
 * Registration creates the organization and its first workspace in the same
 * request, so a first-time evaluator reaches a usable product in one step
 * rather than three.
 */
export function SignIn() {
  const { t, i18n } = useTranslation();
  const { user, ready, signIn, register } = useAuth();
  const { theme, setTheme } = useTheme();

  const [mode, setMode] = useState<"signin" | "register">("signin");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [displayName, setDisplayName] = useState("");
  const [organizationName, setOrganizationName] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);

  if (ready && user) return <Navigate to="/" replace />;

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    setFieldErrors({});
    setBusy(true);
    try {
      if (mode === "signin") {
        await signIn(email.trim(), password);
      } else {
        await register({
          email: email.trim(),
          password,
          display_name: displayName.trim(),
          organization_name: organizationName.trim(),
        });
      }
    } catch (caught) {
      if (caught instanceof ApiError) {
        setError(caught.message);
        setFieldErrors(caught.fields);
      } else {
        setError(t("errors.network"));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="auth">
      <aside className="auth__aside">
        <div className="row" style={{ gap: "var(--space-3)" }}>
          <span className="sidebar__mark" aria-hidden="true">
            AO
          </span>
          <strong style={{ fontSize: "var(--text-lg)" }}>{t("common.appName")}</strong>
        </div>
        <h1>{t("auth.heroTitle")}</h1>
        <p>{t("auth.heroBody")}</p>
        <ul className="auth__points">
          {["point1", "point2", "point3", "point4"].map((key) => (
            <li key={key}>
              <Icon name="check" />
              <span>{t(`auth.${key}`)}</span>
            </li>
          ))}
        </ul>
      </aside>

      <div className="auth__main">
        <div className="auth__form">
          <div className="row row--between" style={{ marginBottom: "var(--space-6)" }}>
            <div>
              <h1 style={{ fontSize: "var(--text-xl)" }}>
                {mode === "signin" ? t("auth.signInTitle") : t("auth.registerTitle")}
              </h1>
              <p className="muted small" style={{ marginTop: 4 }}>
                {mode === "signin" ? t("auth.signInSubtitle") : t("auth.registerSubtitle")}
              </p>
            </div>
          </div>

          <form className="stack" onSubmit={submit} noValidate>
            {mode === "register" && (
              <>
                <label className="field">
                  <span className="field__label">{t("auth.displayName")}</span>
                  <input
                    className="input"
                    value={displayName}
                    onChange={(event) => setDisplayName(event.target.value)}
                    autoComplete="name"
                    required
                  />
                </label>
                <label className="field">
                  <span className="field__label">{t("auth.organizationName")}</span>
                  <input
                    className="input"
                    value={organizationName}
                    onChange={(event) => setOrganizationName(event.target.value)}
                    autoComplete="organization"
                    required
                  />
                </label>
              </>
            )}

            <label className="field">
              <span className="field__label">{t("auth.email")}</span>
              <input
                className="input"
                type="email"
                value={email}
                onChange={(event) => setEmail(event.target.value)}
                autoComplete="email"
                aria-invalid={Boolean(fieldErrors.email)}
                required
              />
              {fieldErrors.email && <span className="field__error">{fieldErrors.email}</span>}
            </label>

            <label className="field">
              <span className="field__label">{t("auth.password")}</span>
              <input
                className="input"
                type="password"
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                autoComplete={mode === "signin" ? "current-password" : "new-password"}
                aria-invalid={Boolean(fieldErrors.password)}
                required
              />
              {mode === "register" && <span className="field__hint">{t("auth.passwordHint")}</span>}
              {fieldErrors.password && (
                <span className="field__error">{fieldErrors.password}</span>
              )}
            </label>

            {error && (
              <div className="panel" role="alert" style={{ borderColor: "var(--danger)" }}>
                <div className="row" style={{ gap: "var(--space-2)" }}>
                  <Icon name="alert" size={16} />
                  <span className="small">{error}</span>
                </div>
              </div>
            )}

            <button type="submit" className="btn btn--lg btn--block" disabled={busy}>
              {busy && <span className="spinner" />}
              {busy
                ? mode === "signin"
                  ? t("auth.signingIn")
                  : t("auth.creating")
                : mode === "signin"
                  ? t("auth.signIn")
                  : t("auth.register")}
            </button>
          </form>

          <div className="row row--between" style={{ marginTop: "var(--space-5)" }}>
            <button
              type="button"
              className="btn btn--ghost btn--sm"
              onClick={() => {
                setMode(mode === "signin" ? "register" : "signin");
                setError(null);
                setFieldErrors({});
              }}
            >
              {mode === "signin" ? t("auth.noAccount") : t("auth.haveAccount")}
            </button>

            <div className="row" style={{ gap: "var(--space-2)" }}>
              <label className="sr-only" htmlFor="auth-language">
                {t("nav.language")}
              </label>
              <select
                id="auth-language"
                className="select"
                style={{ width: "auto", height: 28, padding: "0 26px 0 8px", fontSize: "var(--text-xs)" }}
                value={i18n.language.slice(0, 2)}
                onChange={(event) => {
                  const code = event.target.value as LanguageCode;
                  void i18n.changeLanguage(code);
                  persistLanguage(code);
                }}
              >
                {LANGUAGES.map((language) => (
                  <option key={language.code} value={language.code}>
                    {language.label}
                  </option>
                ))}
              </select>

              <label className="sr-only" htmlFor="auth-theme">
                {t("settings.colourTheme")}
              </label>
              <select
                id="auth-theme"
                className="select"
                style={{ width: "auto", height: 28, padding: "0 26px 0 8px", fontSize: "var(--text-xs)" }}
                value={theme}
                onChange={(event) => setTheme(event.target.value as (typeof THEMES)[number]["id"])}
              >
                {THEMES.map((entry) => (
                  <option key={entry.id} value={entry.id}>
                    {t(`settings.themes.${entry.id}`)}
                  </option>
                ))}
              </select>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
