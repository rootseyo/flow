import type { TFunction } from "i18next";
import {
  AlertTriangle,
  Calendar,
  FileText,
  Hand,
  Play,
  Radio,
  Trash2,
  Webhook,
} from "lucide-react";
import type { components } from "../api/schema";
import { statusKey } from "./model";

export type WorkflowSummary = components["schemas"]["Workflow"];
export type TileState = "failed" | "succeeded" | "running" | "never";
export type Filter =
  "all" | "running" | "failed" | "today" | "active" | "inactive";
export type Sort = "status" | "name" | "next" | "last";

/** The tile's border: the last run's outcome, or gray before the first run. */
export function tileState(w: WorkflowSummary): TileState {
  switch (w.lastExecution?.status) {
    case "failed":
      return "failed";
    case "succeeded":
      return "succeeded";
    case "running":
    case "queued":
      return "running";
    default:
      return "never";
  }
}

function sameDay(a: Date, b: Date) {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  );
}

/** Whether an active schedule runs again before the end of today (local time). */
export function runsToday(w: WorkflowSummary, now = new Date()): boolean {
  return !!w.nextRunAt && sameDay(new Date(w.nextRunAt), now);
}

export function hadFailures(w: WorkflowSummary): boolean {
  return tileState(w) === "failed" || (w.failed24h ?? 0) > 0;
}

export function matches(w: WorkflowSummary, filter: Filter, now = new Date()) {
  switch (filter) {
    case "running":
      return tileState(w) === "running";
    case "failed":
      return hadFailures(w);
    case "today":
      return runsToday(w, now);
    case "active":
      return !!w.active;
    case "inactive":
      return !w.active;
    default:
      return true;
  }
}

const severity: Record<TileState, number> = {
  failed: 0,
  running: 1,
  succeeded: 2,
  never: 3,
};

/** Orders workflows; "status" puts failures and running workflows first. */
export function sortWorkflows(
  items: WorkflowSummary[],
  sort: Sort,
): WorkflowSummary[] {
  const byName = (a: WorkflowSummary, b: WorkflowSummary) =>
    a.name.localeCompare(b.name);
  const time = (iso: string | undefined, missing: number) =>
    iso ? Date.parse(iso) : missing;
  return [...items].sort((a, b) => {
    switch (sort) {
      case "status":
        return (
          severity[tileState(a)] - severity[tileState(b)] ||
          Number(hadFailures(b)) - Number(hadFailures(a)) ||
          byName(a, b)
        );
      case "next":
        return (
          time(a.nextRunAt, Infinity) - time(b.nextRunAt, Infinity) ||
          byName(a, b)
        );
      case "last":
        return (
          time(b.lastExecution?.createdAt, -Infinity) -
            time(a.lastExecution?.createdAt, -Infinity) || byName(a, b)
        );
      default:
        return byName(a, b);
    }
  });
}

export function relativeTime(iso: string, lang: string, now = Date.now()) {
  // A past event never reads as future because of a small clock offset.
  const diffSec = Math.min(0, Math.round((Date.parse(iso) - now) / 1000));
  const abs = Math.abs(diffSec);
  const rtf = new Intl.RelativeTimeFormat(lang, { numeric: "auto" });
  if (abs < 60) return rtf.format(diffSec, "second");
  if (abs < 3600) return rtf.format(Math.round(diffSec / 60), "minute");
  if (abs < 86400) return rtf.format(Math.round(diffSec / 3600), "hour");
  return rtf.format(Math.round(diffSec / 86400), "day");
}

/** When the schedule runs next: "Today 07:00", "Tomorrow 07:00" or a date. */
export function nextLabel(
  w: WorkflowSummary,
  t: TFunction,
  lang: string,
  now = new Date(),
): string {
  if (!w.active) return "";
  if (w.nextRunAt) {
    const next = new Date(w.nextRunAt);
    const time = next.toLocaleTimeString(lang, {
      hour: "2-digit",
      minute: "2-digit",
    });
    if (sameDay(next, now)) return t("tile_runs_today", { time });
    const tomorrow = new Date(now);
    tomorrow.setDate(now.getDate() + 1);
    if (sameDay(next, tomorrow)) return t("tile_runs_tomorrow", { time });
    return t("tile_runs_on", {
      date: next.toLocaleDateString(lang, {
        month: "short",
        day: "numeric",
        weekday: "short",
      }),
      time,
    });
  }
  if (w.triggerKind === "polling") return t("tile_watching_jira");
  if (w.triggerKind === "webhook") return t("tile_waiting_requests");
  return "";
}

/** The trigger kind: the active trigger, or the latest version's trigger node. */
export function startKind(w: WorkflowSummary): string {
  if (w.active && w.triggerKind) return w.triggerKind;
  const type = w.startType ?? "";
  if (type === "core.schedule") return "schedule";
  if (type === "core.webhook") return "webhook";
  if (type.endsWith(".trigger") && type !== "core.trigger") return "polling";
  return "manual";
}

