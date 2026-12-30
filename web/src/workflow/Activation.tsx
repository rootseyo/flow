import { useEffect, useState } from "react";
import { Copy, Power, PowerOff, RefreshCw, Search } from "lucide-react";
import type { TFunction } from "i18next";
import type { components } from "../api/schema";
import { ApiError, request } from "../api/client";
import i18n from "../locale";
import { useConfirm } from "../ConfirmDialog";

type Activation =
  components["responses"]["Activation"]["content"]["application/json"];
type Preview = {
  approximateCount?: number;
  sample?: { key: string; summary: string; status: string; updated: string }[];
};

export function errorCode(e: unknown) {
  const code = e instanceof ApiError ? e.message : "failed";
  return i18n.exists(code) ? code : "failed";
}

/** Shows whether the workflow listens to events and lets runners activate a published version. */
export function ActivationPanel({
  workflowId,
  version,
  latest,
  canActivate,
  t,
  lang,
}: {
  workflowId: string;
  version: number;
  latest: number;
  canActivate: boolean;
  t: TFunction;
  lang: string;
}) {
  const path = `workflows/${workflowId}/activation`;
  const [activation, setActivation] = useState<Activation | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [detail, setDetail] = useState("");
  const [confirm, setConfirm] = useState(false);
  const [disabled, setDisabled] = useState(false);
  // A webhook URL is shown only in the response that created it (ADR 0026).
  const [hookURL, setHookURL] = useState("");
  const [copied, setCopied] = useState(false);
  const [confirmRotate, confirmDialog] = useConfirm();

  function show(next: Activation) {
    setActivation(next);
    if (next.webhookPath) {
      setHookURL(window.location.origin + next.webhookPath);
      setCopied(false);
    }
  }
  async function act(job: () => Promise<void>) {
    setBusy(true);
    setError("");
    setDetail("");
    try {
      await job();
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      if (code === "confirmation_required") {
        setConfirm(true);
      } else if (code === "workflow_not_active") {
        setActivation(null);
      } else if (code === "polling_disabled" || code === "workflows_disabled") {
        setDisabled(true);
      } else {
        setError(errorCode(e));
        setDetail(e instanceof ApiError ? e.detail : "");
      }
    } finally {
      setBusy(false);
      setLoaded(true);
    }
  }
  useEffect(() => {
    // An inactive workflow answers 204 without a body.
    void act(async () =>
      setActivation((await request<Activation | undefined>(path)) ?? null),
    );
  }, [path]);

  const activate = (confirmHistorical: boolean) =>
    act(async () => {
      show(
        await request<Activation>(path, "PUT", { version, confirmHistorical }),
      );
      setConfirm(false);
    });

  if (disabled) return null;
  return (
    <section className="panel activation" aria-live="polite">
      <div className="connectionHeader">
        <div>
          <h2>{t("event_trigger")}</h2>
          <p className="hint" data-testid="activation-state">
            {!loaded
              ? t("working")
              : activation?.kind === "webhook"
                ? t("active_webhook", {
                    version: activation.version,
                    hint: activation.webhookHint,
                    last: activation.lastReceivedAt
                      ? new Date(activation.lastReceivedAt).toLocaleString(lang)
                      : t("webhook_never"),
                  })
                : activation?.kind === "schedule"
                  ? t("active_schedule", {
                      version: activation.version,
                      cron: activation.cron,
                      zone: activation.timeZone,
                      next: activation.nextRunAt
                        ? new Date(activation.nextRunAt).toLocaleString(lang)
                        : "—",
                    })
                  : activation
                    ? t("active_summary", {
                        version: activation.version,
                        interval: activation.interval,
                        since: new Date(activation.startsAt).toLocaleString(
                          lang,
                        ),
                      })
                    : t("not_active")}
          </p>
          {activation?.kind === "polling" && (
            <p className="hint">
              <code>{activation.jql}</code> ·{" "}
              {(activation.events ?? []).join(", ")}
              {(activation.fields ?? []).length > 0 &&
                ` · ${t("fields_label")}: ${activation.fields!.join(", ")}`}
            </p>
          )}
          {activation && activation.version !== latest && (
            <p className="hint">{t("activation_outdated", { latest })}</p>
          )}
        </div>
        {canActivate && (
          <div className="toolbar">
            <button
              className="primary"
              disabled={busy || activation?.version === version}
              onClick={() => void activate(false)}
            >
              <Power size={15} />
              {t("activate_version", { version })}
            </button>
            {activation?.kind === "webhook" && (
              <button
                className="secondary"
                disabled={busy}
                onClick={async () => {
                  const ok = await confirmRotate({
                    title: t("webhook_rotate"),
                    body: t("webhook_rotate_confirm"),
                    confirmLabel: t("webhook_rotate"),
                    destructive: true,
                  });
                  if (!ok) return;
                  void act(async () =>
                    show(
                      await request<Activation>(
                        path + "/webhook-token",
                        "POST",
                      ),
                    ),
                  );
                }}
              >
                <RefreshCw size={15} />
                {t("webhook_rotate")}
              </button>
            )}
            {activation && (
              <button
                className="secondary"
                disabled={busy}
                onClick={() =>
                  void act(async () => {
                    await request(path, "DELETE");
                    setActivation(null);
                    setHookURL("");
                  })
                }
              >
                <PowerOff size={15} />
                {t("deactivate")}
              </button>
            )}
          </div>
        )}
      </div>
      {hookURL && activation?.kind === "webhook" && (
        <div className="notice" data-testid="webhook-url">
          <p>{t("webhook_url_once")}</p>
          <div className="copyRow">
            <code>{hookURL}</code>
            <button
              className="secondary"
              type="button"
              onClick={() =>
                void navigator.clipboard
                  ?.writeText(hookURL)
                  .then(() => setCopied(true))
              }
            >
              <Copy size={14} />
              {t(copied ? "copied" : "copy_link")}
            </button>
          </div>
          <p className="hint">{t("webhook_usage")}</p>
        </div>
      )}
      {confirmDialog}
      {confirm && (
        <div className="notice warning" role="alert">
          <p>{t("historical_confirm")}</p>
          <button
            className="secondary"
            disabled={busy}
            onClick={() => void activate(true)}
          >
            {t("confirm_historical")}
          </button>
        </div>
      )}
      {error && (
        <div role="alert" className="error">
          <p>{t(error)}</p>
          {detail && <code className="detail">{detail}</code>}
        </div>
      )}
    </section>
  );
}

