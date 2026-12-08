import { useEffect, useState, type FormEvent } from "react";
import {
  BookOpen,
  CalendarClock,
  Hand,
  Mail,
  Plus,
  Server,
  SquareKanban,
} from "lucide-react";
import type { components } from "../api/schema";
import { request } from "../api/client";
import i18n from "../locale";
import { starter, type Definition } from "./model";

type Workflow = components["schemas"]["Workflow"];
type App = "jira" | "confluence" | "gmail";
export type Template = {
  id: string;
  start: "jira" | "schedule" | "manual";
  apps: App[];
  definition: Definition;
  layout: { nodes: Record<string, { x: number; y: number }> };
};
type ConnectionOption = {
  id: string;
  name: string;
  connector: string;
  authType: string;
  status: string;
};
/**
 * Where a workflow starts. Jira Cloud and Data Center share the Jira nodes.
 * BrightFlow connects to Atlassian Cloud only, so Data Center is offered only
 * to workspaces that already have a Data Center connection.
 */
export type Start =
  "jira_cloud" | "jira_dc" | "confluence" | "gmail" | "schedule" | "manual";
const starts: { id: Start; icon: typeof Plus }[] = [
  { id: "jira_cloud", icon: SquareKanban },
  { id: "jira_dc", icon: Server },
  { id: "confluence", icon: BookOpen },
  { id: "gmail", icon: Mail },
  { id: "schedule", icon: CalendarClock },
  { id: "manual", icon: Hand },
];
const BLANK = "blank";

/** Starting points offered; Data Center only with an existing Data Center connection. */
export function startsFor(connections: ConnectionOption[]) {
  const dataCenter = connections.some(
    (c) => c.connector === "jira" && c.authType === "oauth_authorization_code",
  );
  return starts.filter((s) => s.id !== "jira_dc" || dataCenter);
}

/** Templates offered for a starting point, those starting there first. */
export function templatesFor(start: Start, all: Template[]): Template[] {
  const app: App | null =
    start === "jira_cloud" || start === "jira_dc"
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

/** Whether a connection can serve an app slot when starting from `start`. */
function fits(c: ConnectionOption, app: App, start: Start): boolean {
  if (c.connector !== app) return false;
  if (app !== "jira") return true;
  if (start === "jira_dc") return c.authType === "oauth_authorization_code";
  if (start === "jira_cloud") return c.authType !== "oauth_authorization_code";
  return true;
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
  const [start, setStart] = useState<Start | null>(null);
  const [choice, setChoice] = useState<Template | null>(null);
  const [picked, setPicked] = useState<Partial<Record<App, string>>>({});
  const [name, setName] = useState("");
  useEffect(() => {
    void Promise.all([
      request<{ items: Template[] }>("workflow-templates"),
      request<{ items: ConnectionOption[] }>("connection-options"),
    ])
      .then(([tpl, conn]) => {
        setTemplates(tpl.items);
        setConnections(conn.items);
      })
      .catch(() => undefined);
  }, []);
  const visibleStarts = startsFor(connections);
  const options = start
    ? [blank(start), ...templatesFor(start, templates)].filter(
        (tpl): tpl is Template => tpl !== null,
      )
    : [];
  function choose(tpl: Template) {
    setChoice(tpl);
    const next: Partial<Record<App, string>> = {};
    for (const app of tpl.apps) {
      const first = connections.find((c) => start && fits(c, app, start));
      if (first) next[app] = first.id;
    }
    setPicked(next);
    setName(tpl.id === BLANK ? "" : t("template_" + tpl.id));
  }
  const missing = choice ? choice.apps.filter((app) => !picked[app]) : [];
  function create(e: FormEvent) {
    e.preventDefault();
    if (!choice || missing.length) return;
    run(async () => {
      const workflow = await request<Workflow>("workflows", "POST", {
        name,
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
          {visibleStarts.map(({ id, icon: Icon }) => (
            <button
              key={id}
              type="button"
              role="radio"
              aria-checked={start === id}
              className={"kindOption" + (start === id ? " active" : "")}
              onClick={() => {
                setStart(id);
                setChoice(null);
              }}
            >
              <Icon size={16} />
              <strong>{t("start_" + id)}</strong>
            </button>
          ))}
        </div>
        {start && (
          <div
            className="templateList"
            role="radiogroup"
            aria-label={t("templates")}
          >
            {options.map((tpl) => (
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
        )}
        {choice && (
          <>
            {choice.apps.map((app) => {
              const usable = connections.filter(
                (c) => start && fits(c, app, start),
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
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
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
