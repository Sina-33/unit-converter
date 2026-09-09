import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { NavLink, Outlet, useLocation } from "react-router-dom";

import { useOverview } from "../api/hooks";
import { LANGUAGES, persistLanguage, type LanguageCode } from "../i18n";
import { useAuth } from "../providers/AuthProvider";
import { THEMES, useTheme, type ModePreference } from "../providers/ThemeProvider";
import { Icon, type IconName } from "./Icon";
import { Menu } from "./ui";

interface NavEntry {
  to: string;
  labelKey: string;
  icon: IconName;
  /** Hidden entirely for roles that would only get a 403. */
  adminOnly?: boolean;
  badge?: number;
}

export function Shell() {
  const { t, i18n } = useTranslation();
  const { user, workspace, organization, organizations, selectWorkspace, signOut } = useAuth();
  const { theme, mode, setTheme, setMode } = useTheme();
  const location = useLocation();
  const [navOpen, setNavOpen] = useState(false);
  const overview = useOverview();

  // The mobile drawer closes on navigation; leaving it open over the new page
  // is the classic bug.
  useEffect(() => setNavOpen(false), [location.pathname]);

  const isAdmin = workspace?.role === "admin" || workspace?.role === "owner";
  const pending = overview.data?.pending_approvals ?? 0;

  const groups: { labelKey: string; items: NavEntry[] }[] = [
    {
      labelKey: "nav.sectionWork",
      items: [
        { to: "/", labelKey: "nav.dashboard", icon: "dashboard" },
        { to: "/missions", labelKey: "nav.missions", icon: "mission" },
        { to: "/approvals", labelKey: "nav.approvals", icon: "approval", badge: pending },
      ],
    },
    {
      labelKey: "nav.sectionKnowledge",
      items: [
        { to: "/knowledge", labelKey: "nav.knowledge", icon: "knowledge" },
        { to: "/reports", labelKey: "nav.reports", icon: "report" },
        { to: "/artifacts", labelKey: "nav.artifacts", icon: "file" },
      ],
    },
    {
      labelKey: "nav.sectionOperate",
      items: [
        { to: "/tools", labelKey: "nav.tools", icon: "tool" },
        { to: "/diagnostics", labelKey: "nav.diagnostics", icon: "diagnostics", adminOnly: true },
        { to: "/evaluations", labelKey: "nav.evaluations", icon: "evaluation", adminOnly: true },
      ],
    },
    {
      labelKey: "nav.sectionAdmin",
      items: [
        { to: "/usage", labelKey: "nav.usage", icon: "usage" },
        { to: "/audit", labelKey: "nav.audit", icon: "audit", adminOnly: true },
        { to: "/settings", labelKey: "nav.settings", icon: "settings" },
      ],
    },
  ];

  const changeLanguage = (code: LanguageCode) => {
    void i18n.changeLanguage(code);
    persistLanguage(code);
  };

  const title = currentTitle(location.pathname, t);

  return (
    <div className="shell">
      <a className="skip-link" href="#main-content">
        {t("nav.dashboard")}
      </a>

      <nav className="sidebar" data-open={navOpen} aria-label={t("common.menu")}>
        <div className="sidebar__brand">
          <span className="sidebar__mark" aria-hidden="true">
            AO
          </span>
          <span className="sidebar__wordmark">
            <strong>{t("common.appName")}</strong>
            <span>{workspace?.name ?? t("common.tagline")}</span>
          </span>
          <button
            type="button"
            className="icon-btn sidebar__close"
            onClick={() => setNavOpen(false)}
            aria-label={t("common.close")}
            style={{ marginLeft: "auto" }}
          >
            <Icon name="x" />
          </button>
        </div>

        {groups.map((group) => {
          const items = group.items.filter((item) => !item.adminOnly || isAdmin);
          if (items.length === 0) return null;
          return (
            <div key={group.labelKey} className="nav-group">
              <div className="nav-group__label">{t(group.labelKey)}</div>
              {items.map((item) => (
                <NavLink
                  key={item.to}
                  to={item.to}
                  end={item.to === "/"}
                  className="nav-item"
                >
                  <Icon name={item.icon} className="nav-item__icon" />
                  <span className="truncate">{t(item.labelKey)}</span>
                  {item.badge ? <span className="nav-item__badge">{item.badge}</span> : null}
                </NavLink>
              ))}
            </div>
          );
        })}

        <div className="sidebar__footer">
          {organizations.length > 0 && (
            <label className="field">
              <span className="sr-only">{t("settings.workspace")}</span>
              <select
                className="select"
                value={workspace?.id ?? ""}
                onChange={(event) => selectWorkspace(event.target.value)}
              >
                {organizations.map((org) => (
                  <optgroup key={org.id} label={org.name}>
                    {org.workspaces.map((ws) => (
                      <option key={ws.id} value={ws.id}>
                        {ws.name}
                      </option>
                    ))}
                  </optgroup>
                ))}
              </select>
            </label>
          )}
          <div className="row" style={{ padding: "0 var(--space-2)" }}>
            <div className="grow" style={{ minWidth: 0 }}>
              <div className="small truncate" style={{ fontWeight: 550 }}>
                {user?.display_name}
              </div>
              <div className="xs subtle truncate">{organization?.name}</div>
            </div>
            <button
              type="button"
              className="icon-btn"
              onClick={() => void signOut()}
              aria-label={t("nav.signOut")}
              title={t("nav.signOut")}
            >
              <Icon name="logout" />
            </button>
          </div>
        </div>
      </nav>

      {navOpen && (
        <button
          type="button"
          className="scrim"
          onClick={() => setNavOpen(false)}
          aria-label={t("common.close")}
        />
      )}

      <div className="main">
        <header className="topbar">
          <button
            type="button"
            className="icon-btn menu-toggle"
            onClick={() => setNavOpen(true)}
            aria-label={t("common.menu")}
          >
            <Icon name="menu" />
          </button>
          <span className="topbar__title">{title}</span>
          <span className="topbar__spacer" />

          <Menu label={t("nav.theme")} icon="palette">
            {(close) => (
              <>
                <div className="menu__label">{t("settings.colourTheme")}</div>
                {THEMES.map((entry) => (
                  <button
                    key={entry.id}
                    type="button"
                    role="menuitemradio"
                    aria-checked={theme === entry.id}
                    className="menu__item"
                    onClick={() => {
                      setTheme(entry.id);
                      close();
                    }}
                  >
                    <span className="swatch" aria-hidden="true">
                      {entry.swatch.map((colour) => (
                        <i key={colour} style={{ background: colour }} />
                      ))}
                    </span>
                    <span className="grow">{t(`settings.themes.${entry.id}`)}</span>
                    {theme === entry.id && <Icon name="check" size={14} />}
                  </button>
                ))}
                <div className="menu__separator" />
                <div className="menu__label">{t("settings.mode")}</div>
                {(["light", "dark", "system"] as ModePreference[]).map((option) => (
                  <button
                    key={option}
                    type="button"
                    role="menuitemradio"
                    aria-checked={mode === option}
                    className="menu__item"
                    onClick={() => {
                      setMode(option);
                      close();
                    }}
                  >
                    <span className="grow">
                      {t(
                        option === "light"
                          ? "settings.modeLight"
                          : option === "dark"
                            ? "settings.modeDark"
                            : "settings.modeSystem",
                      )}
                    </span>
                    {mode === option && <Icon name="check" size={14} />}
                  </button>
                ))}
              </>
            )}
          </Menu>

          <Menu label={t("nav.language")} icon="globe">
            {(close) => (
              <>
                <div className="menu__label">{t("nav.language")}</div>
                {LANGUAGES.map((language) => (
                  <button
                    key={language.code}
                    type="button"
                    role="menuitemradio"
                    aria-checked={i18n.language.startsWith(language.code)}
                    className="menu__item"
                    onClick={() => {
                      changeLanguage(language.code);
                      close();
                    }}
                  >
                    <span className="grow">{language.label}</span>
                    {i18n.language.startsWith(language.code) && <Icon name="check" size={14} />}
                  </button>
                ))}
              </>
            )}
          </Menu>
        </header>

        <main id="main-content" className="content">
          <Outlet />
        </main>
      </div>
    </div>
  );
}

function currentTitle(pathname: string, t: (key: string) => string): string {
  if (pathname === "/") return t("nav.dashboard");
  const segment = pathname.split("/")[1] ?? "";
  const map: Record<string, string> = {
    missions: "nav.missions",
    approvals: "nav.approvals",
    knowledge: "nav.knowledge",
    reports: "nav.reports",
    artifacts: "nav.artifacts",
    tools: "nav.tools",
    diagnostics: "nav.diagnostics",
    evaluations: "nav.evaluations",
    usage: "nav.usage",
    audit: "nav.audit",
    settings: "nav.settings",
  };
  const key = map[segment];
  return key ? t(key) : t("common.appName");
}
