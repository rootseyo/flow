import { useEffect, useState, type FormEvent } from "react";
import {
  BookOpen,
  CalendarClock,
  Hand,
  Mail,
  Plus,
  Server,
  SquareKanban,
  Webhook,
} from "lucide-react";
import type { components } from "../api/schema";
import { request } from "../api/client";
import i18n from "../locale";
import { starter, type Definition } from "./model";

type Workflow = components["schemas"]["Workflow"];
type App = "jira" | "confluence" | "gmail";
export type Template = {
  id: string;
  start: "jira" | "schedule" | "webhook" | "manual";
  apps: App[];
  definition: Definition;
  layout: { nodes: Record<string, { x: number; y: number }> };
};
type ConnectionOption = {
  id: string;
  name: string;
  connector: string;
  status: string;
  authType: string;
  dataCenter?: boolean;
};
/**
 * Where a workflow starts. Jira Cloud and Data Center share the Jira nodes.
 * BrightFlow connects to Atlassian Cloud only, so Data Center is offered only
 * to workspaces that already have a Data Center connection.
 */
export type Start =
  | "jira_cloud"
  | "jira_dc"
  | "confluence"
  | "gmail"
  | "schedule"
  | "webhook"
  | "manual";
const starts: { id: Start; icon: typeof Plus }[] = [
  { id: "jira_cloud", icon: SquareKanban },
  { id: "jira_dc", icon: Server },
  { id: "confluence", icon: BookOpen },
  { id: "gmail", icon: Mail },
  { id: "schedule", icon: CalendarClock },
  { id: "webhook", icon: Webhook },
  { id: "manual", icon: Hand },
];
const BLANK = "blank";
const AGENT_TASK = "agent_task";

/** Each blank starter has one trigger. Preserve its configuration and connector slots. */
export function withAgentTask(base: Template, agent: string, task: string): Template {
  const trigger = base.definition.nodes[0].id;
  const position = base.layout.nodes[trigger];
  return {
    ...base,
    id: AGENT_TASK,
    definition: {
      ...base.definition,
      nodes: [...base.definition.nodes, { id: "runTask", type: "agent.run", config: { agent, task } }],
      edges: [{ from: trigger, to: "runTask" }],
    },
    layout: { nodes: { ...base.layout.nodes, runTask: { x: position.x + 280, y: position.y } } },
  };
}

/** Starting points offered; Data Center only with an existing Data Center connection. */
export function startsFor(connections: ConnectionOption[]) {
  const dataCenter = connections.some(
    (c) => c.dataCenter === true,
  );
  return starts.filter((s) => s.id !== "jira_dc" || dataCenter);
}

/** Templates offered for a starting point, those starting there first. */
export function templatesFor(start: Start, all: Template[]): Template[] {
  const app: App | null =
    (start === "jira_cloud" || start === "jira_dc")
      ? "jira"
      : start === "confluence" || start === "gmail"
        ? start
        : null;
  const matches = all.filter((tpl) =>
    app ? tpl.apps.includes(app) : tpl.start === start,
  );
  return [
    ...matches.filter((tpl) => app === "jira" && tpl.start === "jira"),
    ...matches.filter((tpl) => !(app === "jira" && tpl.start === "jira")),
  ];
}

/** Blank workflow for a starting point; Confluence and Gmail start from their templates. */
function blank(start: Start): Template | null {
  switch (start) {
    case "jira_cloud":
    case "jira_dc":
      return {
        id: BLANK,
        start: "jira",
        apps: ["jira"],
        definition: {
          schemaVersion: 1,
          nodes: [
            {
              id: "trigger",
              type: "jira.trigger",
              config: {
                connectionId: "$jira",
                events: ["jira.issue.created"],
                jql: "project = DEV",
                interval: 300,
              },
            },
          ],
          edges: [],
        },
        layout: { nodes: { trigger: { x: 0, y: 0 } } },
      };
    case "schedule":
      return {
        id: BLANK,
        start: "schedule",
        apps: [],
        definition: {
          schemaVersion: 1,
          nodes: [
            {
              id: "schedule",
              type: "core.schedule",
              config: { cron: "0 9 * * 1-5", timeZone: "Asia/Seoul" },
            },
          ],
          edges: [],
        },
        layout: { nodes: { schedule: { x: 0, y: 0 } } },
      };
    case "webhook":
      return {
        id: BLANK,
        start: "webhook",
        apps: [],
        definition: {
          schemaVersion: 1,
          nodes: [{ id: "webhook", type: "core.webhook", config: {} }],
          edges: [],
        },
        layout: { nodes: { webhook: { x: 0, y: 0 } } },
      };
    case "manual":
      return {
        id: BLANK,
        start: "manual",
        apps: [],
        definition: starter(),
        layout: { nodes: { start: { x: 0, y: 0 } } },
      };
    default:
      return null;
  }
}

