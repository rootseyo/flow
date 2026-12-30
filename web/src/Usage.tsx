import { useEffect, useState } from "react";
import { ArrowLeft, RefreshCw } from "lucide-react";
import type { TFunction } from "i18next";
import type { components } from "./api/schema";
import { ApiError, request } from "./api/client";
import i18n from "./locale";

export type WorkspaceUsage = components["schemas"]["WorkspaceUsage"];

const metrics = [
  ["usage_connections", "connections"],
  ["usage_active_workflows", "activeWorkflows"],
  ["usage_monthly_executions", "monthlyExecutions"],
] as const;

/** Shared usage and quota card rendered on both System health (self-hosted) and Usage (SaaS). */
export function UsagePanel({
  usage,
  t,
  showUpgrade = false,
}: {
  usage: WorkspaceUsage;
  t: TFunction;
  showUpgrade?: boolean;
}) {
  const anyNear = metrics.some(([, key]) => {
    const limit = usage.limits[key];
    return limit > 0 && usage[key] / limit >= 0.8;
  });

  return (
    <section className="panel" data-testid="workspace-usage">
      <h2>{t("usage_title")}</h2>
      <div className="usageGrid">
        {metrics.map(([label, key]) => {
          const used = usage[key];
          const limit = usage.limits[key];
          const ratio = limit > 0 ? Math.min(100, Math.round((used / limit) * 100)) : 0;
          const tone =
            limit <= 0 ? "" : used >= limit ? "bad" : ratio >= 80 ? "warn" : "ok";
          return (
            <div key={key} className={"usageCard " + tone}>
              <div className="usageCardHead">
                <span>{t(label)}</span>
                <strong>
                  {limit > 0
                    ? t("usage_of", { used, limit })
                    : t("usage_unlimited", { used })}
                </strong>
              </div>
              {limit > 0 && (
                <>
                  <progress
                    className={"checklistProgress usageProgress " + tone}
                    max={limit}
                    value={Math.min(used, limit)}
                    aria-label={t(label)}
                  />
                  <small className="hint">{ratio}%</small>
                </>
              )}
            </div>
          );
        })}
      </div>
      {usage.limits.monthlyExecutions > 0 && (
        <p className="hint">{t("usage_note")}</p>
      )}
      {showUpgrade && (
        <div className={"usageCta" + (anyNear ? " warn" : "")}>
          <p>{t(anyNear ? "usage_upgrade_near" : "usage_upgrade_hint")}</p>
        </div>
      )}
    </section>
  );
}

/** Dedicated SaaS workspace usage and limits screen. */
export function Usage({ lang, back }: { lang: string; back: () => void }) {
  const t = i18n.getFixedT(lang);
  const [usage, setUsage] = useState<WorkspaceUsage | null>(null);
  const [checkedAt, setCheckedAt] = useState<Date | null>(null);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");

  async function load() {
    setBusy(true);
    try {
      setUsage(await request<WorkspaceUsage>("workspace/usage"));
      setCheckedAt(new Date());
      setError("");
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(code) ? code : "failed");
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 30000);
    return () => window.clearInterval(timer);
  }, []);

  return (
    <>
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <h1>{t("usage_page")}</h1>
      <p className="sub">{t("usage_page_sub")}</p>
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
      <div className="connectionHeader">
        <span className="hint">
          {checkedAt
            ? t("checked_at", {
                time: checkedAt.toLocaleTimeString(lang),
              })
            : t("loading")}
        </span>
        <button
          className="secondary"
          disabled={busy}
          onClick={() => void load()}
        >
          <RefreshCw size={14} />
          {t("refresh")}
        </button>
      </div>
      {usage && <UsagePanel usage={usage} t={t} showUpgrade />}
    </>
  );
}
