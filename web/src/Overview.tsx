import { useEffect, useState } from "react";
import {
  Circle,
  CircleCheck,
  GitBranch,
  LayoutGrid,
  LogOut,
  Plug,
  Radio,
} from "lucide-react";
import { request, type Identity } from "./api/client";
import type { components } from "./api/schema";
import i18n from "./locale";
import { navigate } from "./route";

type WorkspaceUsage = components["schemas"]["WorkspaceUsage"];
type ExecutionSummary = components["schemas"]["ExecutionSummary"];
type StepState = "loading" | "done" | "todo" | "error";

interface Step {
  key: string;
  state: StepState;
  title: string;
  help: string;
  actionLabel?: string;
  onAction?: () => void;
  note?: string;
}

function readHidden(workspaceId: string): boolean {
  try {
    return localStorage.getItem("onboarding_hidden:" + workspaceId) === "1";
  } catch {
    return false;
  }
}

function writeHidden(workspaceId: string, hidden: boolean): void {
  try {
    const key = "onboarding_hidden:" + workspaceId;
    if (hidden) localStorage.setItem(key, "1");
    else localStorage.removeItem(key);
  } catch {
    // Ignore storage errors in restricted environments.
  }
}

export function Overview({
  lang,
  identity,
  notice,
  error,
  onSignOut,
}: {
  lang: string;
  identity: Identity;
  notice: string;
  error: string;
  onSignOut: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const admin = identity.role === "Administrator";
  const canCreate = admin || identity.role === "Editor";
  const [hidden, setHidden] = useState(() => readHidden(identity.workspaceId));

  const [usageState, setUsageState] = useState<
    | { status: "loading" }
    | { status: "error" }
    | { status: "ok"; data: WorkspaceUsage }
  >({ status: "loading" });
  const [workflowsState, setWorkflowsState] = useState<StepState>("loading");
  const [executionsState, setExecutionsState] = useState<StepState>("loading");
  const [membersState, setMembersState] = useState<StepState>(
    admin ? "loading" : "todo",
  );
  const [failures, setFailures] = useState<ExecutionSummary[] | null>(null);

  useEffect(() => {
    setHidden(readHidden(identity.workspaceId));
    setUsageState({ status: "loading" });
    setWorkflowsState("loading");
    setExecutionsState("loading");
    setMembersState(admin ? "loading" : "todo");

    let cancelled = false;
    void Promise.allSettled([
      request<WorkspaceUsage>("workspace/usage"),
      request<{ items: unknown[] }>("workflows"),
      request<{ items: unknown[] }>("executions"),
      admin ? request<{ items: unknown[] }>("members") : Promise.resolve(null),
      request<{ items: ExecutionSummary[] }>("executions?status=failed"),
    ]).then(([usageRes, wfRes, exRes, memRes, failRes]) => {
      if (cancelled) return;
      if (usageRes.status === "fulfilled") {
        setUsageState({ status: "ok", data: usageRes.value });
      } else {
        setUsageState({ status: "error" });
      }
      setWorkflowsState(
        wfRes.status === "fulfilled"
          ? wfRes.value.items.length > 0
            ? "done"
            : "todo"
          : "error",
      );
      setExecutionsState(
        exRes.status === "fulfilled"
          ? exRes.value.items.length > 0
            ? "done"
            : "todo"
          : "error",
      );
      if (admin) {
        setMembersState(
          memRes.status === "fulfilled" && memRes.value
            ? memRes.value.items.length >= 2
              ? "done"
              : "todo"
            : "error",
        );
      }
      if (failRes.status === "fulfilled") {
        const cutoff = Date.now() - 7 * 86400 * 1000;
        setFailures(
          failRes.value.items
            .filter((item) => Date.parse(item.createdAt) >= cutoff)
            .slice(0, 5),
        );
      } else {
        setFailures([]);
      }
    });
    return () => {
      cancelled = true;
    };
  }, [identity.workspaceId, admin]);

  const connectState: StepState =
    usageState.status === "ok"
      ? usageState.data.connections > 0
        ? "done"
        : "todo"
      : usageState.status;
  const activeState: StepState =
    usageState.status === "ok"
      ? usageState.data.activeWorkflows > 0
        ? "done"
        : "todo"
      : usageState.status;

  const requiredSteps: Step[] = [
    {
      key: "connect",
      state: connectState,
      title: t("onboarding_connect"),
      help: t("onboarding_connect_help"),
      actionLabel:
        connectState === "todo" && admin ? t("onboarding_connect") : undefined,
      onAction:
        connectState === "todo" && admin
          ? () => navigate({ page: "connections" })
          : undefined,
      note:
        connectState === "todo" && !admin
          ? t("onboarding_connect_ask")
          : undefined,
    },
    {
      key: "create",
      state: workflowsState,
      title: t("onboarding_create"),
      help: t("onboarding_create_help"),
      actionLabel:
        workflowsState === "todo" && canCreate
          ? t("onboarding_create")
          : undefined,
      onAction:
        workflowsState === "todo" && canCreate
          ? () => navigate({ page: "workflows" })
          : undefined,
    },
    {
      key: "activate",
      state: activeState,
      title: t("onboarding_activate"),
      help: t("onboarding_activate_help"),
      actionLabel:
        activeState === "todo" ? t("onboarding_activate_action") : undefined,
      onAction:
        activeState === "todo"
          ? () => navigate({ page: "workflows" })
          : undefined,
    },
    {
      key: "run",
      state: executionsState,
      title: t("onboarding_run"),
      help: t("onboarding_run_help"),
      actionLabel:
        executionsState === "todo" ? t("onboarding_run_action") : undefined,
      onAction:
        executionsState === "todo"
          ? () => navigate({ page: "executions" })
          : undefined,
    },
  ];

  const allSteps: Step[] = admin
    ? [
        ...requiredSteps,
        {
          key: "invite",
          state: membersState,
          title: t("onboarding_invite"),
          help: t("onboarding_invite_help"),
          actionLabel:
            membersState === "todo" ? t("onboarding_invite_action") : undefined,
          onAction:
            membersState === "todo"
              ? () => navigate({ page: "members" })
              : undefined,
        },
      ]
    : requiredSteps;

  const doneCount = requiredSteps.filter((s) => s.state === "done").length;
  const totalCount = requiredSteps.length;
  const complete = doneCount === totalCount;

  function toggleHidden(next: boolean) {
    setHidden(next);
    writeHidden(identity.workspaceId, next);
  }

  return (
    <>
      <div className="eyebrow">
        <LayoutGrid size={15} />
        {t("overview")}
      </div>
      <h1>{identity.workspace}</h1>

      {!hidden && (
        <section className="panel checklistPanel">
          <div className="checklistHeader">
            <div>
              <h2>{t("onboarding_title")}</h2>
              <p className="hint">
                {t("onboarding_progress", { done: doneCount, total: totalCount })}
              </p>
            </div>
            {complete && (
              <button
                type="button"
                className="secondary"
                onClick={() => toggleHidden(true)}
              >
                {t("onboarding_hide")}
              </button>
            )}
          </div>
          <progress
            className="checklistProgress"
            max={totalCount}
            value={doneCount}
            aria-label={t("onboarding_progress", {
              done: doneCount,
              total: totalCount,
            })}
          />
          {complete ? (
            <p className="notice">{t("onboarding_complete")}</p>
          ) : (
            <ol className="checklist">
              {allSteps.map((step) => {
                const stateLabel =
                  step.state === "done"
                    ? t("step_state_done")
                    : step.state === "error"
                      ? t("onboarding_unknown")
                      : t("step_state_todo");
                return (
                  <li
                    key={step.key}
                    className={"checklistItem " + step.state}
                    aria-label={`${step.title}: ${stateLabel}`}
                  >
                    <span className="checklistIcon" aria-hidden="true">
                      {step.state === "loading" ? (
                        "…"
                      ) : step.state === "done" ? (
                        <CircleCheck size={18} />
                      ) : (
                        <Circle size={18} />
                      )}
                    </span>
                    <div className="checklistText">
                      <strong>{step.title}</strong>
                      <p className="hint">{step.help}</p>
                      {step.note && <p className="hint">{step.note}</p>}
                      {step.state === "error" && (
                        <p className="hint">{t("onboarding_unknown")}</p>
                      )}
                    </div>
                    {step.actionLabel && step.onAction && (
                      <button
                        type="button"
                        className="secondary"
                        onClick={step.onAction}
                      >
                        {step.actionLabel}
                      </button>
                    )}
                  </li>
                );
              })}
            </ol>
          )}
        </section>
      )}

      <section className="panel checklistPanel">
        <div className="checklistHeader">
          <h2>{t("recent_failures")}</h2>
          <button
            type="button"
            className="link"
            onClick={() =>
              navigate({ page: "executions" }, { search: "?status=failed" })
            }
          >
            {t("see_all")}
          </button>
        </div>
        {failures === null ? (
          <p className="hint">{t("loading")}</p>
        ) : failures.length === 0 ? (
          <p className="hint">{t("recent_failures_empty")}</p>
        ) : (
          <div className="failureList">
            {failures.map((item) => (
              <button
                key={item.id}
                type="button"
                className="connectionRow"
                onClick={() => navigate({ page: "executions", id: item.id })}
              >
                <strong>{item.workflowName}</strong>
                <span>
                  {item.failedNode
                    ? t("failed_step", { node: item.failedNode })
                    : t("status_failed")}
                  {item.errorCode
                    ? " · " + t(item.errorCode, { defaultValue: item.errorCode })
                    : ""}
                  {" · "}
                  {new Date(item.createdAt).toLocaleString(lang)}
                </span>
              </button>
            ))}
          </div>
        )}
      </section>

      <div className="panel">
        <h2>{t("details")}</h2>
        <dl>
          {[
            ["account", identity.email],
            [
              "role",
              t("role_" + identity.role, { defaultValue: identity.role }),
            ],
            ["timezone", identity.timezone],
          ].map(([key, value]) => (
            <div key={key}>
              <dt>{t(key)}</dt>
              <dd>{value}</dd>
            </div>
          ))}
        </dl>
        {notice && (
          <p className="notice" role="status">
            {t(notice)}
          </p>
        )}
        {error && <p role="alert">{t(error)}</p>}
        <div className="connectionActions">
          <button
            className="secondary"
            onClick={() => navigate({ page: "workflows" })}
          >
            <GitBranch size={15} />
            {t("workflows")}
          </button>
          <button
            className="secondary"
            onClick={() => navigate({ page: "events" })}
          >
            <Radio size={15} />
            {t("event_sources")}
          </button>
          {admin && (
            <button
              className="secondary"
              onClick={() => navigate({ page: "connections" })}
            >
              <Plug size={15} />
              {t("connections")}
            </button>
          )}
          <button className="secondary" onClick={onSignOut}>
            <LogOut size={15} />
            {t("signout")}
          </button>
        </div>
      </div>

      {hidden && (
        <p className="hint">
          <button
            type="button"
            className="link"
            onClick={() => toggleHidden(false)}
          >
            {t("onboarding_show")}
          </button>
        </p>
      )}
    </>
  );
}
