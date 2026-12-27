import { useEffect, useId, useRef, useState } from "react";
import type { TFunction } from "i18next";
import { X } from "lucide-react";
import { request } from "../api/client";
import { ExecutionDetail } from "./ExecutionDetail";
import { statusKey, type Execution } from "./model";
import { relativeTime } from "./WorkflowTiles";

const finished = (status?: string) =>
  status === "succeeded" || status === "failed";

/**
 * A side panel with a workflow's recent runs and, for the chosen run, each
 * step's result and logs. A run in progress is followed until it ends.
 */
export function RunLogs({
  workflow,
  t,
  lang,
  onClose,
}: {
  workflow: { id: string; name: string };
  t: TFunction;
  lang: string;
  onClose: () => void;
}) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDialogElement>(null);
  const [runs, setRuns] = useState<Execution[] | null>(null);
  const [current, setCurrent] = useState<Execution | null>(null);
  const [error, setError] = useState("");
  const base = "workflows/" + encodeURIComponent(workflow.id);

  useEffect(() => {
    const dialog = dialogRef.current;
    const opener =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    if (dialog && typeof dialog.showModal === "function") dialog.showModal();
    else dialog?.setAttribute("open", "");
    return () => {
      if (opener?.isConnected) opener.focus();
    };
  }, []);

  async function open(id: string) {
    setCurrent(
      await request<Execution>("executions/" + encodeURIComponent(id)),
    );
  }
  async function loadRuns(select: boolean) {
    const page = await request<{ items: Execution[] }>(base + "/executions");
    setRuns(page.items);
    if (select && page.items[0]) await open(page.items[0].id);
  }

  useEffect(() => {
    loadRuns(true).catch(() => setError("failed"));
  }, [workflow.id]);

  // Follow the chosen run, and the list with it, until the run ends.
  useEffect(() => {
    if (!current || finished(current.status)) return;
    const timer = window.setTimeout(() => {
      void open(current.id).catch(() => undefined);
      void loadRuns(false).catch(() => undefined);
    }, 2000);
    return () => window.clearTimeout(timer);
  }, [current]);

  return (
    <dialog
      ref={dialogRef}
      className="runLogs"
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onClick={(e) => {
        // A click on the backdrop closes the panel.
        if (e.target === dialogRef.current) onClose();
      }}
    >
      <div className="runLogsPanel">
        <header className="runLogsHead">
          <div>
            <p className="hint">{t("run_logs")}</p>
            <h2 id={titleId}>{workflow.name}</h2>
          </div>
          <button
            type="button"
            className="quiet"
            aria-label={t("close_form")}
            onClick={onClose}
          >
            <X size={18} />
          </button>
        </header>
        {error && (
          <p role="alert" className="error">
            {t(error)}
          </p>
        )}
        {runs === null && !error && <p className="hint">{t("working")}</p>}
        {runs?.length === 0 && <p className="hint">{t("no_runs_yet")}</p>}
        {runs && runs.length > 0 && (
          <div className="runLogsBody">
            <ol className="runList" aria-label={t("run_logs_list")}>
              {runs.map((run) => (
                <li key={run.id}>
                  <button
                    type="button"
                    aria-current={current?.id === run.id || undefined}
                    onClick={() =>
                      void open(run.id).catch(() => setError("failed"))
                    }
                  >
                    <span
                      className={"statusDot " + run.status}
                      aria-hidden="true"
                    />
                    <span className="runListMain">
                      <strong>{t(statusKey(run))}</strong>
                      <time
                        dateTime={run.createdAt}
                        title={new Date(run.createdAt).toLocaleString(lang)}
                      >
                        {relativeTime(run.createdAt, lang)}
                      </time>
                    </span>
                    <span className="hint">
                      {t("version_label", { version: run.version })}
                    </span>
                  </button>
                </li>
              ))}
            </ol>
            <section className="runDetail" aria-live="polite">
              {current ? (
                <>
                  <p className="hint">
                    {new Date(current.createdAt).toLocaleString(lang)}
                    {!finished(current.status) && " · " + t("run_following")}
                  </p>
                  <ExecutionDetail execution={current} t={t} />
                </>
              ) : (
                <p className="hint">{t("working")}</p>
              )}
            </section>
          </div>
        )}
      </div>
    </dialog>
  );
}
