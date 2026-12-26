import { useEffect, useRef, useState } from "react";
import { ArrowLeft, RefreshCw } from "lucide-react";
import type { components } from "./api/schema";
import { ApiError, request } from "./api/client";
import { ExecutionDetail } from "./workflow/ExecutionDetail";
import { statusKey, type Execution } from "./workflow/model";
import i18n from "./locale";
import { navigate } from "./route";

type Summary = components["schemas"]["ExecutionSummary"];
type Page = { items: Summary[]; next?: string };
type WorkflowItem = { id: string; name: string };

const statuses = ["queued", "running", "succeeded", "failed"] as const;

function duration(e: Summary) {
  if (!e.startedAt) return "—";
  const end = e.finishedAt ? Date.parse(e.finishedAt) : Date.now();
  const ms = Math.max(0, end - Date.parse(e.startedAt));
  if (ms < 1000) return `${ms} ms`;
  if (ms < 60000) return `${(ms / 1000).toFixed(1)} s`;
  return `${Math.floor(ms / 60000)} m ${Math.round((ms % 60000) / 1000)} s`;
}

/** Workspace-wide execution history with per-step detail. */
export function Executions({
  lang,
  back,
  id,
  role,
}: {
  lang: string;
  back: () => void;
  id?: string;
  role?: string;
}) {
  const t = i18n.getFixedT(lang);
  const canRun =
    role === "Administrator" || role === "Operator" || role === "Editor";
  const [items, setItems] = useState<Summary[]>([]);
  const [next, setNext] = useState<string | undefined>();
  const [status, setStatus] = useState(() => {
    const initial = new URLSearchParams(window.location.search).get("status");
    return initial && (statuses as readonly string[]).includes(initial)
      ? initial
      : "";
  });
  const [workflow, setWorkflow] = useState("");
  const [workflows, setWorkflows] = useState<WorkflowItem[]>([]);
  const [current, setCurrent] = useState<Execution | null>(null);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
  // Pages beyond the first are kept while auto-refresh replaces only page one.
  const extra = useRef<Summary[]>([]);

  const query = (cursor?: string) => {
    const params = new URLSearchParams();
    if (status) params.set("status", status);
    if (workflow) params.set("workflowId", workflow);
    if (cursor) params.set("cursor", cursor);
    const text = params.toString();
    return "executions" + (text ? "?" + text : "");
  };
  async function run(job: () => Promise<void>) {
    setBusy(true);
    setError("");
    try {
      await job();
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(code) ? code : "failed");
    } finally {
      setBusy(false);
    }
  }
  async function load() {
    const page = await request<Page>(query());
    extra.current = [];
    setItems(page.items);
    setNext(page.next);
  }
  async function more() {
    if (!next) return;
    const page = await request<Page>(query(next));
    extra.current = [...extra.current, ...page.items];
    setItems((list) => [...list, ...page.items]);
    setNext(page.next);
  }
  async function open(id: string) {
    setCurrent(await request<Execution>("executions/" + id));
  }
  async function rerun(execution: Execution) {
    const created = await request<Execution>(
      `workflows/${execution.workflowId}/versions/${execution.version}/executions`,
      "POST",
      { input: execution.input },
    );
    navigate({ page: "executions", id: created.id }, { replace: true });
    setCurrent(created);
    await load();
  }

  useEffect(() => {
    void request<{ items: WorkflowItem[] }>("workflows")
      .then((page) => setWorkflows(page.items))
      .catch(() => undefined);
  }, []);
  useEffect(() => {
    void run(load);
    // Refresh only while the first page is shown so paging stays stable.
    const timer = window.setInterval(() => {
      if (extra.current.length === 0) void load().catch(() => undefined);
    }, 10000);
    return () => window.clearInterval(timer);
  }, [status, workflow]);
  useEffect(() => {
    if (id && current?.id !== id) {
      void run(() => open(id));
    }
  }, [id]);
  useEffect(() => {
    // Follow the selected run until it finishes.
    if (
      !current ||
      current.status === "succeeded" ||
      current.status === "failed"
    )
      return;
    const timer = window.setTimeout(
      () => void open(current.id).catch(() => undefined),
      2000,
    );
    return () => window.clearTimeout(timer);
  }, [current]);

  const when = (value?: string) =>
    value ? new Date(value).toLocaleString(lang) : "—";
  const trigger = (e: Summary) =>
    e.trigger.kind === "manual"
      ? t("trigger_manual")
      : e.trigger.type
        ? `${e.trigger.type}${e.trigger.resource ? " · " + e.trigger.resource : ""}`
        : t("trigger_removed");

  return (
    <>
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <h1>{t("execution_history")}</h1>
      <p className="sub">{t("execution_history_sub")}</p>
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
      <div className="columns runColumns">
        <section className="panel">
          <div className="connectionHeader">
            <div className="connectionActions filters">
              <select
                aria-label={t("execution_status")}
                value={status}
                onChange={(e) => setStatus(e.target.value)}
              >
                <option value="">{t("all_statuses")}</option>
                {statuses.map((s) => (
                  <option key={s} value={s}>
                    {t("status_" + s)}
                  </option>
                ))}
              </select>
              <select
                aria-label={t("workflows")}
                value={workflow}
                onChange={(e) => setWorkflow(e.target.value)}
              >
                <option value="">{t("all_workflows")}</option>
                {workflows.map((w) => (
                  <option key={w.id} value={w.id}>
                    {w.name}
                  </option>
                ))}
              </select>
            </div>
            <button
              className="secondary"
              disabled={busy}
              onClick={() => void run(load)}
            >
              <RefreshCw size={14} />
              {t("refresh")}
            </button>
          </div>
          {items.length === 0 ? (
            <p className="hint">{t(busy ? "working" : "no_executions")}</p>
          ) : (
            <div className="tableWrap">
              <table>
                <thead>
                  <tr>
                    <th>{t("workflows")}</th>
                    <th>{t("execution_status")}</th>
                    <th>{t("trigger")}</th>
                    <th>{t("started")}</th>
                    <th>{t("duration")}</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((e) => (
                    <tr
                      key={e.id}
                      className={
                        "selectable" + (current?.id === e.id ? " selected" : "")
                      }
                      onClick={() => {
                        navigate({ page: "executions", id: e.id }, { replace: true });
                        void run(() => open(e.id));
                      }}
                    >
                      <td>
                        <button
                          className="link"
                          onClick={(event) => {
                            event.stopPropagation();
                            navigate(
                              { page: "executions", id: e.id },
                              { replace: true },
                            );
                            void run(() => open(e.id));
                          }}
                        >
                          {e.workflowName}
                        </button>
                        <div className="badge">
                          {t("version_label", { version: e.version })}
                        </div>
                      </td>
                      <td>
                        <span className={"status " + e.status}>
                          {t(statusKey(e))}
                        </span>
                        {e.failedNode && (
                          <div className="badge">
                            {t("failed_step", { node: e.failedNode })}
                          </div>
                        )}
                      </td>
                      <td>{trigger(e)}</td>
                      <td>{when(e.createdAt)}</td>
                      <td>{duration(e)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {next && (
            <button
              className="secondary loadMore"
              disabled={busy}
              onClick={() => void run(more)}
            >
              {t("load_more")}
            </button>
          )}
        </section>
        <section className="panel" aria-live="polite">
          <h2>{t("execution_detail")}</h2>
          {current ? (
            <ExecutionDetail
              execution={current}
              t={t}
              onRerun={canRun ? rerun : undefined}
            />
          ) : (
            <p className="hint">{t("no_execution_selected")}</p>
          )}
        </section>
      </div>
    </>
  );
}
