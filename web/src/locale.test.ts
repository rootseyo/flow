import { afterEach, expect, test, vi } from "vitest";
import { detectLanguage, storedLanguage } from "./locale";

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
