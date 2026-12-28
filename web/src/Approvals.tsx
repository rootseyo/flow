import { useCallback, useEffect, useRef, useState } from "react";
import { ArrowLeft, Check, RefreshCw, X } from "lucide-react";
import i18n from "./locale";
import { ApiError, request } from "./api/client";
import type { components } from "./api/schema";
import { useConfirm } from "./ConfirmDialog";
import { navigate } from "./route";
import { ReportExport } from "./ReportExport";

type List = components["schemas"]["ApprovalList"];
type Open = components["schemas"]["OpenApproval"];

const REFRESH = 15000;

/** Requests of approval steps, waiting and recently decided (ADR 0029). */
export function Approvals({
  lang,
  back,
  role = "",
}: {
  lang: string;
  back: () => void;
  role?: string;
}) {
  const t = i18n.getFixedT(lang);
  const [list, setList] = useState<List | null>(null);
  const [comments, setComments] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [confirm, confirmDialog] = useConfirm();
  const sequence = useRef(0);

  const load = useCallback(async () => {
    const turn = ++sequence.current;
    const next = await request<List>("approvals");
    // A slower, older answer must not bring back a decided request.
    if (turn === sequence.current) setList(next);
  }, []);
  const fail = (e: unknown) => {
    const code = e instanceof ApiError ? e.message : "failed";
    setError(i18n.exists(code) ? code : "failed");
  };
  useEffect(() => {
    load().catch(fail);
    const timer = window.setInterval(
      () => void load().catch(() => undefined),
      REFRESH,
    );
    return () => window.clearInterval(timer);
  }, [load]);

  async function decide(item: Open, decision: "approved" | "rejected") {
    const comment = (comments[item.id] ?? "").trim();
    setError("");
    setNotice("");
    if (decision === "rejected" && !comment) {
      setError("approval_comment_required");
      document.getElementById("comment-" + item.id)?.focus();
      return;
    }
    if (decision === "approved") {
      const ok = await confirm({
        title: t("approval_confirm_title", { title: item.title }),
        body: t("approval_confirm_body"),
        confirmLabel: t("approval_approve"),
      });
      if (!ok) return;
    }
    setBusy(item.id);
    try {
      await request(`approvals/${item.id}/decision`, "POST", {
        decision,
        comment,
      });
      setNotice("approval_done_" + decision);
    } catch (e) {
      fail(e);
    } finally {
      await load().catch(() => undefined);
      setBusy("");
    }
  }

  const when = (value: string) => new Date(value).toLocaleString(lang);
  const source = (item: Open) =>
    item.trigger.kind === "manual"
      ? t("approval_started_by", { name: item.requestedBy || t("deleted_account") })
      : t("approval_started_event", {
          source:
            [item.trigger.connector, item.trigger.resource]
              .filter(Boolean)
              .join(" · ") || t("trigger_removed"),
        });
  const mine = list?.open.filter((item) => item.canDecide) ?? [];
  const others = list?.open.filter((item) => !item.canDecide) ?? [];

  const card = (item: Open) => (
    <li key={item.id} className="approvalCard">
      <h3>{item.title}</h3>
      <p className="hint">
        <button
          className="link"
          onClick={() => navigate({ page: "executions", id: item.executionId })}
        >
          {item.workflowName}
        </button>{" "}
        · {source(item)}
      </p>
      {item.message && <p className="approvalMessage">{item.message}</p>}
      <p className="hint">
        {t("approval_deadline", { time: when(item.expiresAt) })}
      </p>
      {item.canDecide && (
        <>
          <label htmlFor={"comment-" + item.id}>{t("approval_comment")}</label>
          <textarea
            id={"comment-" + item.id}
            rows={2}
            maxLength={2000}
            disabled={busy !== ""}
            value={comments[item.id] ?? ""}
            onChange={(e) =>
              setComments((all) => ({ ...all, [item.id]: e.target.value }))
            }
          />
          <div className="approvalActions">
            <button
              className="primary"
              disabled={busy !== ""}
              onClick={() => void decide(item, "approved")}
            >
              <Check size={16} />
              {t("approval_approve")}
            </button>
            <button
              className="secondary"
              disabled={busy !== ""}
              onClick={() => void decide(item, "rejected")}
            >
              <X size={16} />
              {t("approval_reject")}
            </button>
          </div>
        </>
      )}
    </li>
  );

  return (
    <>
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <h1>{t("approvals")}</h1>
      <p className="sub">{t("approvals_sub")}</p>
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
      {notice && (
        <p role="status" className="notice">
          {t(notice)}
        </p>
      )}
      <section className="panel approvalPanel">
        <div className="connectionHeader">
          <h2>{t("approvals_mine", { count: mine.length })}</h2>
          <button
            className="secondary"
            onClick={() => void load().catch(fail)}
          >
            <RefreshCw size={14} />
            {t("refresh")}
          </button>
        </div>
        {list && mine.length === 0 && (
          <p className="hint">{t("approvals_none")}</p>
        )}
        <ul className="approvalList">{mine.map(card)}</ul>
      </section>
      {others.length > 0 && (
        <section className="panel approvalPanel">
          <h2>{t("approvals_others")}</h2>
          <ul className="approvalList">{others.map(card)}</ul>
        </section>
      )}
      {list && list.recent.length > 0 && (
        <section className="panel approvalPanel">
          <h2>{t("approvals_recent")}</h2>
          <ul className="approvalList">
            {list.recent.map((item) => (
              <li key={item.id} className="approvalCard">
                <h3>
                  {item.title}{" "}
                  <span
                    className={
                      "pill " + (item.decision === "approved" ? "ok" : "bad")
                    }
                  >
                    {t("branch_" + item.decision)}
                  </span>
                </h3>
                <p className="hint">
                  {item.workflowName} ·{" "}
                  {item.decidedBy || t("deleted_account")} ·{" "}
                  {when(item.decidedAt)}
                </p>
                {item.comment && (
                  <p className="approvalMessage">{item.comment}</p>
                )}
              </li>
            ))}
          </ul>
        </section>
      )}
      {role === "Administrator" && <ReportExport lang={lang} />}
      {confirmDialog}
    </>
  );
}
