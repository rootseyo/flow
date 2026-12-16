import type { TFunction } from "i18next";
import {
  AlertTriangle,
  Calendar,
  Clock,
  Hand,
  Radio,
  Trash2,
  Webhook,
} from "lucide-react";
import type { components } from "../api/schema";

export type WorkflowSummary = components["schemas"]["Workflow"];
export type TileState = "failed" | "succeeded" | "running" | "never";
export type Filter = "all" | "failed" | "today" | "active" | "inactive";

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

/** What happens next: the next scheduled run, or what the trigger waits for. */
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

function TriggerIcon({ kind }: { kind?: string }) {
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

export function WorkflowTile({
  w,
  t,
  lang,
  disabled,
  canDelete,
  open,
  remove,
  now = new Date(),
}: {
  w: WorkflowSummary;
  t: TFunction;
  lang: string;
  disabled: boolean;
  canDelete: boolean;
  open: () => void;
  remove: () => void;
  now?: Date;
}) {
  const state = tileState(w);
  const kind = startKind(w);
  const next = nextLabel(w, t, lang, now);
  const today = runsToday(w, now);
  const titleId = "workflow-tile-" + w.id;
  return (
    <article
      className={"workflowTile " + state}
      data-state={state}
      data-testid="workflow-tile"
    >
      <button
        type="button"
        className="tileMain"
        disabled={disabled}
        onClick={open}
      >
        <span className="tileHead">
          <strong id={titleId}>{w.name}</strong>
          <span className={"pill " + (w.active ? "ok" : "muted")}>
            {w.active
              ? t("workflow_active", {
                  version: w.activeVersion ?? w.latestVersion,
                })
              : t("workflow_off")}
          </span>
        </span>
        <span className="tileRow">
          <TriggerIcon kind={kind} />
          {kind === "manual"
            ? t("tile_manual_or_off")
            : t("trigger_kind_" + kind)}
          {w.schedule && (
            <span
              className="tileSchedule"
              title={w.schedule.cron + " · " + w.schedule.timeZone}
            >
              {describeCron(w.schedule.cron, t)}
            </span>
          )}
        </span>
        <span className="tileRow">
          <span className={"statusDot " + state} aria-hidden="true" />
          {w.lastExecution
            ? t("last_run", {
                status: t("status_" + w.lastExecution.status),
                time: relativeTime(
                  w.lastExecution.createdAt,
                  lang,
                  now.getTime(),
                ),
              })
            : t("never_run")}
        </span>
        {(w.runs24h ?? 0) > 0 && (
          <span className="tileRow hint">
            {t("tile_runs_24h", { count: w.runs24h })}
            {(w.failed24h ?? 0) > 0 && (
              <span className="tileFailures">
                <AlertTriangle size={12} aria-hidden="true" />
                {t("tile_failed_24h", { count: w.failed24h })}
              </span>
            )}
          </span>
        )}
        {next && (
          <span className={"tileRow tileNext" + (today ? " today" : "")}>
            <Clock size={13} aria-hidden="true" />
            {next}
          </span>
        )}
      </button>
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
