import type { Edge, Node } from "@xyflow/react";
import type { components } from "../api/schema";

export type NodeType = components["schemas"]["NodeType"];
export type Execution = components["schemas"]["Execution"];
export type NodeExecution = components["schemas"]["NodeExecution"];
export type Layout = components["schemas"]["WorkflowLayout"];

export type Config = Record<string, unknown>;
/** "continue" lets the run go on when the step fails (ADR 0025). */
export type OnError = "stop" | "continue";
export type StepData = {
  type: string;
  config: Config;
  status?: string;
  onError?: OnError;
};
export type StepNode = Node<StepData, "step">;
export type Branch = "true" | "false" | "error" | "approved" | "rejected";
export const ERROR_BRANCH = "error" as const;

export type Definition = {
  schemaVersion: 1;
  nodes: { id: string; type: string; config: Config; onError?: OnError }[];
  edges: { from: string; to: string; when?: Branch }[];
};

export const TRIGGER = "core.trigger";
/** Built-in and connector trigger types used when loading a graph without its schema. */
export const isTrigger = (type: string) =>
  type === TRIGGER ||
  type === "core.schedule" ||
  type === "core.webhook" ||
  type.endsWith(".trigger");
export const ID_PATTERN = /^[A-Za-z][A-Za-z0-9_]{0,63}$/;
const COLUMN = 260;
const ROW = 140;

export function starter(): Definition {
  return {
    schemaVersion: 1,
    nodes: [{ id: "start", type: TRIGGER, config: {} }],
    edges: [],
  };
}

export const isBranch = (value: unknown): value is Branch =>
  value === "true" ||
  value === "false" ||
  value === "approved" ||
  value === "rejected" ||
  value === ERROR_BRANCH;

/** Locale key of a run's status; a run held by an approval step says so. */
export const statusKey = (run: { status: string; waitingFor?: string }) =>
  run.waitingFor === "approval" ? "status_waiting_approval" : "status_" + run.status;

export function edgeId(source: string, target: string, when?: string) {
  return `${source}->${target}${when ? ":" + when : ""}`;
}

export function toFlowEdge(
  source: string,
  target: string,
  when?: Branch,
): Edge {
  return {
    id: edgeId(source, target, when),
    source,
    target,
    sourceHandle: when ?? "out",
    data: { when },
  };
}

/** Places nodes without a stored position in columns by graph depth. */
function autoLayout(definition: Definition) {
  const depth = new Map<string, number>();
  const trigger = definition.nodes.find((n) => isTrigger(n.type))?.id;
  if (trigger) depth.set(trigger, 0);
  for (let pass = 0; pass < definition.nodes.length; pass++) {
    for (const e of definition.edges) {
      const from = depth.get(e.from);
      if (from !== undefined && (depth.get(e.to) ?? -1) < from + 1) {
        depth.set(e.to, Math.min(from + 1, definition.nodes.length));
      }
    }
  }
  const rows = new Map<number, number>();
  const positions: Record<string, { x: number; y: number }> = {};
  for (const node of definition.nodes) {
    const column = depth.get(node.id) ?? 0;
    const row = rows.get(column) ?? 0;
    rows.set(column, row + 1);
    positions[node.id] = { x: column * COLUMN, y: row * ROW };
  }
  return positions;
}

/** Converts a stored draft. Unknown shapes are kept as far as possible. */
export function fromDefinition(
  document: unknown,
  layout: Layout | undefined,
): { nodes: StepNode[]; edges: Edge[] } {
  const raw = (document ?? {}) as Partial<Definition>;
  const definition: Definition = {
    schemaVersion: 1,
    nodes: Array.isArray(raw.nodes)
      ? raw.nodes.filter((n) => n && typeof n.id === "string")
      : [],
    edges: Array.isArray(raw.edges)
      ? raw.edges.filter(
          (e) => e && typeof e.from === "string" && typeof e.to === "string",
        )
      : [],
  };
  const fallback = autoLayout(definition);
  return {
    nodes: definition.nodes.map((n) => ({
      id: n.id,
      type: "step",
      position: layout?.nodes?.[n.id] ?? fallback[n.id],
      deletable: !isTrigger(n.type),
      data: {
        type: String(n.type),
        config: { ...(n.config ?? {}) },
        ...(n.onError === "continue" ? { onError: "continue" as const } : {}),
      },
    })),
    edges: definition.edges.map((e) =>
      toFlowEdge(e.from, e.to, isBranch(e.when) ? e.when : undefined),
    ),
  };
}

