import { useState } from "react";
import { RotateCcw } from "lucide-react";
import type { TFunction } from "i18next";
import { ApiError } from "../api/client";
import { useConfirm } from "../ConfirmDialog";
import i18n from "../locale";
import type { Execution } from "./model";

/** Execution status and per-node results in plan order. */
export function ExecutionDetail({
  execution,
  t,
  onRerun,
}: {
  execution: Execution;
  t: TFunction;
  onRerun?: (execution: Execution) => Promise<void>;
}) {
  const [confirm, confirmDialog] = useConfirm();
  const [rerunning, setRerunning] = useState(false);
  const [rerunError, setRerunError] = useState("");
  const [rerunNotice, setRerunNotice] = useState("");

  const canRerun =
    Boolean(onRerun) &&
    (execution.status === "succeeded" || execution.status === "failed");

  async function handleRerun() {
    if (!onRerun || rerunning) return;
    const ok = await confirm({
      title: t("run_again_title"),
      body: t("run_again_body", { version: execution.version }),
      confirmLabel: t("run_again"),
    });
    if (!ok) return;
    setRerunning(true);
    setRerunError("");
    setRerunNotice("");
    try {
      await onRerun(execution);
      setRerunNotice("run_again_started");
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setRerunError(i18n.exists(code) ? code : "failed");
    } finally {
      setRerunning(false);
    }
  }

  return (
    <>
      {canRerun && (
        <div className="executionDetailActions">
          <button
            type="button"
            className="secondary"
            disabled={rerunning}
            onClick={() => void handleRerun()}
          >
            <RotateCcw size={14} />
            {t("run_again")}
          </button>
        </div>
      )}
      {rerunNotice && (
        <p className="notice" role="status">
          {t(rerunNotice)}
        </p>
      )}
      {rerunError && (
        <p className="error" role="alert">
          {t(rerunError)}
        </p>
      )}
      <dl>
        <div>
          <dt>{t("execution_status")}</dt>
          <dd data-testid="execution-status">
            {t("status_" + execution.status)}
          </dd>
        </div>
        <div>
          <dt>{t("run_version")}</dt>
          <dd>{t("version_label", { version: execution.version })}</dd>
        </div>
        {execution.errorCode && (
          <div>
            <dt>{t("error_code")}</dt>
            <dd>
              {t(execution.errorCode, { defaultValue: execution.errorCode })}
            </dd>
          </div>
        )}
      </dl>
      <details className="executionInput">
        <summary>{t("execution_input")}</summary>
        <pre className="jiraResult">
          {JSON.stringify(execution.input ?? {}, null, 2)}
        </pre>
      </details>
      <ol className="nodeResults">
        {execution.nodes.map((n) => (
          <li key={n.nodeId} className={n.status}>
            <div>
              <strong>{n.nodeId}</strong>
              <span className="badge">
                {t("status_" + n.status)}
                {n.branch ? ` · ${n.branch}` : ""}
              </span>
            </div>
            {n.errorCode && (
              <small>{t(n.errorCode, { defaultValue: n.errorCode })}</small>
            )}
            {n.output !== undefined && n.output !== null && (
              <pre className="jiraResult">
                {JSON.stringify(n.output, null, 2)}
              </pre>
            )}
          </li>
        ))}
      </ol>
      {confirmDialog}
    </>
  );
}
