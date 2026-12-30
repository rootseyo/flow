import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
} from "react";
import {
  Background,
  Controls,
  Handle,
  useUpdateNodeInternals,
  Position,
  ReactFlow,
  applyEdgeChanges,
  applyNodeChanges,
  type Connection,
  type Edge,
  type EdgeChange,
  type NodeChange,
  type NodeProps,
  type ReactFlowInstance,
} from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import {
  ArrowLeft,
  CheckCircle2,
  Pencil,
  Play,
  Plus,
  Save,
  FileDown,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import type { TFunction } from "i18next";
import type { components } from "../api/schema";
import { ApiError, request } from "../api/client";
import i18n from "../locale";
import { setNavigationGuard } from "../route";
import {
  ERROR_BRANCH,
  ID_PATTERN,
  isBranch,
  statusKey,
  isTrigger,
  connectionProblem,
  fromDefinition,
  renameNode,
  setOnError,
  terminal,
  toDefinition,
  toFlowEdge,
  toLayout,
  uniqueId,
  type Branch,
  type Definition,
  type Execution,
  type NodeType,
  type OnError,
  type StepNode,
} from "./model";
import { ExecutionDetail } from "./ExecutionDetail";
import { approve, workflowPayload } from "../passkey";
import {
  SchemaForm,
  defaults,
  type JSONSchema,
  type Option,
} from "./SchemaForm";
import { ActivationPanel, TestTrigger } from "./Activation";
import { emptyFieldMessage } from "./validation";
import { TestInput } from "./TestInput";
import { download, fileName, workflowFile } from "./workflowFile";

type Workflow = components["schemas"]["Workflow"];
type Draft = components["schemas"]["WorkflowDraft"];
type Version = components["schemas"]["WorkflowVersion"];
type ConnectionOption = {
  id: string;
  name: string;
  connector: string;
  status: string;
};
type AIAgentOption = { id: string; name: string; provider: string; model: string };
type Member = components["schemas"]["Member"];
type SchemaResponse = { schema: JSONSchema; nodeTypes: NodeType[] };

const editors = ["Administrator", "Editor"];
const runners = ["Administrator", "Operator", "Editor"];
export const typeKey = (type: string) => "type_" + type.replace(/\./g, "_");

type Context = { t: TFunction; types: NodeType[] };
const EditorContext = createContext<Context | null>(null);

function summary(config: Record<string, unknown>) {
  const text =
    config.title ??
    config.expression ??
    config.items ??
    config.text ??
    config.targetStatus ??
    config.fields ??
    config.jql;
  return typeof text === "string" ? text : "";
}

function StepCard({ id, data, selected }: NodeProps<StepNode>) {
  const { t, types } = useContext(EditorContext)!;
  const branches = types.find((n) => n.type === data.type)?.branches ?? [];
  // The error handle appears and disappears with the policy; React Flow only
  // draws edges to handles it has measured.
  const updateNodeInternals = useUpdateNodeInternals();
  useEffect(
    () => updateNodeInternals(id),
    [id, data.onError, updateNodeInternals],
  );
  return (
    <div
      className={
        "step" +
        (selected ? " selected" : "") +
        (data.status ? " " + data.status : "")
      }
    >
      {!isTrigger(data.type) && (
        <Handle type="target" position={Position.Left} />
      )}
      <span className="stepType">
        {t(typeKey(data.type), { defaultValue: data.type })}
      </span>
      <strong>{id}</strong>
      {summary(data.config) && <code>{summary(data.config)}</code>}
      {data.status && (
        <span className="stepStatus">{t("status_" + data.status)}</span>
      )}
      {branches.length > 0 ? (
        branches.map((branch, i) => (
          <Handle
            key={branch}
            id={branch}
            type="source"
            position={Position.Right}
            style={{ top: `${((i + 1) * 100) / (branches.length + 1)}%` }}
          >
            <span className="handleLabel">
              {t("branch_" + branch, { defaultValue: branch })}
            </span>
          </Handle>
        ))
      ) : (
        <Handle id="out" type="source" position={Position.Right} />
      )}
      {data.onError === "continue" && (
        <Handle
          id={ERROR_BRANCH}
          type="source"
          position={Position.Bottom}
          className="errorHandle"
          aria-label={t("branch_error")}
        >
          <span className="handleLabel">{t("branch_error")}</span>
        </Handle>
      )}
    </div>
  );
}
const flowNodeTypes = { step: StepCard };

export function Editor({
  workflow,
  role,
  lang,
  back,
}: {
  workflow: Workflow;
  role: string;
  lang: string;
  back: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const canEdit = editors.includes(role);
  const canRun = runners.includes(role);
  const [schema, setSchema] = useState<SchemaResponse | null>(null);
  const [nodes, setNodes] = useState<StepNode[]>([]);
  const [edges, setEdges] = useState<Edge[]>([]);
  const [draft, setDraft] = useState<Draft | null>(null);
  const [workflowName, setWorkflowName] = useState(workflow.name);
  const [editingName, setEditingName] = useState(false);
  const [nameInput, setNameInput] = useState(workflow.name);
  const [renaming, setRenaming] = useState(false);
  const [renameError, setRenameError] = useState("");
  const [latest, setLatest] = useState(workflow.latestVersion);
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
  const [detail, setDetail] = useState("");
  const [message, setMessage] = useState("");
  const [leave, setLeave] = useState(false);
  const [runInput, setRunInput] = useState("{}");
  const [runVersion, setRunVersion] = useState(workflow.latestVersion);
  const [executions, setExecutions] = useState<Execution[]>([]);
  const [current, setCurrent] = useState<Execution | null>(null);
  const stream = useRef<EventSource | null>(null);
  const [options, setOptions] = useState<Record<string, Option[]>>({});
  const flow = useRef<ReactFlowInstance<StepNode> | null>(null);
  const base = "workflows/" + workflow.id;

  useEffect(() => {
    document.title = `${workflowName} · BrightFlow`;
  }, [workflowName]);

  useEffect(() => {
    if (!dirty) {
      setNavigationGuard(null);
      return;
    }
    setNavigationGuard(() => {
      setLeave(true);
      return false;
    });
    const onBeforeUnload = (e: BeforeUnloadEvent) => {
      e.preventDefault();
    };
    window.addEventListener("beforeunload", onBeforeUnload);
    return () => {
      setNavigationGuard(null);
      window.removeEventListener("beforeunload", onBeforeUnload);
    };
  }, [dirty]);

  async function run(job: () => Promise<void>) {
    setBusy(true);
    setError("");
    setDetail("");
    setMessage("");
    try {
      await job();
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(code) ? code : "failed");
      setDetail(e instanceof ApiError ? e.detail : "");
    } finally {
      setBusy(false);
    }
  }

  function applyDraft(next: Draft) {
    const graph = fromDefinition(next.definition, next.layout);
    setNodes(graph.nodes);
    setEdges(graph.edges);
    setDraft(next);
    setDirty(false);
  }

  const loadExecutions = useCallback(async () => {
    const page = await request<{ items: Execution[] }>(base + "/executions");
    setExecutions(page.items);
  }, [base]);

  async function reload() {
    const [types, next, connections, aiAgents, members] = await Promise.all([
      request<SchemaResponse>("workflow-schema"),
      request<Draft>(base + "/draft"),
      request<{ items: ConnectionOption[] }>("connection-options"),
      request<{ items: AIAgentOption[] }>("ai-agent-options").catch(() => ({ items: [] as AIAgentOption[] })),
      request<{ items: Member[] }>("members").catch(() => ({ items: [] as Member[] })),
      loadExecutions(),
    ]);
    setSchema(types);
    const option = (c: ConnectionOption) => ({
      value: c.id,
      label: `${c.name} (${t("status_" + c.status)})`,
    });
    const byConnector: Record<string, Option[]> = {
      connections: connections.items.map(option),
      aiAgents: aiAgents.items.map((a) => ({ value: a.id, label: `${a.name} (${a.model})` })),
      members: members.items
        .filter((m) => !m.disabled)
        .map((m) => ({ value: m.id, label: m.name ? `${m.name} (${m.email})` : m.email })),
    };
    for (const c of connections.items) {
      (byConnector["connections:" + c.connector] ??= []).push(option(c));
    }
    setOptions(byConnector);
    applyDraft(next);
  }

  useEffect(() => {
    void run(reload);
    return () => stream.current?.close();
  }, [workflow.id]);

  useEffect(() => {
    if (!dirty) return;
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);

  const onNodesChange = useCallback((changes: NodeChange<StepNode>[]) => {
    setNodes((ns) => applyNodeChanges(changes, ns));
    if (changes.some((c) => c.type === "position" || c.type === "remove"))
      setDirty(true);
  }, []);
  const onEdgesChange = useCallback((changes: EdgeChange[]) => {
    setEdges((es) => applyEdgeChanges(changes, es));
    if (changes.some((c) => c.type === "remove")) setDirty(true);
  }, []);

  function connect(source: string, target: string, when?: Branch) {
    const problem = connectionProblem(nodes, edges, source, target, when);
    if (problem) {
      setError(problem);
      return;
    }
    setEdges((es) => [...es, toFlowEdge(source, target, when)]);
    setDirty(true);
  }
  const onConnect = (c: Connection) => {
    const when = isBranch(c.sourceHandle) ? c.sourceHandle : undefined;
    connect(c.source, c.target, when);
  };

  function addStep(type: NodeType) {
    if (!schema) return;
    const anchor = nodes.find((n) => n.selected);
    const x = anchor
      ? anchor.position.x + 260
      : Math.max(0, ...nodes.map((n) => n.position.x)) + 260;
    let y = anchor ? anchor.position.y : 0;
    // Move down until the slot is free so new steps never cover existing ones.
    while (
      nodes.some(
        (n) =>
          Math.abs(n.position.x - x) < 200 && Math.abs(n.position.y - y) < 100,
      )
    )
      y += 120;
    const id = uniqueId(nodes, type.type);
    setNodes((ns) => [
      ...ns.map((n) => ({ ...n, selected: false })),
      {
        id,
        type: "step",
        position: { x, y },
        selected: true,
        data: {
          type: type.type,
          config: defaults(schema.schema, type.configSchema),
        },
      },
    ]);
    if (anchor && anchor.data.type !== "core.fail") {
      // Continue from the selected step, preferring a branch that is still unused.
      // Terminal failure nodes do not lead to follow-up steps.
      const branches = (schema.nodeTypes.find(
        (n) => n.type === anchor.data.type,
      )?.branches ?? []) as Branch[];
      const when =
        branches.find(
          (b) =>
            !edges.some((e) => e.source === anchor.id && e.sourceHandle === b),
        ) ?? branches[0];
      setEdges((es) => [...es, toFlowEdge(anchor.id, id, when)]);
    }
    setDirty(true);
    // Keep the new step in view; React Flow measures it on the next frame.
    window.setTimeout(
      () =>
        void flow.current?.fitView({
          padding: 0.3,
          maxZoom: 1,
          duration: window.matchMedia?.("(prefers-reduced-motion: reduce)")
            .matches
            ? 0
            : 200,
        }),
      50,
    );
  }

  const selected = nodes.find((n) => n.selected) ?? null;
  const definition = () => toDefinition(nodes, edges);

  function save() {
    if (!draft) return;
    void run(async () => {
      const saved = await request<Draft>(base + "/draft", "PUT", {
        revision: draft.revision,
        baseVersion: draft.baseVersion,
        definition: definition(),
        layout: toLayout(nodes),
      });
      setDraft(saved);
      setDirty(false);
      setMessage(t("draft_saved"));
      if (saved.problem) {
        setError("draft_not_publishable");
        setDetail(saved.problem);
      }
    });
  }

  function validate() {
    void run(async () => {
      await request(`workflow-schema/validate`, "POST", {
        definition: definition(),
      });
      setMessage(t("workflow_valid"));
    });
  }

  /**
   * Agents run a workflow's fixed commands only with the publishing
   * administrator's passkey approval, which covers every command step.
   */
  async function approveCommands(current: Definition): Promise<Definition> {
    const commands = current.nodes.filter(
      (n) => n.type === "agent.run" && typeof n.config.command === "string" && n.config.command !== "",
    );
    if (commands.length === 0) return current;
    const signers = (await request<{ items: { credentialId: string; mine: boolean }[] }>("agents/signers")).items
      .filter((signer) => signer.mine)
      .map((signer) => signer.credentialId);
    if (signers.length === 0) throw new ApiError("agent_signer_mine_required");
    const steps = commands.map((n) => {
      const agent = typeof n.config.agent === "string" ? n.config.agent : "";
      const label = typeof n.config.label === "string" ? n.config.label : "";
      return { ...(agent ? { agent } : { label }), command: n.config.command as string };
    });
    let signed;
    try {
      signed = await approve(workflowPayload(steps), signers);
    } catch {
      throw new ApiError("agent_approval_cancelled");
    }
    return {
      ...current,
      nodes: current.nodes.map((n) => (commands.includes(n) ? { ...n, config: { ...n.config, approval: signed } } : n)),
    };
  }

  function publish() {
    if (!draft) return;
    void run(async () => {
      const version = await request<Version>(base + "/versions", "POST", {
        baseVersion: draft.baseVersion,
        definition: await approveCommands(definition()),
        layout: toLayout(nodes),
        draftRevision: draft.revision,
      });
      setLatest(version.version);
      setRunVersion(version.version);
      setDraft({
        ...draft,
        revision: 0,
        baseVersion: version.version,
        problem: "",
      });
      setDirty(false);
      setMessage(t("published", { version: version.version }));
    });
  }

  function watch(execution: Execution) {
    stream.current?.close();
    stream.current = null;
    setCurrent(execution);
    if (terminal(execution)) return;
    const source = new EventSource(`/api/v1/executions/${execution.id}/events`);
    stream.current = source;
    source.addEventListener("execution", (event) => {
      const next = JSON.parse(
        (event as MessageEvent<string>).data,
      ) as Execution;
      setCurrent(next);
      if (terminal(next)) {
        source.close();
        void loadExecutions().catch(() => undefined);
      }
    });
  }

  function execute(e: FormEvent) {
    e.preventDefault();
    let input: unknown;
    try {
      input = JSON.parse(runInput);
    } catch {
      input = null;
    }
    if (!input || typeof input !== "object" || Array.isArray(input)) {
      setError("invalid_input_json");
      setDetail("");
      return;
    }
    void run(async () => {
      const execution = await request<Execution>(
        `${base}/versions/${runVersion}/executions`,
        "POST",
        { input },
      );
      setMessage(t("run_started"));
      watch(execution);
      await loadExecutions();
    });
  }

  function clearResults() {
    stream.current?.close();
    stream.current = null;
    setCurrent(null);
  }

  function inspect(id: string) {
    void run(async () => watch(await request<Execution>("executions/" + id)));
  }

  async function commitRename() {
    if (renaming) return;
    const trimmed = nameInput.trim();
    if (!trimmed || trimmed.length > 120) {
      setRenameError("invalid_workflow");
      return;
    }
    if (trimmed === workflowName) {
      setEditingName(false);
      setRenameError("");
      return;
    }
    setRenaming(true);
    setRenameError("");
    try {
      const updated = await request<Workflow>(base, "PATCH", {
        name: trimmed,
      });
      setWorkflowName(updated.name);
      setNameInput(updated.name);
      setEditingName(false);
      setMessage("workflow_renamed");
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setRenameError(i18n.exists(code) ? code : "failed");
    } finally {
      setRenaming(false);
    }
  }

  const statuses = useMemo(
    () => new Map(current?.nodes.map((n) => [n.nodeId, n.status]) ?? []),
    [current],
  );
  const shown = useMemo(
    () =>
      nodes.map((n) =>
        statuses.has(n.id)
          ? { ...n, data: { ...n.data, status: statuses.get(n.id) } }
          : n,
      ),
    [nodes, statuses],
  );

  const context = useMemo(
    () => ({ t, types: schema?.nodeTypes ?? [] }),
    [t, schema],
  );

  return (
    <EditorContext.Provider value={context}>
      <div className="editorTop">
        {leave ? (
          <button
            className="secondary"
            onClick={() => {
              setNavigationGuard(null);
              back();
            }}
          >
            <X size={15} />
            {t("discard_changes")}
          </button>
        ) : (
          <button
            className="secondary"
            onClick={() => (dirty ? setLeave(true) : back())}
          >
            <ArrowLeft size={15} />
            {t("workflows")}
          </button>
        )}
        <div className="editorTitle">
          {editingName ? (
            <div className="renameBox">
              <input
                type="text"
                aria-label={t("rename_workflow")}
                value={nameInput}
                maxLength={120}
                disabled={renaming}
                autoFocus
                onChange={(e) => setNameInput(e.target.value)}
                onBlur={() => void commitRename()}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    void commitRename();
                  } else if (e.key === "Escape") {
                    setEditingName(false);
                    setNameInput(workflowName);
                    setRenameError("");
                  }
                }}
              />
              {renameError && (
                <p role="alert" className="error">
                  {t(renameError)}
                </p>
              )}
            </div>
          ) : (
            <div className="editorTitleRow">
              <h1>{workflowName}</h1>
              {canEdit && (
                <button
                  type="button"
                  className="icon"
                  aria-label={t("rename_workflow")}
                  onClick={() => {
                    setNameInput(workflowName);
                    setRenameError("");
                    setEditingName(true);
                  }}
                >
                  <Pencil size={15} />
                </button>
              )}
            </div>
          )}
          <span className="hint" role="note">
            {dirty
              ? t("unsaved")
              : draft && draft.revision > 0
                ? t("draft_revision", {
                    revision: draft.revision,
                    version: draft.baseVersion,
                  })
                : t("matches_version", { version: latest })}
          </span>
        </div>
        {canEdit && (
          <div className="toolbar">
            <button
              className="secondary"
              disabled={busy || !draft}
              onClick={() =>
                download(
                  fileName(workflowName),
                  workflowFile([
                    {
                      name: workflowName,
                      definition: definition(),
                      layout: toLayout(nodes),
                    },
                  ]),
                )
              }
            >
              <FileDown size={15} />
              {t("export_workflow")}
            </button>
            <button
              className="secondary"
              disabled={busy || !draft}
              onClick={save}
            >
              <Save size={15} />
              {t("save_draft")}
            </button>
            <button
              className="secondary"
              disabled={busy || !draft}
              onClick={validate}
            >
              <CheckCircle2 size={15} />
              {t("validate")}
            </button>
            <button
              className="primary"
              disabled={busy || !draft}
              onClick={publish}
            >
              <Upload size={15} />
              {t("publish")}
            </button>
          </div>
        )}
      </div>
      {!canEdit && <p className="notice">{t("read_only")}</p>}
      {error && (
        <div role="alert" className="error">
          <p>{t(error)}</p>
          {detail && (() => {
            const friendly = emptyFieldMessage(
              detail,
              (id) => nodes.find((n) => n.id === id)?.data.type,
              t,
            );
            if (friendly) {
              return (
                <>
                  <p>{friendly}</p>
                  <details>
                    <summary>{t("validation_raw_detail")}</summary>
                    <code className="detail">{detail}</code>
                  </details>
                </>
              );
            }
            return <code className="detail">{detail}</code>;
          })()}
          {(error === "stale_workflow_draft" ||
            error === "stale_workflow_version") && (
            <button className="secondary" onClick={() => void run(reload)}>
              {t("reload")}
            </button>
          )}
        </div>
      )}
      {message && (
        <p role="status" className="notice">
          {message}
        </p>
      )}
      <div className="editorGrid">
        <section className="canvasPanel">
          {canEdit && schema && (
            <div className="palette" role="group" aria-label={t("add_step")}>
              {schema.nodeTypes
                .filter((n) => !n.trigger)
                .map((n) => (
                  <button
                    key={n.type}
                    className="secondary"
                    disabled={busy}
                    onClick={() => addStep(n)}
                  >
                    <Plus size={14} />
                    {t(typeKey(n.type), { defaultValue: n.type })}
                  </button>
                ))}
            </div>
          )}
          <div className="canvas" aria-label={t("canvas")}>
            <ReactFlow
              nodes={shown}
              edges={edges}
              nodeTypes={flowNodeTypes}
              onNodesChange={onNodesChange}
              onEdgesChange={onEdgesChange}
              onConnect={onConnect}
              isValidConnection={(c) =>
                !connectionProblem(
                  nodes,
                  edges,
                  c.source,
                  c.target,
                  c.sourceHandle === "out"
                    ? undefined
                    : (c.sourceHandle ?? undefined),
                )
              }
              nodesDraggable={canEdit}
              nodesConnectable={canEdit}
              edgesFocusable={canEdit}
              deleteKeyCode={canEdit ? ["Backspace", "Delete"] : null}
              fitView
              fitViewOptions={{ padding: 0.3, maxZoom: 1 }}
              // The mouse wheel scrolls the page; zoom with the controls or a pinch.
              zoomOnScroll={false}
              panOnScroll={false}
              preventScrolling={false}
              onInit={(instance) => {
                flow.current = instance;
              }}
              proOptions={{ hideAttribution: true }}
              colorMode={
                document.documentElement.dataset.theme === "dark"
                  ? "dark"
                  : "light"
              }
            >
              <Background gap={20} />
              <Controls showInteractive={false} />
            </ReactFlow>
          </div>
        </section>
        <section className="inspector panel">
          {selected && schema ? (
            <Inspector
              key={selected.id + selected.data.type}
              node={selected}
              options={options}
              onType={(type) => {
                setNodes((ns) =>
                  ns.map((n) =>
                    n.id === selected.id
                      ? {
                          ...n,
                          data: {
                            type: type.type,
                            config: defaults(schema.schema, type.configSchema),
                          },
                        }
                      : n,
                  ),
                );
                setDirty(true);
              }}
              nodes={nodes}
              edges={edges}
              schema={schema}
              t={t}
              disabled={!canEdit || busy}
              onConfig={(config) => {
                setNodes((ns) =>
                  ns.map((n) =>
                    n.id === selected.id
                      ? { ...n, data: { ...n.data, config } }
                      : n,
                  ),
                );
                setDirty(true);
              }}
              onRename={(to) => {
                const next = renameNode(nodes, edges, selected.id, to);
                if (!next) return false;
                setNodes(next.nodes);
                setEdges(next.edges);
                setDirty(true);
                return true;
              }}
              onConnect={(target, when) => connect(selected.id, target, when)}
              onOnError={(policy) => {
                const next = setOnError(nodes, edges, selected.id, policy);
                setNodes(next.nodes);
                setEdges(next.edges);
                setDirty(true);
              }}
              onDisconnect={(id) => {
                setEdges((es) => es.filter((e) => e.id !== id));
                setDirty(true);
              }}
              onDelete={() => {
                setNodes((ns) => ns.filter((n) => n.id !== selected.id));
                setEdges((es) =>
                  es.filter(
                    (e) => e.source !== selected.id && e.target !== selected.id,
                  ),
                );
                setDirty(true);
              }}
            />
          ) : (
            <>
              <h2>{t("node_settings")}</h2>
              <p className="hint">{t("no_selection")}</p>
            </>
          )}
        </section>
      </div>
      <ActivationPanel
        workflowId={workflow.id}
        version={runVersion}
        latest={latest}
        canActivate={canRun}
        t={t}
        lang={lang}
      />
      <div className="columns runColumns">
        <section className="panel">
          <h2>{t("run_workflow")}</h2>
          {canRun ? (
            <form onSubmit={execute}>
              <fieldset disabled={busy}>
                <label htmlFor="run-version">{t("run_version")}</label>
                <select
                  id="run-version"
                  value={runVersion}
                  onChange={(e) => setRunVersion(Number(e.target.value))}
                >
                  {Array.from({ length: latest }, (_, i) => latest - i).map(
                    (v) => (
                      <option key={v} value={v}>
                        {t("version_label", { version: v })}
                      </option>
                    ),
                  )}
                </select>
                <label htmlFor="run-input">{t("run_input")}</label>
                <TestInput
                  base={base}
                  trigger={
                    nodes.find((n) => isTrigger(n.data.type))?.data.type ?? ""
                  }
                  input={runInput}
                  disabled={busy}
                  onLoad={setRunInput}
                  t={t}
                  lang={lang}
                />
                <textarea
                  id="run-input"
                  className="code"
                  rows={6}
                  spellCheck={false}
                  value={runInput}
                  onChange={(e) => setRunInput(e.target.value)}
                />
                <div className="actions">
                  <button className="primary">
                    <Play size={15} />
                    {t("run")}
                  </button>
                </div>
              </fieldset>
            </form>
          ) : (
            <p className="hint">{t("permission_denied")}</p>
          )}
          <h2 className="spaced">{t("executions")}</h2>
          {executions.length === 0 && (
            <p className="hint">{t("no_executions")}</p>
          )}
          {executions.map((e) => (
            <button
              key={e.id}
              className="connectionRow"
              aria-pressed={current?.id === e.id}
              onClick={() => inspect(e.id)}
            >
              <strong>
                {t("version_label", { version: e.version })} ·{" "}
                {t(statusKey(e))}
              </strong>
              <span>{new Date(e.createdAt).toLocaleString(lang)}</span>
            </button>
          ))}
        </section>
        <section className="panel" aria-live="polite">
          <div className="connectionHeader">
            <h2>{t("execution_detail")}</h2>
            {current && (
              <button className="secondary" onClick={clearResults}>
                {t("clear_results")}
              </button>
            )}
          </div>
          {current ? (
            <ExecutionDetail
              execution={current}
              t={t}
              onRerun={
                canRun
                  ? async (ex) => {
                      const created = await request<Execution>(
                        `${base}/versions/${ex.version}/executions`,
                        "POST",
                        { input: ex.input },
                      );
                      watch(created);
                      void loadExecutions();
                    }
                  : undefined
              }
            />
          ) : (
            <p className="hint">{t("no_execution_selected")}</p>
          )}
        </section>
      </div>
    </EditorContext.Provider>
  );
}

function Inspector({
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
