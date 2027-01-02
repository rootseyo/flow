import { useState } from "react";
import { Plus, Trash2, X } from "lucide-react";
import type { Edge } from "@xyflow/react";
import type { TFunction } from "i18next";
import { TestTrigger } from "./Activation";
import {
  ERROR_BRANCH,
  ID_PATTERN,
  isTrigger,
  type Branch,
  type NodeType,
  type OnError,
  type StepNode,
} from "./model";
import { SchemaForm, type JSONSchema, type Option } from "./SchemaForm";

export type SchemaResponse = { schema: JSONSchema; nodeTypes: NodeType[] };
export const typeKey = (type: string) => "type_" + type.replace(/\./g, "_");

export function Inspector({
  node,
  nodes,
  edges,
  schema,
  t,
  disabled,
  onConfig,
  onRename,
  onConnect,
  onDisconnect,
  onDelete,
  onType,
  onOnError,
  options,
}: {
  node: StepNode;
  nodes: StepNode[];
  edges: Edge[];
  schema: SchemaResponse;
  t: TFunction;
  disabled: boolean;
  onConfig: (config: Record<string, unknown>) => void;
  onRename: (id: string) => boolean;
  onConnect: (target: string, when?: Branch) => void;
  onDisconnect: (id: string) => void;
  onDelete: () => void;
  onType: (type: NodeType) => void;
  onOnError: (policy: OnError) => void;
  options: Record<string, Option[]>;
}) {
  const type = schema.nodeTypes.find((n) => n.type === node.data.type);
  const continues = node.data.onError === "continue";
  const typeBranches = (type?.branches ?? []) as Branch[];
  // Branch choices for a new edge; "" is the normal output of a step without branches.
  const branches: (Branch | "")[] = continues
    ? [
        ...(typeBranches.length > 0 ? typeBranches : ([""] as const)),
        ERROR_BRANCH,
      ]
    : typeBranches;
  const [id, setId] = useState(node.id);
  const [idError, setIdError] = useState(false);
  const targets = nodes.filter(
    (n) => n.id !== node.id && !isTrigger(n.data.type),
  );
  const [target, setTarget] = useState(targets[0]?.id ?? "");
  const [when, setWhen] = useState<Branch | "">(branches[0] ?? "");
  const selectedWhen = branches.includes(when) ? when : (branches[0] ?? "");
  const outgoing = edges.filter((e) => e.source === node.id);
  function rename() {
    const ok = ID_PATTERN.test(id) && onRename(id);
    setIdError(!ok && id !== node.id);
  }
  const triggers = schema.nodeTypes.filter((n) => n.trigger);
  return (
    <>
      <h2>{t("node_settings")}</h2>
      {isTrigger(node.data.type) && triggers.length > 1 ? (
        <div className="field">
          <label htmlFor="trigger-type">{t("trigger_type")}</label>
          <select
            id="trigger-type"
            value={node.data.type}
            disabled={disabled}
            onChange={(e) => {
              const next = triggers.find((n) => n.type === e.target.value);
              if (next) onType(next);
            }}
          >
            {triggers.map((n) => (
              <option key={n.type} value={n.type}>
                {t(typeKey(n.type), { defaultValue: n.type })}
              </option>
            ))}
          </select>
        </div>
      ) : (
        <p className="hint">
          {t(typeKey(node.data.type), { defaultValue: node.data.type })}
        </p>
      )}
      <div className="field">
        <label htmlFor="node-id">{t("node_id")}</label>
        <input
          id="node-id"
          value={id}
          disabled={disabled}
          maxLength={64}
          aria-invalid={idError}
          onChange={(e) => setId(e.target.value)}
          onBlur={rename}
          onKeyDown={(e) => e.key === "Enter" && rename()}
        />
        {idError && <small className="error">{t("invalid_node_id")}</small>}
      </div>
      {type ? (
        <SchemaForm
          root={schema.schema}
          pointer={type.configSchema}
          value={node.data.config}
          onChange={onConfig}
          t={t}
          disabled={disabled}
          prefix={"config-" + node.id}
          options={options}
        />
      ) : (
        <p className="error">{t("unknown_node_type")}</p>
      )}
      {node.data.type === "jira.trigger" && (
        <TestTrigger config={node.data.config} t={t} disabled={disabled} />
      )}
      {!isTrigger(node.data.type) && node.data.type !== "core.fail" && (
        <div className="field">
          <label htmlFor="node-on-error">{t("on_error")}</label>
          <select
            id="node-on-error"
            value={continues ? "continue" : "stop"}
            disabled={disabled}
            aria-describedby="node-on-error-help"
            onChange={(e) => onOnError(e.target.value as OnError)}
          >
            <option value="stop">{t("on_error_stop")}</option>
            <option value="continue">{t("on_error_continue")}</option>
          </select>
          <small id="node-on-error-help" className="hint">
            {t(continues ? "on_error_continue_help" : "on_error_stop_help")}
          </small>
        </div>
      )}
      <h3>{t("connections_out")}</h3>
      {outgoing.length === 0 && (
        <p className="hint">{t("no_connections_out")}</p>
      )}
      <ul className="edgeList">
        {outgoing.map((e) => (
          <li key={e.id}>
            <span>
              → {e.target}
              {e.sourceHandle && e.sourceHandle !== "out"
                ? ` (${t("branch_" + e.sourceHandle, { defaultValue: e.sourceHandle })})`
                : ""}
            </span>
            {!disabled && (
              <button
                className="icon"
                aria-label={t("remove_edge", { target: e.target })}
                onClick={() => onDisconnect(e.id)}
              >
                <X size={14} />
              </button>
            )}
          </li>
        ))}
      </ul>
      {!disabled && targets.length > 0 && (
        <div className="edgeForm">
          <label htmlFor="edge-target">{t("connect_to")}</label>
          <select
            id="edge-target"
            value={target}
            onChange={(e) => setTarget(e.target.value)}
          >
            {targets.map((n) => (
              <option key={n.id} value={n.id}>
                {n.id}
              </option>
            ))}
          </select>
          {branches.length > 0 && (
            <>
              <label htmlFor="edge-branch">{t("branch")}</label>
              <select
                id="edge-branch"
                value={selectedWhen}
                onChange={(e) => setWhen(e.target.value as Branch | "")}
              >
                {branches.map((b) => (
                  <option key={b} value={b}>
                    {b === ""
                      ? t("branch_normal")
                      : t("branch_" + b, { defaultValue: b })}
                  </option>
                ))}
              </select>
            </>
          )}
          <button
            className="secondary"
            onClick={() => onConnect(target, selectedWhen || undefined)}
          >
            <Plus size={14} />
            {t("add_edge")}
          </button>
        </div>
      )}
      {!disabled && !isTrigger(node.data.type) && (
        <div className="connectionActions">
          <button className="secondary" onClick={onDelete}>
            <Trash2 size={14} />
            {t("delete_step")}
          </button>
        </div>
      )}
    </>
  );
}
