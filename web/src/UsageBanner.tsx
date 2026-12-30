import { useEffect, useState } from "react";
import { request } from "./api/client";
import type { components } from "./api/schema";
import i18n from "./locale";
import { navigate } from "./route";

type WorkspaceUsage = components["schemas"]["WorkspaceUsage"];
type UsageKey = "connections" | "activeWorkflows" | "monthlyExecutions";
type Level = "warning" | "reached";

const messageKeys: Record<UsageKey, Record<Level, string>> = {
  monthlyExecutions: {
    warning: "usage_warning_executions",
    reached: "usage_reached_executions",
  },
  activeWorkflows: {
    warning: "usage_warning_activeWorkflows",
    reached: "usage_reached_activeWorkflows",
  },
  connections: {
    warning: "usage_warning_connections",
    reached: "usage_reached_connections",
  },
};

function dismissKey(workspaceId: string, key: UsageKey, level: Level): string {
  return `usage_banner_dismissed:${workspaceId}:${key}:${level}`;
}

function isDismissed(workspaceId: string, key: UsageKey, level: Level): boolean {
  try {
    return sessionStorage.getItem(dismissKey(workspaceId, key, level)) === "1";
  } catch {
    return false;
  }
}

function markDismissed(workspaceId: string, key: UsageKey, level: Level): void {
  try {
    sessionStorage.setItem(dismissKey(workspaceId, key, level), "1");
  } catch {
    // Ignore restricted sessionStorage.
  }
}

export function pickHighestUsage(usage: WorkspaceUsage): {
  key: UsageKey;
  level: Level;
  used: number;
  limit: number;
  ratio: number;
} | null {
  if (!usage?.limits) return null;
  const keys: UsageKey[] = [
    "monthlyExecutions",
    "activeWorkflows",
    "connections",
  ];
  let best: {
    key: UsageKey;
    level: Level;
    used: number;
    limit: number;
    ratio: number;
  } | null = null;
  for (const key of keys) {
    const limit = usage.limits[key];
    if (limit <= 0) continue;
    const used = usage[key];
    const ratio = used / limit;
    if (ratio < 0.8) continue;
    const level: Level = ratio >= 1 ? "reached" : "warning";
    if (
      !best ||
      (level === "reached" && best.level !== "reached") ||
      (level === best.level && ratio > best.ratio)
    ) {
      best = { key, level, used, limit, ratio };
    }
  }
  return best;
}

export function UsageBanner({
  lang,
  workspaceId,
  selfHosted,
}: {
  lang: string;
  workspaceId: string;
  selfHosted?: boolean;
}) {
  const t = i18n.getFixedT(lang);
  const [usage, setUsage] = useState<WorkspaceUsage | null>(null);
  const [, setDismissedTick] = useState(0);

  useEffect(() => {
    let cancelled = false;
    const load = () => {
      void request<WorkspaceUsage>("workspace/usage")
        .then((data) => {
          if (!cancelled) setUsage(data);
        })
        .catch(() => {
          if (!cancelled) setUsage(null);
        });
    };
    load();
    const timer = window.setInterval(load, 5 * 60 * 1000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [workspaceId]);

  if (!usage) return null;
  const hit = pickHighestUsage(usage);
  if (!hit || isDismissed(workspaceId, hit.key, hit.level)) return null;

  return (
    <div
      className={
        "usageBanner " + (hit.level === "reached" ? "error" : "warning")
      }
      role={hit.level === "reached" ? "alert" : "status"}
    >
      <span>
        {t(messageKeys[hit.key][hit.level], {
          used: hit.used,
          limit: hit.limit,
        })}
      </span>
      <div className="usageBannerActions">
        <button
          type="button"
          className="secondary"
          onClick={() => navigate({ page: selfHosted ? "system" : "usage" })}
        >
          {t("usage_view")}
        </button>
        <button
          type="button"
          className="quiet"
          onClick={() => {
            markDismissed(workspaceId, hit.key, hit.level);
            setDismissedTick((n) => n + 1);
          }}
        >
          {t("dismiss")}
        </button>
      </div>
    </div>
  );
}
