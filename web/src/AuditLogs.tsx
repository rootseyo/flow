import { useEffect, useState } from "react";
import { ScrollText } from "lucide-react";
import i18n from "./locale";
import { ApiError, request } from "./api/client";
import type { components } from "./api/schema";

type AuditLogEntry = components["schemas"]["AuditLogEntry"];
type AuditPage = { items: AuditLogEntry[]; next?: string };

const FILTERS = [
  { value: "", key: "audit_filter_all" },
  { value: "workflow.", key: "audit_filter_workflow" },
  { value: "connection.", key: "audit_filter_connection" },
  { value: "member.", key: "audit_filter_member" },
  { value: "agent.", key: "audit_filter_agent" },
  { value: "report.", key: "audit_filter_report" },
  { value: "policy.", key: "audit_filter_policy" },
] as const;

function actorLabel(entry: AuditLogEntry, t: ReturnType<typeof i18n.getFixedT>) {
  if (entry.actor === "operator") return t("audit_operator");
  if (entry.actorName && entry.actorEmail) {
    return `${entry.actorName} (${entry.actorEmail})`;
  }
  return entry.actorEmail || entry.actorName || t("audit_deleted_user");
}

function detailSummary(detail?: Record<string, unknown>) {
  if (!detail || Object.keys(detail).length === 0) return "";
  return Object.entries(detail)
    .map(([k, v]) => `${k}: ${typeof v === "string" ? v : JSON.stringify(v)}`)
    .join(", ");
}

/** Administrator-only workspace audit log table with prefix filtering and paging. */
export function AuditLogs({ lang }: { lang: string }) {
  const t = i18n.getFixedT(lang);
  const [filter, setFilter] = useState("");
  const [items, setItems] = useState<AuditLogEntry[]>([]);
  const [next, setNext] = useState<string | undefined>(undefined);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");

  async function load(actionPrefix: string, cursor?: string) {
    setBusy(true);
    setError("");
    try {
      const params = new URLSearchParams();
      params.set("limit", "25");
      if (actionPrefix) params.set("action", actionPrefix);
      if (cursor) params.set("cursor", cursor);
      const data = await request<AuditPage>(`audit-logs?${params.toString()}`);
      setItems((prev) => (cursor ? [...prev, ...data.items] : data.items));
      setNext(data.next || undefined);
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(code) ? code : "failed");
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    void load(filter);
  }, [filter]);

  return (
    <section className="panel" data-testid="audit-logs">
      <div className="panelIntro">
        <h2>
          <ScrollText size={16} aria-hidden="true" /> {t("audit_log_title")}
        </h2>
        <p className="hint">{t("audit_log_sub")}</p>
      </div>
      <div className="field">
        <label htmlFor="audit-action-filter">{t("audit_filter_action")}</label>
        <select
          id="audit-action-filter"
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        >
          {FILTERS.map((f) => (
            <option key={f.value} value={f.value}>
              {t(f.key)}
            </option>
          ))}
        </select>
      </div>
      {error && <p role="alert">{t(error)}</p>}
      {!error && items.length === 0 && !busy && (
        <p className="hint">{t("audit_empty")}</p>
      )}
      {items.length > 0 && (
        <div className="tableWrap">
          <table>
            <thead>
              <tr>
                <th>{t("audit_time")}</th>
                <th>{t("audit_actor")}</th>
                <th>{t("audit_action")}</th>
                <th>{t("audit_resource")}</th>
                <th>{t("audit_detail")}</th>
              </tr>
            </thead>
            <tbody>
              {items.map((entry) => (
                <tr key={entry.id}>
                  <td>
                    <time dateTime={entry.createdAt}>
                      {new Date(entry.createdAt).toLocaleString(lang)}
                    </time>
                  </td>
                  <td>{actorLabel(entry, t)}</td>
                  <td>
                    <code>{entry.action}</code>
                  </td>
                  <td>
                    {entry.resourceId ? (
                      <code>{entry.resourceId.slice(0, 8)}</code>
                    ) : (
                      "—"
                    )}
                  </td>
                  <td>{detailSummary(entry.detail) || "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {next && (
        <button
          type="button"
          className="secondary"
          disabled={busy}
          onClick={() => void load(filter, next)}
        >
          {t("audit_load_more")}
        </button>
      )}
    </section>
  );
}
