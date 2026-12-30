import { useEffect, useState } from "react";
import { ArrowLeft, RefreshCw } from "lucide-react";
import type { components } from "./api/schema";
import { ApiError, request } from "./api/client";
import i18n from "./locale";
import { UsagePanel, type WorkspaceUsage } from "./Usage";

type Health = components["schemas"]["SystemHealth"];

/** Operational checks for the instance and this workspace. */
export function System({ lang, back }: { lang: string; back: () => void }) {
  const t = i18n.getFixedT(lang);
  const [health, setHealth] = useState<Health | null>(null);
  const [usage, setUsage] = useState<WorkspaceUsage | null>(null);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");

  async function load() {
    setBusy(true);
    try {
      const [h, u] = await Promise.all([
        request<Health>("system/health"),
        request<WorkspaceUsage>("workspace/usage"),
      ]);
      setHealth(h);
      setUsage(u);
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
    const timer = window.setInterval(() => void load(), 15000);
    return () => window.clearInterval(timer);
  }, []);

  const show = (key: string, value: unknown) => {
    if (value === null || value === undefined) return "—";
    if (typeof value === "boolean") return t(value ? "yes" : "no");
    if (key.endsWith("At") && typeof value === "string")
      return new Date(value).toLocaleString(lang);
    return String(value);
  };

  return (
    <>
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <h1>{t("system_health")}</h1>
      <p className="sub">{t("system_health_sub")}</p>
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
      {health && (
        <div className="connectionHeader">
          <strong
            className={"status " + health.status}
            data-testid="overall-health"
          >
            {t("health_" + health.status)}
          </strong>
          <span className="hint">
            {t("checked_at", {
              time: new Date(health.checkedAt).toLocaleTimeString(lang),
            })}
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
      )}
      {usage && <UsagePanel usage={usage} t={t} />}
      <div className="healthGrid">
        {health?.checks.map((c) => (
          <section
            key={c.name}
            className={"panel health " + c.status}
            data-testid={"check-" + c.name}
          >
            <div className="connectionHeader">
              <h2>{t("check_" + c.name)}</h2>
              <span className={"status " + c.status}>
                {t("health_" + c.status)}
              </span>
            </div>
            {c.reason && <p className="hint">{t(c.reason)}</p>}
            <dl className="compact">
              {Object.entries(c.values).map(([key, value]) => (
                <div key={key}>
                  <dt>{t("value_" + key, { defaultValue: key })}</dt>
                  <dd>{show(key, value)}</dd>
                </div>
              ))}
            </dl>
          </section>
        ))}
      </div>
    </>
  );
}
