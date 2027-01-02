import { useEffect, useRef, useState } from "react";
import {
  Activity,
  AlertTriangle,
  ArrowLeft,
  CalendarClock,
  GitBranch,
  LayoutGrid,
  List,
  Loader,
  Plus,
  RefreshCw,
  X,
} from "lucide-react";
import type { ReactNode } from "react";
import type { components } from "../api/schema";
import { ApiError, request } from "../api/client";
import i18n from "../locale";
import { navigate } from "../route";
import { Editor } from "./Editor";
import { NewWorkflow } from "./NewWorkflow";
import { ImportWorkflows } from "./ImportWorkflows";
import { RunLogs } from "./RunLogs";
import { useConfirm } from "../ConfirmDialog";
import {
  hadFailures,
  matches,
  runsToday,
  runVersion,
  sortWorkflows,
  tileState,
  WorkflowTable,
  WorkflowTile,
  type Filter,
  type Sort,
} from "./WorkflowTiles";

const filters: Filter[] = [
  "all",
  "running",
  "failed",
  "today",
  "active",
  "inactive",
];
const sorts: Sort[] = ["status", "name", "next", "last"];
type View = "grid" | "table";
const VIEW_KEY = "brightflow.workflows.view";

function savedView(): View {
  try {
    return localStorage.getItem(VIEW_KEY) === "table" ? "table" : "grid";
  } catch {
    return "grid";
  }
}

function Stat({
  label,
  value,
  detail,
  icon,
  tone,
}: {
  label: string;
  value: ReactNode;
  detail?: ReactNode;
  icon: ReactNode;
  tone?: "bad" | "live" | "ok";
}) {
  return (
    <div className={"dashboardStat" + (tone ? " " + tone : "")}>
      <span className="statIcon" aria-hidden="true">
        {icon}
      </span>
      <span className="statBody">
        <span className="statLabel">{label}</span>
        <span className="statValue">{value}</span>
        {detail && <span className="statDetail">{detail}</span>}
      </span>
    </div>
  );
}

type Workflow = components["schemas"]["Workflow"];
type Page = { items: Workflow[]; next?: string };

