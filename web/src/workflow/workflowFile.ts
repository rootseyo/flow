import type { Definition, Layout } from "./model";

/** A workflow file: one or more workflows with their layouts. */
export const WORKFLOW_FILE_FORMAT = "brightflow.workflows";
export const MAX_IMPORT = 20;

export type WorkflowFileItem = {
  name: string;
  definition: Definition;
  layout?: Layout;
};

export class WorkflowFileError extends Error {}

export function workflowFile(items: WorkflowFileItem[]): string {
  return (
    JSON.stringify(
      { format: WORKFLOW_FILE_FORMAT, version: 1, workflows: items },
      null,
      2,
    ) + "\n"
  );
}

/**
 * Reads a workflow file, or a single {name, definition, layout} object.
 * Checks only the shape; the server validates each definition on import.
 */
export function parseWorkflowFile(text: string): WorkflowFileItem[] {
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    throw new WorkflowFileError("workflow_file_invalid");
  }
  if (!data || typeof data !== "object" || Array.isArray(data)) {
    throw new WorkflowFileError("workflow_file_invalid");
  }
  const root = data as Record<string, unknown>;
  let raw: unknown[];
  if ("workflows" in root) {
    if (root.format !== WORKFLOW_FILE_FORMAT || root.version !== 1) {
      throw new WorkflowFileError("workflow_file_unsupported");
    }
    if (!Array.isArray(root.workflows)) {
      throw new WorkflowFileError("workflow_file_invalid");
    }
    raw = root.workflows;
  } else {
    raw = [root];
  }
  if (raw.length === 0 || raw.length > MAX_IMPORT) {
    throw new WorkflowFileError("workflow_file_count");
  }
  return raw.map((item) => {
    const w = item as Record<string, unknown> | null;
    const name = typeof w?.name === "string" ? w.name.trim() : "";
    const definition = w?.definition;
    if (
      !name ||
      name.length > 120 ||
      !definition ||
      typeof definition !== "object" ||
      Array.isArray(definition)
    ) {
      throw new WorkflowFileError("workflow_file_invalid");
    }
    const layout =
      w?.layout && typeof w.layout === "object" && !Array.isArray(w.layout)
        ? (w.layout as Layout)
        : undefined;
    return { name, definition: definition as Definition, layout };
  });
}

/** Offers text or a blob as a file download. */
export function download(
  filename: string,
  text: string | Blob,
  type = "application/json",
) {
  const url = URL.createObjectURL(new Blob([text], { type }));
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

/** A file name from a workflow name: letters, digits and dashes. */
export function fileName(name: string): string {
  const slug = name
    .normalize("NFKC")
    .replace(/[^\p{L}\p{N}]+/gu, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 60);
  return (slug || "workflow") + ".brightflow.json";
}
