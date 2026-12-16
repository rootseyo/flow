import { useRef, useState } from "react";
import type { TFunction } from "i18next";
import { FileUp } from "lucide-react";
import { ApiError, request } from "../api/client";
import i18n from "../locale";
import {
  parseWorkflowFile,
  WorkflowFileError,
  type WorkflowFileItem,
} from "./workflowFile";

type Outcome = { name: string; error?: string; detail?: string };

/**
 * Creates workflows from a workflow file through the regular API, so each
 * definition is validated and audited as if it were created in the editor.
 */
export function ImportWorkflows({
  t,
  disabled,
  imported,
}: {
  t: TFunction;
  disabled: boolean;
  imported: () => void;
}) {
  const input = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [outcomes, setOutcomes] = useState<Outcome[]>([]);

  async function create(items: WorkflowFileItem[]) {
    const results: Outcome[] = [];
    for (const item of items) {
      try {
        await request("workflows", "POST", item);
        results.push({ name: item.name });
      } catch (e) {
        const code = e instanceof ApiError ? e.message : "failed";
        results.push({
          name: item.name,
          error: i18n.exists(code) ? code : "failed",
          detail: e instanceof ApiError ? e.detail : "",
        });
      }
    }
    return results;
  }

  async function choose(file: File | undefined) {
    if (!file) return;
    setBusy(true);
    setError("");
    setOutcomes([]);
    try {
      if (file.size > 1 << 20)
        throw new WorkflowFileError("workflow_file_invalid");
      const items = parseWorkflowFile(await file.text());
      const results = await create(items);
      setOutcomes(results);
      if (results.some((r) => !r.error)) imported();
    } catch (e) {
      setError(e instanceof WorkflowFileError ? e.message : "failed");
    } finally {
      setBusy(false);
      if (input.current) input.current.value = "";
    }
  }

  const done = outcomes.filter((o) => !o.error).length;
  return (
    <div className="importWorkflows">
      <input
        ref={input}
        type="file"
        accept="application/json,.json"
        hidden
        data-testid="import-file"
        onChange={(e) => void choose(e.target.files?.[0])}
      />
      <button
        type="button"
        className="secondary"
        disabled={disabled || busy}
        onClick={() => input.current?.click()}
      >
        <FileUp size={15} />
        {t(busy ? "working" : "import_workflows")}
      </button>
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
      {outcomes.length > 0 && (
        <div role="status" className="notice">
          <p>
            {t("imported_workflows", { count: done, total: outcomes.length })}
          </p>
          <ul>
            {outcomes.map((o, i) => (
              <li key={i}>
                <strong>{o.name}</strong>{" "}
                {o.error ? (
                  <span className="error">
                    {t(o.error)}
                    {o.detail && <code className="detail">{o.detail}</code>}
                  </span>
                ) : (
                  <span className="hint">{t("import_created")}</span>
                )}
              </li>
            ))}
          </ul>
          {done > 0 && <p className="hint">{t("import_activate_hint")}</p>}
        </div>
      )}
    </div>
  );
}
