import { useEffect, useState } from "react";
import { ArrowLeft, GitBranch } from "lucide-react";
import type { components } from "../api/schema";
import { ApiError, request } from "../api/client";
import i18n from "../locale";
import { navigate } from "../route";
import { Editor } from "./Editor";
import { NewWorkflow } from "./NewWorkflow";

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
    if (!id) {
      setOpen(null);
      void run(() => load());
      return;
    }
    if (open?.id === id) return;
    void run(async () => {
      try {
        const w = await request<Workflow>("workflows/" + encodeURIComponent(id));
        setOpen(w);
      } catch (e) {
        setOpen(null);
        await load();
        throw e;
      }
    });
  }, [id]);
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
          <h2>{t("workflows")}</h2>
          {list.items.length === 0 && (
            <p className="hint">{t(busy ? "working" : "empty_workflows")}</p>
          )}
          {list.items.map((w) => (
            <button
              key={w.id}
              className="connectionRow"
              disabled={busy}
              onClick={() => {
                setOpen(w);
                navigate({ page: "workflows", id: w.id });
              }}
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
