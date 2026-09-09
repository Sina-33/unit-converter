import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";

/**
 * Theme state: a palette family and a light/dark mode, persisted separately.
 *
 * Keeping them independent means "I like Forest Sage" and "I work in the dark"
 * are two preferences rather than twelve named themes the user has to pick
 * between. `system` mode follows the OS and keeps following it, so a laptop
 * that switches at sunset switches the app with it.
 */

export const THEMES = [
  { id: "executive-navy", swatch: ["#1f3a5f", "#4d7c6a", "#f4f6f9"] },
  { id: "ocean-teal", swatch: ["#1c5f5c", "#b5732f", "#f2f7f7"] },
  { id: "forest-sage", swatch: ["#33553a", "#a75f3c", "#f4f6f2"] },
  { id: "warm-sand", swatch: ["#2f4a72", "#96612c", "#f7f4ef"] },
  { id: "plum-slate", swatch: ["#59406b", "#386b74", "#f6f4f7"] },
  { id: "graphite-copper", swatch: ["#3c4046", "#a35c33", "#f5f5f6"] },
] as const;

export type ThemeId = (typeof THEMES)[number]["id"];
export type ModePreference = "light" | "dark" | "system";

const THEME_KEY = "agentos.theme";
const MODE_KEY = "agentos.mode";
const DEFAULT_THEME: ThemeId = "executive-navy";

interface ThemeContextValue {
  theme: ThemeId;
  mode: ModePreference;
  /** The mode actually in effect once `system` is resolved. */
  resolvedMode: "light" | "dark";
  setTheme: (theme: ThemeId) => void;
  setMode: (mode: ModePreference) => void;
}

const ThemeContext = createContext<ThemeContextValue | null>(null);

function read<T extends string>(key: string, allowed: readonly T[], fallback: T): T {
  try {
    const value = localStorage.getItem(key);
    if (value && (allowed as readonly string[]).includes(value)) return value as T;
  } catch {
    /* storage blocked */
  }
  return fallback;
}

function write(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    /* preference is session-only */
  }
}

const THEME_IDS = THEMES.map((t) => t.id);
const MODES: ModePreference[] = ["light", "dark", "system"];

export function ThemeProvider({ children }: { children: ReactNode }) {
  const [theme, setThemeState] = useState<ThemeId>(() =>
    read<ThemeId>(THEME_KEY, THEME_IDS, DEFAULT_THEME),
  );
  const [mode, setModeState] = useState<ModePreference>(() =>
    read<ModePreference>(MODE_KEY, MODES, "system"),
  );
  const [systemDark, setSystemDark] = useState(
    () => window.matchMedia?.("(prefers-color-scheme: dark)").matches ?? false,
  );

  useEffect(() => {
    const query = window.matchMedia?.("(prefers-color-scheme: dark)");
    if (!query) return;
    const handler = (event: MediaQueryListEvent) => setSystemDark(event.matches);
    query.addEventListener("change", handler);
    return () => query.removeEventListener("change", handler);
  }, []);

  const resolvedMode: "light" | "dark" =
    mode === "system" ? (systemDark ? "dark" : "light") : mode;

  useEffect(() => {
    const root = document.documentElement;
    root.dataset.theme = theme;
    root.dataset.mode = resolvedMode;
    // Tells the browser which built-in control colours to use, so native
    // scrollbars and form widgets do not stay light inside a dark theme.
    root.style.colorScheme = resolvedMode;
  }, [theme, resolvedMode]);

  const setTheme = useCallback((next: ThemeId) => {
    setThemeState(next);
    write(THEME_KEY, next);
  }, []);

  const setMode = useCallback((next: ModePreference) => {
    setModeState(next);
    write(MODE_KEY, next);
  }, []);

  const value = useMemo(
    () => ({ theme, mode, resolvedMode, setTheme, setMode }),
    [theme, mode, resolvedMode, setTheme, setMode],
  );

  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
}

export function useTheme(): ThemeContextValue {
  const context = useContext(ThemeContext);
  if (!context) throw new Error("useTheme must be used inside ThemeProvider");
  return context;
}