export function toDefinition(nodes: StepNode[], edges: Edge[]): Definition {
  return {
    schemaVersion: 1,
    nodes: nodes.map((n) => ({
      id: n.id,
      type: n.data.type,
      config: n.data.config,
      ...(n.data.onError === "continue"
        ? { onError: "continue" as const }
        : {}),
    })),
    edges: edges.map((e) => {
      const when = e.sourceHandle;
      return isBranch(when)
        ? { from: e.source, to: e.target, when }
        : { from: e.source, to: e.target };
    }),
  };
}

export function toLayout(nodes: StepNode[]): Layout {
  return {
    nodes: Object.fromEntries(
      nodes.map((n) => [
        n.id,
        { x: Math.round(n.position.x), y: Math.round(n.position.y) },
      ]),
    ),
  };
}

/** Returns a reason the connection is not allowed, or "" when it is. */
export function connectionProblem(
  nodes: StepNode[],
  edges: Edge[],
  source: string,
  target: string,
  when?: string,
): string {
  if (source === target) return "edge_self";
  const to = nodes.find((n) => n.id === target);
  if (!to || !nodes.some((n) => n.id === source)) return "edge_unknown";
  if (isTrigger(to.data.type)) return "edge_trigger";
  if (
    when === ERROR_BRANCH &&
    nodes.find((n) => n.id === source)?.data.onError !== "continue"
  )
    return "edge_error_branch";
  const handle = when || "out";
  if (
    edges.some(
      (e) =>
        e.source === source &&
        e.target === target &&
        (e.sourceHandle || "out") === handle,
    )
  )
    return "edge_duplicate";
  return "";
}

export function uniqueId(nodes: StepNode[], type: string) {
  const prefix =
    type
      .split(".")
      .pop()!
      .replace(/[^A-Za-z0-9_]/g, "") || "node";
  for (let i = 1; ; i++) {
    const id = prefix + i;
    if (!nodes.some((n) => n.id === id)) return id;
  }
}

/** Renames a node and rewires its edges. Returns null for an invalid or taken ID. */
export function renameNode(
  nodes: StepNode[],
  edges: Edge[],
  from: string,
  to: string,
): { nodes: StepNode[]; edges: Edge[] } | null {
  if (from === to) return { nodes, edges };
  if (!ID_PATTERN.test(to) || nodes.some((n) => n.id === to)) return null;
  const swap = (id: string) => (id === from ? to : id);
  return {
    nodes: nodes.map((n) => (n.id === from ? { ...n, id: to } : n)),
    edges: edges.map((e) => {
      const when = isBranch(e.sourceHandle) ? e.sourceHandle : undefined;
      return e.source === from || e.target === from
        ? {
            ...toFlowEdge(swap(e.source), swap(e.target), when),
            selected: e.selected,
          }
        : e;
    }),
  };
}

export function terminal(execution: Execution | null | undefined) {
  return execution?.status === "succeeded" || execution?.status === "failed";
}

/** Sets a step's error policy. Stopping again removes its error edges. */
export function setOnError(
  nodes: StepNode[],
  edges: Edge[],
  id: string,
  onError: OnError,
): { nodes: StepNode[]; edges: Edge[] } {
  return {
    nodes: nodes.map((n) => {
      if (n.id !== id) return n;
      const data = { ...n.data };
      if (onError === "continue") data.onError = "continue";
      else delete data.onError;
      return { ...n, data };
    }),
    edges:
      onError === "continue"
        ? edges
        : edges.filter(
            (e) => !(e.source === id && e.sourceHandle === ERROR_BRANCH),
          ),
  };
}
