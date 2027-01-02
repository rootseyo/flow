import { afterEach, expect, test, vi } from "vitest";
import { detectLanguage, en, ko, storedLanguage } from "./locale";

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

test("detectLanguage picks ko or en from navigator.languages order", () => {
  vi.stubGlobal("navigator", { languages: ["ko-KR", "en-US"], language: "en-US" });
  expect(detectLanguage()).toBe("ko");

  vi.stubGlobal("navigator", { languages: ["en-US", "ko"], language: "ko" });
  expect(detectLanguage()).toBe("en");

  vi.stubGlobal("navigator", { languages: ["ja-JP", "fr-FR"], language: "ja" });
  expect(detectLanguage()).toBe("en");
});

test("storedLanguage ignores invalid values and storage errors", () => {
  localStorage.setItem("language", "ko");
  expect(storedLanguage()).toBe("ko");

  localStorage.setItem("language", "fr");
  expect(storedLanguage()).toBeNull();

  vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
    throw new Error("denied");
  });
  expect(storedLanguage()).toBeNull();
  vi.restoreAllMocks();
});

function placeholders(text: string): string[] {
  const matches = text.match(/\{\{\s*[^}]+\s*\}\}/g) ?? [];
  return [...new Set(matches.map((m) => m.replace(/\s+/g, "")))].sort();
}

test("en and ko locales have identical keys and no empty values", () => {
  const enKeys = Object.keys(en).sort();
  const koKeys = Object.keys(ko).sort();
  expect(koKeys).toEqual(enKeys);

  const emptyEn = enKeys.filter((k) => en[k as keyof typeof en].trim() === "");
  const emptyKo = koKeys.filter((k) => ko[k as keyof typeof ko].trim() === "");
  expect(emptyEn).toEqual([]);
  expect(emptyKo).toEqual([]);
});

test("en and ko translations preserve the same interpolation placeholders", () => {
  const mismatches: string[] = [];
  for (const key of Object.keys(en) as (keyof typeof en)[]) {
    const enVars = placeholders(en[key]);
    const koVars = placeholders(ko[key]);
    if (JSON.stringify(enVars) !== JSON.stringify(koVars)) {
      mismatches.push(`${key}: en=${JSON.stringify(enVars)} ko=${JSON.stringify(koVars)}`);
    }
  }
  expect(mismatches).toEqual([]);
});
