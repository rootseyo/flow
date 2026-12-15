import { useMemo, useState } from "react";
import type { TFunction } from "i18next";
import { FileJson, History } from "lucide-react";
import type { paths } from "../api/schema";
import { request } from "../api/client";
import { errorCode } from "./Activation";

type Samples =
  paths["/api/v1/workflows/{id}/sample-inputs"]["get"]["responses"]["200"]["content"]["application/json"];

export type FieldPath = { path: string; value: string };

const MAX_PATHS = 200;
const IDENT = /^[A-Za-z_][A-Za-z0-9_]*$/;

/**
 * Lists the CEL paths of an input's leaf values, e.g.
 * input.payload.fields.status.name = "Done". Keys that are not identifiers
 * use index syntax (input.payload.headers["content-type"]); arrays list their
 * first element. At most 200 paths.
 */
export function fieldPaths(value: unknown, prefix = "input"): FieldPath[] {
  const out: FieldPath[] = [];
  const walk = (v: unknown, path: string) => {
    if (out.length >= MAX_PATHS) return;
    if (Array.isArray(v)) {
      if (v.length === 0) {
        out.push({ path, value: "[]" });
        return;
      }
      walk(v[0], path + "[0]");
      return;
    }
    if (v && typeof v === "object") {
      const entries = Object.entries(v);
      if (entries.length === 0) {
        out.push({ path, value: "{}" });
        return;
      }
      for (const [key, child] of entries) {
        walk(
          child,
          IDENT.test(key)
            ? path + "." + key
            : path + "[" + JSON.stringify(key) + "]",
        );
      }
      return;
    }
    const text = JSON.stringify(v) ?? "null";
    out.push({
      path,
      value: text.length > 80 ? text.slice(0, 77) + "…" : text,
    });
  };
  walk(value, prefix);
  return out;
}

/** Loads the latest event or an example into the run input and previews its fields. */
export function TestInput({
  base,
  trigger,
  input,
  disabled,
  onLoad,
  t,
  lang,
}: {
  base: string;
  trigger: string;
  input: string;
  disabled: boolean;
  onLoad: (input: string) => void;
  t: TFunction;
  lang: string;
}) {
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const paths = useMemo(() => {
    try {
      return fieldPaths(JSON.parse(input));
    } catch {
      return null;
    }
  }, [input]);

  async function load(kind: "latest" | "example") {
    setBusy(true);
    setNote("");
    try {
      const samples = await request<Samples>(
        `${base}/sample-inputs?trigger=${encodeURIComponent(trigger)}`,
      );
      if (kind === "latest" && samples.latest) {
        onLoad(JSON.stringify(samples.latest.input, null, 2));
        setNote(
          t("sample_latest_loaded", {
            at: new Date(samples.latest.createdAt).toLocaleString(lang),
          }),
        );
      } else if (kind === "example" && samples.example) {
        onLoad(JSON.stringify(samples.example, null, 2));
        setNote(t("sample_example_loaded"));
      } else {
        setNote(
          t(kind === "latest" ? "sample_no_latest" : "sample_no_example"),
        );
      }
    } catch (e) {
      const code: string = errorCode(e);
      setNote(t(code));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="testInput">
      <div className="actions">
        <button
          type="button"
          className="secondary"
          disabled={disabled || busy}
          onClick={() => void load("latest")}
        >
          <History size={14} />
          {t("sample_load_latest")}
        </button>
        <button
          type="button"
          className="secondary"
          disabled={disabled || busy}
          onClick={() => void load("example")}
        >
          <FileJson size={14} />
          {t("sample_load_example")}
        </button>
      </div>
      {note && (
        <p className="hint" role="status">
          {note}
        </p>
      )}
      {paths && paths.length > 0 && (
        <details className="fieldPaths">
          <summary>{t("sample_fields", { count: paths.length })}</summary>
          <ul>
            {paths.map((p) => (
              <li key={p.path}>
                <code>{p.path}</code> <span className="hint">{p.value}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
    </div>
  );
}