const DAYS: Record<string, string> = {
  "*": "cron_daily",
  "1-5": "cron_weekdays",
  "0,6": "cron_weekends",
  "6,0": "cron_weekends",
};

/** "Weekdays 10:00" for common minute-hour schedules; the raw cron otherwise. */
export function describeCron(cron: string, t: TFunction): string {
  const parts = cron.trim().split(/\s+/);
  if (parts.length === 5) {
    const [minute, hour, dom, month, dow] = parts;
    const days = DAYS[dow];
    if (
      /^\d{1,2}$/.test(minute) &&
      /^\d{1,2}$/.test(hour) &&
      dom === "*" &&
      month === "*" &&
      days
    ) {
      const time = hour.padStart(2, "0") + ":" + minute.padStart(2, "0");
      return t(days, { time });
    }
  }
  return cron;
}

export function TriggerIcon({ kind }: { kind?: string }) {
  switch (kind) {
    case "schedule":
      return <Calendar size={13} aria-hidden="true" />;
    case "polling":
      return <Radio size={13} aria-hidden="true" />;
    case "webhook":
      return <Webhook size={13} aria-hidden="true" />;
    default:
      return <Hand size={13} aria-hidden="true" />;
  }
}

/** The trigger name and, for schedules, a readable schedule. */
export function TriggerText({ w, t }: { w: WorkflowSummary; t: TFunction }) {
  const kind = startKind(w);
  return (
    <span className="triggerText">
      <TriggerIcon kind={kind} />
      {kind === "manual" ? t("tile_manual_or_off") : t("trigger_kind_" + kind)}
      {w.schedule && (
        <span
          className="tileSchedule"
          title={w.schedule.cron + " · " + w.schedule.timeZone}
        >
          {describeCron(w.schedule.cron, t)}
        </span>
      )}
    </span>
  );
}

export function StateBadge({ state, t }: { state: TileState; t: TFunction }) {
  return (
    <span className={"stateBadge " + state}>
      <span className={"statusDot " + state} aria-hidden="true" />
      {t("tile_state_" + state)}
    </span>
  );
}

export function LastRun({
  w,
  t,
  lang,
  now,
}: {
  w: WorkflowSummary;
  t: TFunction;
  lang: string;
  now: Date;
}) {
  if (!w.lastExecution) return <>{t("never_run")}</>;
  return (
    <time
      dateTime={w.lastExecution.createdAt}
      title={new Date(w.lastExecution.createdAt).toLocaleString(lang)}
    >
      {t("last_run", {
        status: t(statusKey(w.lastExecution)),
        time: relativeTime(w.lastExecution.createdAt, lang, now.getTime()),
      })}
    </time>
  );
}

export function Runs24h({ w, t }: { w: WorkflowSummary; t: TFunction }) {
  const runs = w.runs24h ?? 0;
  const failed = w.failed24h ?? 0;
  if (runs === 0) return <span className="hint">{t("tile_no_runs_24h")}</span>;
  return (
    <span className="runs24h">
      {t("tile_runs_24h", { count: runs })}
      {failed > 0 && (
        <span className="tileFailures">
          <AlertTriangle size={12} aria-hidden="true" />
          {t("tile_failed_24h", { count: failed })}
        </span>
      )}
    </span>
  );
}

/** The version a run uses: the active one, or the latest published. */
export function runVersion(w: WorkflowSummary): number {
  return w.active && w.activeVersion ? w.activeVersion : w.latestVersion;
}

function RunButton({
  w,
  t,
  disabled,
  start,
  labelled,
  describedBy,
}: {
  w: WorkflowSummary;
  t: TFunction;
  disabled: boolean;
  start: () => void;
  labelled?: boolean;
  describedBy: string;
}) {
  const unpublished = runVersion(w) < 1;
  const running = tileState(w) === "running";
  const hint = unpublished
    ? t("run_needs_publish")
    : t("run_workflow_named", { name: w.name });
  return (
    <button
      type="button"
      className={"runButton" + (labelled ? " labelled" : "")}
      aria-label={t("run_now")}
      aria-describedby={describedBy}
      title={hint}
      disabled={disabled || unpublished || running}
      onClick={start}
    >
      <Play size={13} aria-hidden="true" />
      {labelled && <span>{t("run_now")}</span>}
    </button>
  );
}

