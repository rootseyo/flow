import type { TFunction } from "i18next";
import type { Execution } from "./model";

/** Execution status and per-node results in plan order. */
export function ExecutionDetail({
  execution,
  t,
}: {
  execution: Execution;
  t: TFunction;
}) {
  return (
    <>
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
    </>
  );
}
