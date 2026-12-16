import { useEffect, useState } from "react";
import { ArrowLeft, Calendar, GitBranch, Radio } from "lucide-react";
import type { components } from "../api/schema";
import { ApiError, request } from "../api/client";
import i18n from "../locale";
import { navigate } from "../route";
import { Editor } from "./Editor";
import { NewWorkflow } from "./NewWorkflow";
import { ImportWorkflows } from "./ImportWorkflows";

type Workflow = components["schemas"]["Workflow"];
type Page = { items: Workflow[]; next?: string };

function relativeTime(iso: string, lang: string): string {
  const diffSec = Math.round((Date.parse(iso) - Date.now()) / 1000);
  const abs = Math.abs(diffSec);
  const rtf = new Intl.RelativeTimeFormat(lang, { numeric: "auto" });
  if (abs < 60) return rtf.format(diffSec, "second");
  if (abs < 3600) return rtf.format(Math.round(diffSec / 60), "minute");
  if (abs < 86400) return rtf.format(Math.round(diffSec / 3600), "hour");
  return rtf.format(Math.round(diffSec / 86400), "day");
}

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
        const w = await request<Workflow>("workflows/" + encodeURIComponent(id));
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
      <div className="columns">
        <section className="panel">
          <div className="workflowListHead">
            <h2>{t("workflows")}</h2>
            <span className="hint" aria-live="polite">
              {t("workflow_count", { count: list.items.length })}
            </span>
          </div>
          {canCreate && (
            <ImportWorkflows
              t={t}
              disabled={busy}
              imported={() => void run(() => load(undefined, query))}
            />
          )}
          <input
            type="search"
            className="workflowSearch"
            aria-label={t("search_workflows")}
            placeholder={t("search_workflows")}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
          />
          {list.items.length === 0 && (
            <p className="hint">
              {busy
                ? t("working")
                : query
                  ? t("no_workflow_match", { q: query })
                  : t("empty_workflows")}
            </p>
          )}
          {list.items.map((w) => (
            <button
              key={w.id}
              className="connectionRow workflowRow"
              disabled={busy}
              onClick={() => {
                setOpen(w);
                navigate({ page: "workflows", id: w.id });
              }}
            >
              <div className="workflowRowMain">
                <strong>
                  <GitBranch size={14} /> {w.name}
                </strong>
                <div className="workflowMeta">
                  <span className={"pill " + (w.active ? "ok" : "muted")}>
                    {w.active
                      ? t("workflow_active", {
                          version: w.activeVersion ?? w.latestVersion,
                        })
                      : t("workflow_off")}
                  </span>
                  {w.active && w.triggerKind && (
                    <span className="badge triggerKind">
                      {w.triggerKind === "schedule" ? (
                        <Calendar size={12} />
                      ) : (
                        <Radio size={12} />
                      )}{" "}
                      {t("trigger_kind_" + w.triggerKind)}
                    </span>
                  )}
                  <span className="hint">
                    {w.lastExecution ? (
                      <>
                        <span
                          className={"statusDot " + w.lastExecution.status}
                          aria-hidden="true"
                        />{" "}
                        {t("last_run", {
                          status: t("status_" + w.lastExecution.status),
                          time: relativeTime(w.lastExecution.createdAt, lang),
                        })}
                      </>
                    ) : (
                      t("never_run")
                    )}
                  </span>
                </div>
              </div>
              <span>{t("version_label", { version: w.latestVersion })}</span>
            </button>
          ))}
          {list.next && (
            <button
              className="secondary"
              disabled={busy}
              onClick={() => void run(() => load(list.next, query))}
            >
              {t("load_more")}
            </button>
          )}
        </section>
        {canCreate && (
          <NewWorkflow
            lang={lang}
            busy={busy}
            run={(job) => void run(job)}
            created={(w) => {
              setOpen(w);
              navigate({ page: "workflows", id: w.id });
            }}
          />
        )}
      </div>
    </>
  );
}
