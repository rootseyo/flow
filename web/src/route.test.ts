import { afterEach, expect, test } from "vitest";
import {
  isKnownRoute,
  navigate,
  parseRoute,
  routePath,
  setNavigationGuard,
  type Route,
} from "./route";

afterEach(() => {
  setNavigationGuard(null);
  window.history.replaceState(null, "", "/");
});

test("parseRoute and routePath round-trip all supported routes", () => {
  const uuid = "12345678-1234-1234-1234-123456789abc";
  const routes: Route[] = [
    { page: "home" },
    { page: "workflows" },
    { page: "workflows", id: uuid },
    { page: "executions" },
    { page: "executions", id: uuid },
    { page: "events" },
    { page: "agents" },
    { page: "system" },
    { page: "usage" },
    { page: "members" },
    { page: "connections" },
    { page: "account" },
  ];
  for (const r of routes) {
    const path = routePath(r);
    expect(parseRoute(path)).toEqual(r);
    expect(parseRoute(path + "/")).toEqual(r);
    expect(isKnownRoute(path)).toBe(true);
  }
});

test("parseRoute strips invalid uuid and falls back to home for unknown paths", () => {
  expect(parseRoute("/workflows/not-a-uuid")).toEqual({ page: "workflows" });
  expect(parseRoute("/executions/123")).toEqual({ page: "executions" });
  expect(parseRoute("/unknown/path")).toEqual({ page: "home" });
  expect(isKnownRoute("/unknown/path")).toBe(false);
});

test("navigate does not change history or pathname when guard returns false", () => {
  window.history.pushState(null, "", "/workflows");
  const beforeLen = window.history.length;
  setNavigationGuard(() => false);
  navigate({ page: "home" });
  expect(window.location.pathname).toBe("/workflows");
  expect(window.history.length).toBe(beforeLen);
});