export function Workflows({
  lang,
  role,
  back,
  id,
}: {
  lang: string;
  role: string;
  back: () => void;
  id?: string;
}) {
  const t = i18n.getFixedT(lang);
  const canCreate = role === "Administrator" || role === "Editor";
  const canRun = ["Administrator", "Operator", "Editor"].includes(role);
  const [notice, setNotice] = useState("");
  const [started, setStarted] = useState<Workflow | null>(null);
  const [logsFor, setLogsFor] = useState<Workflow | null>(null);
  const [list, setList] = useState<Page>({ items: [] });
  const [open, setOpen] = useState<Workflow | null>(null);
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
  const [querying, setQuerying] = useState(false);
  // Typed text that the list does not answer yet.
  const searching = search.trim() !== query || (querying && query !== "");
  // The query on screen; a slower answer to an older one is dropped.
  const latestQuery = useRef(query);
  latestQuery.current = query;
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState<Filter>("all");
  const [creating, setCreating] = useState(false);
  const [confirmDelete, confirmDialog] = useConfirm();
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(new Date()), 60_000);
    return () => window.clearInterval(timer);
  }, []);
  const [sort, setSort] = useState<Sort>("status");
  const [view, setView] = useState<View>(savedView);
  const [updatedAt, setUpdatedAt] = useState<Date | null>(null);
  const shown = sortWorkflows(
    list.items.filter((w) => matches(w, filter, now)),
    sort,
  );
  const runs24h = list.items.reduce((sum, w) => sum + (w.runs24h ?? 0), 0);
  const failed24h = list.items.reduce((sum, w) => sum + (w.failed24h ?? 0), 0);
  const stats = {
    active: list.items.filter((w) => w.active).length,
    running: list.items.filter((w) => tileState(w) === "running").length,
    failed: list.items.filter(hadFailures).length,
    today: list.items.filter((w) => runsToday(w, now)).length,
  };
  const counts = Object.fromEntries(
    filters.map((f) => [
      f,
      list.items.filter((w) => matches(w, f, now)).length,
    ]),
  ) as Record<Filter, number>;
  const successRate =
    runs24h > 0 ? Math.round(((runs24h - failed24h) / runs24h) * 100) : null;

  function chooseView(next: View) {
    setView(next);
    try {
      localStorage.setItem(VIEW_KEY, next);
    } catch {
      // Private browsing: the choice lasts for this visit.
    }
  }

  // Refresh quietly: every 10 seconds while something runs, else every minute.
  // A list extended with "Load more" is left alone.
  useEffect(() => {
    if (id || list.next !== undefined || list.items.length > 50) return;
    const delay = stats.running > 0 ? 10_000 : 60_000;
    const timer = window.setTimeout(() => {
      if (document.visibilityState === "hidden") {
        setNow(new Date());
        return;
      }
      void load(undefined, query).catch(() => {});
    }, delay);
    return () => window.clearTimeout(timer);
  }, [id, list, query, stats.running]);

  async function start(w: Workflow) {
    const version = runVersion(w);
    const ok = await confirmDelete({
      title: t("run_workflow_title", { name: w.name }),
      body: t("run_workflow_body", { version }),
      confirmLabel: t("run_now"),
    });
    if (!ok) return;
    setNotice("");
    setStarted(null);
    await run(async () => {
      const execution = await request<{
        id: string;
        status: string;
        createdAt?: string;
      }>(
        `workflows/${encodeURIComponent(w.id)}/versions/${version}/executions`,
        "POST",
        { input: {} },
      );
      // Show the run at once; the quiet refresh then follows it to the end.
      setList((previous) => ({
        ...previous,
        items: previous.items.map((item) =>
          item.id === w.id
            ? {
                ...item,
                lastExecution: {
                  id: execution.id,
                  status: execution.status === "running" ? "running" : "queued",
                  createdAt: execution.createdAt ?? new Date().toISOString(),
                },
              }
            : item,
        ),
      }));
      setNotice(t("workflow_run_started", { name: w.name }));
      setStarted(w);
    });
  }

  async function remove(w: Workflow) {
    const ok = await confirmDelete({
      title: t("delete_workflow_title", { name: w.name }),
      body: t("delete_workflow_body"),
      confirmLabel: t("delete_workflow"),
      destructive: true,
    });
    if (!ok) return;
    await run(async () => {
      await request("workflows/" + encodeURIComponent(w.id), "DELETE");
      setList((previous) => ({
        ...previous,
        items: previous.items.filter((item) => item.id !== w.id),
      }));
    });
  }

  useEffect(() => {
    const timer = window.setTimeout(() => setQuery(search.trim()), 300);
    return () => window.clearTimeout(timer);
  }, [search]);

  async function load(cursor?: string, q = query) {
    const params = new URLSearchParams();
    if (q) params.set("q", q);
    if (cursor) params.set("cursor", cursor);
    const qs = params.toString();
    let data: Page;
    try {
      data = await request<Page>("workflows" + (qs ? "?" + qs : ""));
    } catch (e) {
      if (q !== latestQuery.current) return;
      throw e;
    }
    if (q !== latestQuery.current) return;
    if (!cursor && !q && data.items.length === 0) setCreating(true);
    setUpdatedAt(new Date());
    setNow(new Date());
    setList((previous) =>
      cursor ? { ...data, items: [...previous.items, ...data.items] } : data,
    );
  }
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
  useEffect(() => {
    if (!id) {
      setOpen(null);
      let current = true;
      setQuerying(true);
      void run(() => load(undefined, query)).finally(() => {
        if (current) setQuerying(false);
      });
      return () => {
        current = false;
      };
    }
    if (open?.id === id) return;
    void run(async () => {
      try {
        const w = await request<Workflow>(
          "workflows/" + encodeURIComponent(id),
        );
        setOpen(w);
      } catch (e) {
        setOpen(null);
        await load(undefined, query);
        throw e;
      }
    });
  }, [id, query]);
  if (id && !open && busy) {
    return <p className="hint">{t("working")}</p>;
  }
  if (open) {
    return (
      <Editor
        key={open.id}
        workflow={open}
        role={role}
        lang={lang}
        back={() => {
          setOpen(null);
          navigate({ page: "workflows" });
        }}
      />
    );
  }
  return (
    <>
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <h1>{t("workflows")}</h1>
      <p className="sub">{t("workflows_sub")}</p>
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
      {confirmDialog}
      {notice && (
        <p role="status" className="notice runNotice">
          {notice}
          {started && (
            <button
              type="button"
              className="secondary"
              onClick={() => setLogsFor(started)}
            >
              {t("view_logs")}
            </button>
          )}
        </p>
      )}
      {logsFor && (
        <RunLogs
          workflow={logsFor}
          t={t}
          lang={lang}
          onClose={() => setLogsFor(null)}
        />
      )}
      <div className="dashboardBar">
        <div className="dashboardActions">
          {updatedAt && (
            <span className="hint updatedAt">
              {t("updated_at", {
                time: updatedAt.toLocaleTimeString(lang, {
                  hour: "2-digit",
                  minute: "2-digit",
                  second: "2-digit",
                }),
              })}
            </span>
          )}
          <button
            type="button"
            className="secondary iconOnly"
            aria-label={t("refresh_list")}
            title={t("refresh_list")}
            disabled={busy}
            onClick={() => void run(() => load(undefined, query))}
          >
            <RefreshCw size={15} />
          </button>
          {canCreate && (
            <ImportWorkflows
              t={t}
              disabled={busy}
              imported={() => void run(() => load(undefined, query))}
            />
          )}
          {canCreate && (
            <button
              type="button"
              className="primary"
              aria-expanded={creating}
              onClick={() => setCreating(true)}
            >
              <Plus size={15} />
              {t("new_workflow")}
            </button>
          )}
        </div>
        <div className="dashboardStats" aria-live="polite">
          <Stat
            icon={<GitBranch size={18} />}
            label={t("stat_workflows")}
            value={list.items.length}
            detail={t("stat_active_detail", { count: stats.active })}
          />
          <Stat
            icon={<Loader size={18} />}
            label={t("stat_running")}
            value={stats.running}
            tone={stats.running > 0 ? "live" : undefined}
          />
          <Stat
            icon={<AlertTriangle size={18} />}
            label={t("stat_failed_24h")}
            value={stats.failed}
            tone={stats.failed > 0 ? "bad" : undefined}
          />
          <Stat
            icon={<Activity size={18} />}
            label={t("stat_success_24h")}
            value={successRate === null ? "—" : successRate + "%"}
            detail={t("stat_runs_detail", { count: runs24h })}
            tone={
              successRate === null ? undefined : successRate < 90 ? "bad" : "ok"
            }
          />
          <Stat
            icon={<CalendarClock size={18} />}
            label={t("stat_today")}
            value={stats.today}
          />
        </div>
      </div>
      {canCreate && creating && (
        <div className="newWorkflowBox">
          <button
            type="button"
            className="tileDelete"
            aria-label={t("close_form")}
            title={t("close_form")}
            onClick={() => setCreating(false)}
          >
            <X size={16} />
          </button>
          <NewWorkflow
            lang={lang}
            busy={busy}
            run={(job) => void run(job)}
            created={(w) => {
              setCreating(false);
              setOpen(w);
              navigate({ page: "workflows", id: w.id });
            }}
          />
        </div>
      )}
      <div className="dashboardFilters">
        <div className="workflowSearch">
          <input
            type="search"
            aria-label={t("search_workflows")}
            placeholder={t("search_workflows")}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          {searching && <Loader size={15} aria-hidden="true" />}
          <span role="status" className="srOnly">
            {searching
              ? t("searching")
              : query && !error && shown.length > 0
                ? t("search_results", { count: shown.length })
                : ""}
          </span>
        </div>
        <div
          role="radiogroup"
          aria-label={t("filter_workflows")}
          className="chips"
        >
          {filters.map((f) => (
            <button
              key={f}
              type="button"
              role="radio"
              aria-checked={filter === f}
              className={"chip" + (filter === f ? " active" : "")}
              onClick={() => setFilter(f)}
            >
              {t("filter_" + f)}
              <span className="chipCount">{counts[f]}</span>
            </button>
          ))}
        </div>
        <div className="toolbarEnd">
          <label className="sortSelect">
            <span>{t("sort_by")}</span>
            <select
              value={sort}
              onChange={(e) => setSort(e.target.value as Sort)}
            >
              {sorts.map((s) => (
                <option key={s} value={s}>
                  {t("sort_" + s)}
                </option>
              ))}
            </select>
          </label>
          <div
            role="radiogroup"
            aria-label={t("view_mode")}
            className="segmented"
          >
            <button
              type="button"
              role="radio"
              aria-checked={view === "grid"}
              aria-label={t("view_grid")}
              title={t("view_grid")}
              onClick={() => chooseView("grid")}
            >
              <LayoutGrid size={15} />
            </button>
            <button
              type="button"
              role="radio"
              aria-checked={view === "table"}
              aria-label={t("view_table")}
              title={t("view_table")}
              onClick={() => chooseView("table")}
            >
              <List size={15} />
            </button>
          </div>
        </div>
      </div>
      {shown.length === 0 && (
        <p className="hint">
          {busy || searching
            ? t(searching ? "searching" : "working")
            : query
              ? t("no_workflow_match", { q: query })
              : list.items.length > 0
                ? t("no_workflow_filter")
                : t("empty_workflows")}
        </p>
      )}
      <div
        className={searching ? "staleResults" : undefined}
        aria-busy={searching}
      >
        {view === "table" && shown.length > 0 && (
          <WorkflowTable
            items={shown}
            t={t}
            lang={lang}
            now={now}
            disabled={busy}
            canDelete={canCreate}
            canRun={canRun}
            start={(w) => void start(w)}
            logs={(w) => setLogsFor(w)}
            open={(w) => {
              setOpen(w);
              navigate({ page: "workflows", id: w.id });
            }}
            remove={(w) => void remove(w)}
          />
        )}
        <div className="workflowGrid" hidden={view === "table"}>
          {view === "grid" &&
            shown.map((w) => (
              <WorkflowTile
                key={w.id}
                w={w}
                t={t}
                lang={lang}
                now={now}
                disabled={busy}
                canDelete={canCreate}
                canRun={canRun}
                start={() => void start(w)}
                logs={() => setLogsFor(w)}
                open={() => {
                  setOpen(w);
                  navigate({ page: "workflows", id: w.id });
                }}
                remove={() => void remove(w)}
              />
            ))}
        </div>
      </div>
      {list.next && (
        <button
          className="secondary"
          disabled={busy}
          onClick={() => void run(() => load(list.next, query))}
        >
          {t("load_more")}
        </button>
      )}
    </>
  );
}