export function WorkflowTile({
  w,
  t,
  lang,
  disabled,
  canDelete,
  canRun,
  open,
  remove,
  start,
  logs,
  now = new Date(),
}: {
  w: WorkflowSummary;
  t: TFunction;
  lang: string;
  disabled: boolean;
  canDelete: boolean;
  canRun: boolean;
  open: () => void;
  remove: () => void;
  start: () => void;
  logs: () => void;
  now?: Date;
}) {
  const state = tileState(w);
  const next = nextLabel(w, t, lang, now);
  const today = runsToday(w, now);
  const titleId = "workflow-tile-" + w.id;
  return (
    <article
      className={"workflowTile " + state}
      data-state={state}
      data-testid="workflow-tile"
      aria-busy={state === "running" || undefined}
    >
      <button
        type="button"
        className="tileMain"
        disabled={disabled}
        onClick={open}
      >
        <span className="tileHead">
          <strong id={titleId}>{w.name}</strong>
          <StateBadge state={state} t={t} />
        </span>
        <span className="tileTrigger">
          <TriggerText w={w} t={t} />
          <span className={"pill " + (w.active ? "ok" : "muted")}>
            {w.active
              ? t("workflow_active", {
                  version: w.activeVersion ?? w.latestVersion,
                })
              : t("workflow_off")}
          </span>
        </span>
        <span className="tileFacts">
          <span className="fact">
            <span className="factLabel">{t("tile_last_run")}</span>
            <span className="factValue">
              <LastRun w={w} t={t} lang={lang} now={now} />
            </span>
          </span>
          <span className="fact">
            <span className="factLabel">{t("tile_next_run")}</span>
            <span className={"factValue" + (today ? " today" : "")}>
              {next || "—"}
            </span>
          </span>
          <span className="fact wide">
            <span className="factLabel">{t("tile_last_24h")}</span>
            <span className="factValue">
              <Runs24h w={w} t={t} />
            </span>
          </span>
        </span>
      </button>
      <span className="tileActions">
        <button
          type="button"
          className="runButton labelled"
          aria-label={t("view_logs")}
          aria-describedby={titleId}
          title={t("view_logs")}
          onClick={logs}
        >
          <FileText size={13} aria-hidden="true" />
          <span>{t("logs_short")}</span>
        </button>
        {canRun && (
          <RunButton
            w={w}
            t={t}
            disabled={disabled}
            start={start}
            labelled
            describedBy={titleId}
          />
        )}
      </span>
      {canDelete && (
        <button
          type="button"
          className="tileDelete"
          aria-label={t("delete_workflow")}
          aria-describedby={titleId}
          title={t("delete_workflow")}
          disabled={disabled}
          onClick={remove}
        >
          <Trash2 size={14} />
        </button>
      )}
    </article>
  );
}

export function WorkflowTable({
  items,
  t,
  lang,
  now,
  disabled,
  canDelete,
  canRun,
  open,
  remove,
  start,
  logs,
}: {
  items: WorkflowSummary[];
  t: TFunction;
  lang: string;
  now: Date;
  disabled: boolean;
  canDelete: boolean;
  canRun: boolean;
  open: (w: WorkflowSummary) => void;
  remove: (w: WorkflowSummary) => void;
  start: (w: WorkflowSummary) => void;
  logs: (w: WorkflowSummary) => void;
}) {
  return (
    <div className="workflowTableWrap">
      <table className="workflowTable">
        <thead>
          <tr>
            <th scope="col">{t("col_workflow")}</th>
            <th scope="col">{t("col_status")}</th>
            <th scope="col">{t("col_trigger")}</th>
            <th scope="col">{t("tile_last_run")}</th>
            <th scope="col">{t("tile_next_run")}</th>
            <th scope="col">{t("tile_last_24h")}</th>
            <th scope="col">
              <span className="srOnly">{t("col_actions")}</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {items.map((w) => {
            const state = tileState(w);
            const titleId = "workflow-row-" + w.id;
            return (
              <tr
                key={w.id}
                className={"workflowRowState " + state}
                data-state={state}
                data-testid="workflow-row"
              >
                <th scope="row">
                  <div className="rowName">
                    <button
                      type="button"
                      className="linkButton"
                      id={titleId}
                      disabled={disabled}
                      onClick={() => open(w)}
                    >
                      {w.name}
                    </button>
                    <span className={"pill " + (w.active ? "ok" : "muted")}>
                      {w.active
                        ? t("workflow_active", {
                            version: w.activeVersion ?? w.latestVersion,
                          })
                        : t("workflow_off")}
                    </span>
                  </div>
                </th>
                <td>
                  <StateBadge state={state} t={t} />
                </td>
                <td>
                  <TriggerText w={w} t={t} />
                </td>
                <td>
                  <LastRun w={w} t={t} lang={lang} now={now} />
                </td>
                <td className={runsToday(w, now) ? "today" : undefined}>
                  {nextLabel(w, t, lang, now) || "—"}
                </td>
                <td>
                  <Runs24h w={w} t={t} />
                </td>
                {
                  <td className="rowActions">
                    <button
                      type="button"
                      className="quiet"
                      aria-label={t("view_logs")}
                      aria-describedby={titleId}
                      title={t("view_logs")}
                      onClick={() => logs(w)}
                    >
                      <FileText size={14} />
                    </button>
                    {canRun && (
                      <RunButton
                        w={w}
                        t={t}
                        disabled={disabled}
                        start={() => start(w)}
                        describedBy={titleId}
                      />
                    )}
                    {canDelete && (
                      <button
                        type="button"
                        className="quiet"
                        aria-label={t("delete_workflow")}
                        aria-describedby={titleId}
                        title={t("delete_workflow")}
                        disabled={disabled}
                        onClick={() => remove(w)}
                      >
                        <Trash2 size={14} />
                      </button>
                    )}
                  </td>
                }
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
