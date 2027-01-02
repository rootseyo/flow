import i18n from "i18next";
import { en } from "./locales/en";
import { ko } from "./locales/ko";

export { en, ko };
export function storedLanguage(): "en" | "ko" | null {
  try {
    const saved = localStorage.getItem("language");
    return saved === "en" || saved === "ko" ? saved : null;
  } catch {
    return null;
  }
}
export function detectLanguage(): "en" | "ko" {
  try {
    const list =
      typeof navigator !== "undefined"
        ? navigator.languages && navigator.languages.length > 0
          ? navigator.languages
          : navigator.language
            ? [navigator.language]
            : []
        : [];
    for (const raw of list) {
      const lower = raw.toLowerCase();
      if (lower.startsWith("ko")) return "ko";
      if (lower.startsWith("en")) return "en";
    }
  } catch {
    // Ignore restricted navigator access.
  }
  return "en";
}
void i18n.init({
  lng: storedLanguage() ?? detectLanguage(),
  fallbackLng: "en",
  resources: { en: { translation: en }, ko: { translation: ko } },
  initAsync: false,
  // React escapes text; escaping here too would show names like "Kim's" as "Kim&#39;s".
  interpolation: { escapeValue: false },
});
export default i18n;