function fits(c: ConnectionOption, app: App): boolean {
  return c.connector === app;
}

/**
 * Fills a template's placeholders: "$<app>" connection IDs and "@@key@@"
 * localized text (escaped for a single-quoted CEL string). Mirrors
 * integrations.Template.Instantiate.
 */
export function instantiate(
  tpl: Template,
  connections: Partial<Record<App, string>>,
  text: (key: string) => string,
): Definition {
  let document = JSON.stringify(tpl.definition);
  for (const [app, id] of Object.entries(connections)) {
    document = document.split(`"$${app}"`).join(JSON.stringify(id));
  }
  document = document.replace(/@@([a-z0-9_]+)@@/g, (_, key: string) => {
    const cel = text(key).replace(/\\/g, "\\\\").replace(/'/g, "\\'");
    return JSON.stringify(cel).slice(1, -1);
  });
  return JSON.parse(document) as Definition;
}

export function NewWorkflow({
  lang,
  busy,
  run,
  created,
}: {
  lang: string;
  busy: boolean;
  run: (job: () => Promise<void>) => void;
  created: (workflow: Workflow) => void;
}) {
  const t = i18n.getFixedT(lang);
  const [templates, setTemplates] = useState<Template[]>([]);
  const [connections, setConnections] = useState<ConnectionOption[]>([]);
  const [connectors, setConnectors] = useState<
    { type: string; available?: boolean }[]
  >([]);
  const [start, setStart] = useState<Start | null>(null);
  const [choiceId, setChoiceId] = useState<string | null>(null);
  const [picked, setPicked] = useState<Partial<Record<App, string>>>({});
  const [agent, setAgent] = useState("");
  const [task, setTask] = useState("");
  const [name, setName] = useState("");
  const [nameError, setNameError] = useState(false);
  useEffect(() => {
    void Promise.all([
      request<{ items: Template[] }>("workflow-templates"),
      request<{ items: ConnectionOption[] }>("connection-options"),
      request<{ items: { type: string; available?: boolean }[] }>("connectors").catch(
        () => ({ items: [] }),
      ),
    ])
      .then(([tpl, conn, cat]) => {
        setTemplates(tpl.items);
        setConnections(conn.items);
        setConnectors(cat.items);
      })
      .catch(() => undefined);
  }, []);
  const unavailable = (id: Start): boolean => {
    if (id !== "gmail" && id !== "confluence") return false;
    const entry = connectors.find((c) => c.type === id);
    return entry?.available === false;
  };
  const visibleStarts = startsFor(connections);
  const base = start && blank(start);
  const startTrigger: Template["start"] | null =
    start === "jira_cloud" || start === "jira_dc"
      ? "jira"
      : start === "schedule" || start === "webhook" || start === "manual"
        ? start
        : null;
  const matchedTemplates = start ? templatesFor(start, templates) : [];
  const primaryTemplates = startTrigger
    ? matchedTemplates.filter((tpl) => tpl.start === startTrigger)
    : matchedTemplates;
  const relatedTemplates = startTrigger
    ? matchedTemplates.filter((tpl) => tpl.start !== startTrigger)
    : [];
  const primaryOptions = start
    ? [base, ...(base ? [withAgentTask(base, agent, task)] : []), ...primaryTemplates].filter(
        (tpl): tpl is Template => tpl !== null,
      )
    : [];
  const options = [...primaryOptions, ...relatedTemplates];
  const choice = options.find((tpl) => tpl.id === choiceId);
  function choose(tpl: Template) {
    setChoiceId(tpl.id);
    const next: Partial<Record<App, string>> = {};
    for (const app of tpl.apps) {
      const first = connections.find((c) => fits(c, app));
      if (first) next[app] = first.id;
    }
    setPicked(next);
    setName(tpl.id === BLANK ? "" : t("template_" + tpl.id));
    setNameError(false);
  }
  const missing = choice ? choice.apps.filter((app) => !picked[app]) : [];
  function create(e: FormEvent) {
    e.preventDefault();
    if (!choice || missing.length) return;
    const trimmed = name.trim();
    if (!trimmed) {
      setNameError(true);
      return;
    }
    setNameError(false);
    run(async () => {
      const workflow = await request<Workflow>("workflows", "POST", {
        name: trimmed,
        definition: instantiate(choice, picked, (key) => t(key)),
        layout: choice.layout,
      });
      created(workflow);
    });
  }
  return (
    <form className="panel newWorkflow" onSubmit={create}>
      <h2>{t("new_workflow")}</h2>
      <fieldset disabled={busy}>
        <p className="hint">{t("start_question")}</p>
        <div
          className="kindPicker"
          role="radiogroup"
          aria-label={t("start_question")}
        >
          {visibleStarts.map(({ id, icon: Icon }) => {
            const disabledStart = unavailable(id);
            return (
              <button
                key={id}
                type="button"
                role="radio"
                aria-checked={start === id}
                className={
                  "kindOption" +
                  (start === id ? " active" : "") +
                  (disabledStart ? " disabled" : "")
                }
                onClick={() => {
                  setStart(id);
                  setChoiceId(null);
                  setNameError(false);
                }}
              >
                <Icon size={16} />
                <strong>{t("start_" + id)}</strong>
                {disabledStart && (
                  <small className="hint">{t("connector_not_configured")}</small>
                )}
              </button>
            );
          })}
        </div>
        {start && unavailable(start) && (
          <p className="notice warning" role="status">
            {t("connector_not_configured_detail")}
          </p>
        )}
        {start && !unavailable(start) && (
          <>
            <div
              className="templateList"
              role="radiogroup"
              aria-label={t("templates")}
            >
              {primaryOptions.map((tpl) => (
                <button
                  key={tpl.id}
                  type="button"
                  role="radio"
                  aria-checked={choice?.id === tpl.id}
                  className={
                    "templateOption" + (choice?.id === tpl.id ? " active" : "")
                  }
                  onClick={() => choose(tpl)}
                >
                  <strong>
                    {t(
                      tpl.id === BLANK ? "template_blank" : "template_" + tpl.id,
                    )}
                  </strong>
                  <small>
                    {t(
                      tpl.id === BLANK
                        ? "template_blank_description"
                        : "template_" + tpl.id + "_description",
                    )}
                  </small>
                </button>
              ))}
            </div>
            {relatedTemplates.length > 0 && (
              <>
                <p className="hint">{t("related_templates")}</p>
                <div
                  className="templateList"
                  role="radiogroup"
                  aria-label={t("related_templates")}
                >
                  {relatedTemplates.map((tpl) => (
                    <button
                      key={tpl.id}
                      type="button"
                      role="radio"
                      aria-checked={choice?.id === tpl.id}
                      className={
                        "templateOption" + (choice?.id === tpl.id ? " active" : "")
                      }
                      onClick={() => choose(tpl)}
                    >
                      <strong>{t("template_" + tpl.id)}</strong>
                      <small>{t("template_" + tpl.id + "_description")}</small>
                    </button>
                  ))}
                </div>
              </>
            )}
          </>
        )}
        {choice && (
          <>
            {choice.id === AGENT_TASK && (
              <>
                <label>{t("field_agent")}
                  <input required pattern="[a-z][a-z0-9\-]{0,62}" maxLength={63} value={agent} onChange={(e) => setAgent(e.target.value)} />
                </label>
                <label>{t("field_task")}
                  <input required pattern="[a-z][a-z0-9\-]{0,62}" maxLength={63} value={task} onChange={(e) => setTask(e.target.value)} />
                </label>
              </>
            )}
            {choice.apps.map((app) => {
              const usable = connections.filter(
                (c) => fits(c, app),
              );
              return (
                <label key={app}>
                  {t("connection_for", { app: t("app_" + app) })}
                  {usable.length ? (
                    <select
                      required
                      value={picked[app] ?? ""}
                      onChange={(e) =>
                        setPicked({ ...picked, [app]: e.target.value })
                      }
                    >
                      {usable.map((c) => (
                        <option key={c.id} value={c.id}>
                          {c.name}
                        </option>
                      ))}
                    </select>
                  ) : (
                    <small className="error">
                      {t("connection_missing", { app: t("app_" + app) })}
                    </small>
                  )}
                </label>
              );
            })}
            <label>
              {t("workflow_name")}
              <input
                required
                maxLength={120}
                aria-invalid={nameError || undefined}
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  if (nameError && e.target.value.trim()) setNameError(false);
                }}
              />
              {nameError && (
                <small className="error">{t("workflow_name_required")}</small>
              )}
            </label>
            {choice.id !== BLANK && (
              <p className="hint">{t("template_review_hint")}</p>
            )}
            <div className="actions">
              <button className="primary" disabled={missing.length > 0}>
                <Plus size={15} />
                {t("create_workflow")}
              </button>
            </div>
          </>
        )}
      </fieldset>
    </form>
  );
}
