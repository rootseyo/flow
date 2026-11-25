import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, GitBranch, Plus } from "lucide-react";
import type { components } from "../api/schema";
import { ApiError, request } from "../api/client";
import i18n from "../locale";
import { Editor } from "./Editor";
import { starter } from "./model";

type Workflow = components["schemas"]["Workflow"];
type Page = { items: Workflow[]; next?: string };

export function Workflows({
  lang,
  role,
  back,
}: {
  lang: string;
  role: string;
  back: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const canCreate = role === "Administrator" || role === "Editor";
  const [list, setList] = useState<Page>({ items: [] });
  const [open, setOpen] = useState<Workflow | null>(null);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
  async function load(next?: string) {
    const data = await request<Page>(
      "workflows" + (next ? "?after=" + encodeURIComponent(next) : ""),
    );
    setList((previous) =>
      next ? { ...data, items: [...previous.items, ...data.items] } : data,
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
    if (!open) void run(() => load());
  }, [open]);
  function create(e: FormEvent) {
    e.preventDefault();
    void run(async () => {
      const workflow = await request<Workflow>("workflows", "POST", {
        name,
        definition: starter(),
        layout: { nodes: { start: { x: 0, y: 0 } } },
      });
      setName("");
      setOpen(workflow);
    });
  }
  if (open) {
    return (
      <Editor
        key={open.id}
        workflow={open}
        role={role}
        lang={lang}
        back={() => setOpen(null)}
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
          <h2>{t("workflows")}</h2>
          {list.items.length === 0 && (
            <p className="hint">{t(busy ? "working" : "empty_workflows")}</p>
          )}
          {list.items.map((w) => (
            <button
              key={w.id}
              className="connectionRow"
              disabled={busy}
              onClick={() => setOpen(w)}
            >
              <strong>
                <GitBranch size={14} /> {w.name}
              </strong>
              <span>{t("version_label", { version: w.latestVersion })}</span>
            </button>
          ))}
          {list.next && (
            <button
              className="secondary"
              disabled={busy}
              onClick={() => void run(() => load(list.next))}
            >
              {t("load_more")}
            </button>
          )}
        </section>
        {canCreate && (
          <form className="panel" onSubmit={create}>
            <h2>{t("new_workflow")}</h2>
            <fieldset disabled={busy}>
              <label>
                {t("workflow_name")}
                <input
                  required
                  maxLength={120}
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
              </label>
              <div className="actions">
                <button className="primary">
                  <Plus size={15} />
                  {t("create_workflow")}
                </button>
              </div>
            </fieldset>
          </form>
        )}
      </div>
    </>
  );
}
