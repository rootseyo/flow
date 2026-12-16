import { useEffect, useState } from "react";
import { ArrowLeft, Plus, X } from "lucide-react";
import type { components } from "../api/schema";
import { ApiError, request } from "../api/client";
import i18n from "../locale";
import { navigate } from "../route";
import { Editor } from "./Editor";
import { NewWorkflow } from "./NewWorkflow";
import { ImportWorkflows } from "./ImportWorkflows";
import { useConfirm } from "../ConfirmDialog";
import {
  hadFailures,
  matches,
  runsToday,
  WorkflowTile,
  type Filter,
} from "./WorkflowTiles";

const filters: Filter[] = ["all", "failed", "today", "active", "inactive"];

function Stat({
  label,
  value,
  tone,
}: {
  label: string;
  value: number;
  tone?: "bad";
}) {
  return (
    <div className={"dashboardStat" + (tone ? " " + tone : "")}>
      <span className="statValue">{value}</span>
      <span className="statLabel">{label}</span>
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
  const [list, setList] = useState<Page>({ items: [] });
  const [open, setOpen] = useState<Workflow | null>(null);
  const [search, setSearch] = useState("");
  const [query, setQuery] = useState("");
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
  const shown = list.items.filter((w) => matches(w, filter, now));
  const stats = {
    active: list.items.filter((w) => w.active).length,
    failed: list.items.filter(hadFailures).length,
    today: list.items.filter((w) => runsToday(w, now)).length,
  };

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
    const data = await request<Page>("workflows" + (qs ? "?" + qs : ""));
    if (!cursor && !q && data.items.length === 0) setCreating(true);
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
      void run(() => load(undefined, query));
      return;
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
      <div className="dashboardBar">
        <div className="dashboardStats" aria-live="polite">
          <Stat label={t("stat_workflows")} value={list.items.length} />
          <Stat label={t("stat_active")} value={stats.active} />
          <Stat
            label={t("stat_failed_24h")}
            value={stats.failed}
            tone={stats.failed > 0 ? "bad" : undefined}
          />
          <Stat label={t("stat_today")} value={stats.today} />
        </div>
        <div className="dashboardActions">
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
        <input
          type="search"
          className="workflowSearch"
          aria-label={t("search_workflows")}
          placeholder={t("search_workflows")}
          value={search}
          onChange={(e) => setSearch(e.target.value)}
        />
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
            </button>
          ))}
        </div>
      </div>
      {shown.length === 0 && (
        <p className="hint">
          {busy
            ? t("working")
            : query
              ? t("no_workflow_match", { q: query })
              : list.items.length > 0
                ? t("no_workflow_filter")
                : t("empty_workflows")}
        </p>
      )}
      <div className="workflowGrid">
        {shown.map((w) => (
          <WorkflowTile
            key={w.id}
            w={w}
            t={t}
            lang={lang}
            now={now}
            disabled={busy}
            canDelete={canCreate}
            open={() => {
              setOpen(w);
              navigate({ page: "workflows", id: w.id });
            }}
            remove={() => void remove(w)}
          />
        ))}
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