/** Test JQL: preview the trigger's scope without running the workflow. */
export function TestTrigger({
  config,
  t,
  disabled,
}: {
  config: Record<string, unknown>;
  t: TFunction;
  disabled: boolean;
}) {
  const [preview, setPreview] = useState<Preview | null>(null);
  const [error, setError] = useState("");
  const [detail, setDetail] = useState("");
  const [busy, setBusy] = useState(false);
  async function test() {
    setBusy(true);
    setError("");
    setDetail("");
    setPreview(null);
    try {
      setPreview(
        await request<Preview>("trigger-preview", "POST", {
          connectionId: config.connectionId ?? "",
          jql: config.jql ?? "",
        }),
      );
    } catch (e) {
      setError(errorCode(e));
      setDetail(e instanceof ApiError ? e.detail : "");
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="testTrigger">
      <button
        className="secondary"
        type="button"
        disabled={disabled || busy || !config.connectionId || !config.jql}
        onClick={() => void test()}
      >
        <Search size={14} />
        {t("test_jql")}
      </button>
      {error && (
        <div className="error" role="alert">
          <p>{t(error)}</p>
          {detail && <code className="detail">{detail}</code>}
          {!detail && error === "jira_request_rejected" && (
            <small className="hint">{t("jql_syntax_hint")}</small>
          )}
        </div>
      )}
      {preview && (
        <div className="preview" role="status">
          <p>{t("jql_matches", { count: preview.approximateCount ?? 0 })}</p>
          <ul>
            {preview.sample?.map((issue) => (
              <li key={issue.key}>
                <strong>{issue.key}</strong> {issue.summary}{" "}
                <span className="hint">{issue.status}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}
