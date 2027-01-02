import { useState } from "react";
import { FileDown, RotateCcw } from "lucide-react";
import type { TFunction } from "i18next";
import { ApiError } from "../api/client";
import { useConfirm } from "../ConfirmDialog";
import { CopyButton } from "../CopyButton";
import i18n from "../locale";
import { statusKey, type Execution } from "./model";
import { download } from "./workflowFile";

/**
 * Splits multi-line text fields (logs, command output) out of a node output
 * so they read as text; the rest stays JSON.
 */
// Command and job output reads as a log even when it is a single line.
const LOG_KEYS = new Set(["output", "log", "stdout", "stderr"]);

export function splitLogs(output: unknown): {
  rest: unknown;
  logs: [string, string][];
} {
  if (!output || typeof output !== "object" || Array.isArray(output)) {
    return { rest: output, logs: [] };
  }
  const rest: Record<string, unknown> = {};
  const logs: [string, string][] = [];
  for (const [key, value] of Object.entries(output)) {
    if (
      typeof value === "string" &&
      (value.includes("\n") || (LOG_KEYS.has(key) && value !== ""))
    ) {
      logs.push([key, value]);
    } else {
      rest[key] = value;
    }
  }
  return { rest, logs };
}

function NodeOutput({
  output,
  name,
  step,
  t,
}: {
  output: unknown;
  name: string;
  step: string;
  t: TFunction;
}) {
  const { rest, logs } = splitLogs(output);
  const restEmpty =
    logs.length > 0 &&
    !!rest &&
    typeof rest === "object" &&
    Object.keys(rest).length === 0;
  return (
    <>
      {!restEmpty && (
        <div className="copyBlock">
          <CopyButton
            text={JSON.stringify(rest, null, 2)}
            name={t("step_output", { step })}
            t={t}
          />
          <pre className="jiraResult">{JSON.stringify(rest, null, 2)}</pre>
        </div>
      )}
      {logs.map(([key, text]) => (
        <details key={key} className="nodeLog" open>
          <summary>
            {key} ·{" "}
            {t("log_lines", {
              count: text.replace(/\n$/, "").split("\n").length,
            })}
            <CopyButton text={text} name={step + " " + key} t={t} />
            <button
              type="button"
              className="quiet"
              aria-label={t("download_log", { name: key })}
              title={t("download_log", { name: key })}
              onClick={(e) => {
                e.preventDefault();
                download(name + "-" + key + ".log", text, "text/plain");
              }}
            >
              <FileDown size={14} />
            </button>
          </summary>
          <pre className="logText">{text}</pre>
        </details>
      ))}
    </>
  );
}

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
            {t(statusKey(execution))}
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
        <summary>
          {t("execution_input")}
          <CopyButton
            text={JSON.stringify(execution.input ?? {}, null, 2)}
            name={t("execution_input")}
            t={t}
          />
        </summary>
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
                {n.branch ? ` · ${t("branch_" + n.branch, { defaultValue: n.branch })}` : ""}
              </span>
            </div>
            {n.errorCode && (
              <small>{t(n.errorCode, { defaultValue: n.errorCode })}</small>
            )}
            {n.output !== undefined && n.output !== null && (
              <NodeOutput
                output={n.output}
                name={execution.id.slice(0, 8) + "-" + n.nodeId}
                step={n.nodeId}
                t={t}
              />
            )}
          </li>
        ))}
      </ol>
      {confirmDialog}
    </>
  );
}
