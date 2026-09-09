import i18n from "i18next";
import { initReactI18next } from "react-i18next";

import en from "./en.json";
import fr from "./fr.json";

/**
 * Localisation.
 *
 * Both catalogues are bundled rather than lazily fetched: together they are
 * about 20 KB and switching language must be instant, not a network round trip
 * that flashes untranslated keys. A third language would be the point to move
 * to a backend loader.
 *
 * No component holds a literal user-facing string. Every label, status, error
 * and empty state resolves through a key here, which is what makes adding a
 * locale a translation job rather than a code change.
 */

export const LANGUAGES = [
  { code: "en", label: "English" },
  { code: "fr", label: "Français" },
] as const;

export type LanguageCode = (typeof LANGUAGES)[number]["code"];

const STORAGE_KEY = "agentos.language";

export function storedLanguage(): LanguageCode {
  try {
    const stored = localStorage.getItem(STORAGE_KEY);
    if (stored && LANGUAGES.some((l) => l.code === stored)) return stored as LanguageCode;
  } catch {
    /* storage blocked; fall through to the browser preference */
  }
  const browser = navigator.language?.slice(0, 2).toLowerCase();
  return browser === "fr" ? "fr" : "en";
}

export function persistLanguage(code: LanguageCode) {
  try {
    localStorage.setItem(STORAGE_KEY, code);
  } catch {
    /* a session-only preference is an acceptable degradation */
  }
  document.documentElement.lang = code;
}

void i18n.use(initReactI18next).init({
  resources: {
    en: { translation: en },
    fr: { translation: fr },
  },
  lng: storedLanguage(),
  fallbackLng: "en",
  interpolation: {
    // React escapes for us; i18next escaping on top of that would render
    // "&amp;" in ordinary prose.
    escapeValue: false,
  },
  returnNull: false,
});

document.documentElement.lang = i18n.language;

export default i18n;
