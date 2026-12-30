import { useEffect, useState } from "react";

export type Route =
  | { page: "home" }
  | { page: "workflows"; id?: string }
  | { page: "executions"; id?: string }
  | { page: "events" }
  | { page: "approvals" }
  | { page: "agents" }
  | { page: "system" }
  | { page: "usage" }
  | { page: "members" }
  | { page: "connections" }
  | { page: "account" };

const uuidPattern = /^[0-9a-f-]{36}$/;
const topPages = new Set([
  "approvals",
  "events",
  "agents",
  "system",
  "usage",
  "members",
  "connections",
  "account",
]);

let guard: (() => boolean) | null = null;
let currentLocation =
  typeof window !== "undefined"
    ? window.location.pathname + window.location.search
    : "/";
let popstateInstalled = false;

function notify() {
  window.dispatchEvent(new CustomEvent("brightflow:navigate"));
}

function ensurePopstateListener() {
  if (popstateInstalled || typeof window === "undefined") return;
  popstateInstalled = true;
  window.addEventListener("popstate", () => {
    if (guard && !guard()) {
      window.history.pushState(null, "", currentLocation);
      return;
    }
    currentLocation = window.location.pathname + window.location.search;
    notify();
  });
}

export function isKnownRoute(pathname: string): boolean {
  const clean = pathname.replace(/\/+$/, "") || "/";
  if (clean === "/") return true;
  const parts = clean.split("/").filter(Boolean);
  if (parts.length === 1) {
    return (
      parts[0] === "workflows" ||
      parts[0] === "executions" ||
      topPages.has(parts[0])
    );
  }
  if (parts.length === 2) {
    return parts[0] === "workflows" || parts[0] === "executions";
  }
  return false;
}

export function parseRoute(pathname: string): Route {
  const clean = pathname.replace(/\/+$/, "") || "/";
  if (clean === "/") return { page: "home" };
  const parts = clean.split("/").filter(Boolean);
  if (parts[0] === "workflows" && parts.length <= 2) {
    const id = parts[1];
    return id && uuidPattern.test(id)
      ? { page: "workflows", id }
      : { page: "workflows" };
  }
  if (parts[0] === "executions" && parts.length <= 2) {
    const id = parts[1];
    return id && uuidPattern.test(id)
      ? { page: "executions", id }
      : { page: "executions" };
  }
  if (parts.length === 1 && topPages.has(parts[0])) {
    return {
      page: parts[0] as
        | "events"
        | "approvals"
        | "agents"
        | "system"
        | "usage"
        | "members"
        | "connections"
        | "account",
    };
  }
  return { page: "home" };
}

export function routePath(route: Route): string {
  switch (route.page) {
    case "home":
      return "/";
    case "workflows":
      return route.id ? `/workflows/${route.id}` : "/workflows";
    case "executions":
      return route.id ? `/executions/${route.id}` : "/executions";
    default:
      return `/${route.page}`;
  }
}

export function setNavigationGuard(fn: (() => boolean) | null): void {
  guard = fn;
}

export function navigate(
  route: Route,
  options?: { replace?: boolean; force?: boolean; search?: string },
): void {
  if (!options?.replace && !options?.force && guard && !guard()) {
    return;
  }
  const target = routePath(route) + (options?.search ?? "");
  const current = window.location.pathname + window.location.search;
  if (options?.replace) {
    window.history.replaceState(null, "", target);
  } else if (current !== target) {
    window.history.pushState(null, "", target);
  }
  currentLocation = window.location.pathname + window.location.search;
  notify();
  if (!options?.replace) {
    document.getElementById("main-content")?.focus({ preventScroll: false });
  }
}

export function useRoute(): Route {
  const [route, setRoute] = useState<Route>(() =>
    parseRoute(window.location.pathname),
  );
  useEffect(() => {
    ensurePopstateListener();
    currentLocation = window.location.pathname + window.location.search;
    const sync = () => setRoute(parseRoute(window.location.pathname));
    window.addEventListener("popstate", sync);
    window.addEventListener("brightflow:navigate", sync);
    return () => {
      window.removeEventListener("popstate", sync);
      window.removeEventListener("brightflow:navigate", sync);
    };
  }, []);
  return route;
}
