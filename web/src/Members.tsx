import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, Copy, UserPlus, Users } from "lucide-react";
import i18n from "./locale";
import { ApiError, request, type Identity } from "./api/client";
import type { components } from "./api/schema";
import { useConfirm } from "./ConfirmDialog";
import { FailureAlerts } from "./FailureAlerts";
import { WorkspacePolicies } from "./WorkspacePolicies";
import { AuditLogs } from "./AuditLogs";

type Member = components["schemas"]["Member"];
type Invitation = components["schemas"]["Invitation"];
const roles = ["Administrator", "Operator", "Editor", "Viewer"] as const;

/** Workspace members, roles and invitations. */
export function Members({
  lang,
  identity,
  back,
  onChanged,
}: {
  lang: string;
  identity: Identity;
  back: () => void;
  /** Called after the caller's own membership changed (left the workspace). */
  onChanged: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const admin = identity.role === "Administrator";
  const [members, setMembers] = useState<Member[]>([]);
  const [invitations, setInvitations] = useState<Invitation[]>([]);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<(typeof roles)[number]>("Editor");
  const [created, setCreated] = useState<Invitation | null>(null);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirm, confirmDialog] = useConfirm();

  async function load() {
    const list = await request<{ items: Member[] }>("members");
    setMembers(list.items);
    if (admin) {
      const open = await request<{ items: Invitation[] }>("invitations");
      setInvitations(open.items);
    }
  }
  useEffect(() => {
    load().catch(() => setError("failed"));
  }, []);
  async function run(job: () => Promise<void>) {
    setBusy(true);
    setError("");
    try {
      await job();
      await load();
    } catch (e) {
      const reason = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(reason) ? reason : "failed");
    } finally {
      setBusy(false);
    }
  }
  function invite(e: FormEvent) {
    e.preventDefault();
    void run(async () => {
      const invitation = await request<Invitation>("invitations", "POST", {
        email,
        role,
      });
      setCreated(invitation);
      setCopied(false);
      setEmail("");
    });
  }
  const self = (m: Member) => m.email === identity.email;
  async function remove(m: Member) {
    const message = self(m)
      ? t("confirm_leave", { workspace: identity.workspace })
      : t("confirm_remove", { name: m.name || m.email });
    const ok = await confirm({
      title: t(self(m) ? "confirm_leave_title" : "confirm_remove_title"),
      body: message,
      confirmLabel: t(self(m) ? "leave_workspace" : "remove_member"),
      destructive: true,
    });
    if (!ok) return;
    void run(async () => {
      await request("members/" + m.id, "DELETE");
      if (self(m)) onChanged();
    });
  }

  return (
    <>
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <div className="eyebrow">
        <Users size={15} />
        {t("members")}
      </div>
      <h1>{identity.workspace}</h1>
      <p className="sub">{t("members_sub")}</p>
      {error && <p role="alert">{t(error)}</p>}
      <div className="memberStack">
        <section className="panel">
          <h2>{t("members")}</h2>
          <div className="tableWrap">
            <table data-testid="members">
              <thead>
                <tr>
                  <th>{t("member_name")}</th>
                  <th>{t("email")}</th>
                  <th>{t("member_role")}</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {members.map((m) => (
                  <tr key={m.id}>
                    <td>
                      {m.name || "—"}
                      {self(m) && <span className="hint"> ({t("you")})</span>}
                    </td>
                    <td>{m.email}</td>
                    <td>
                      {admin ? (
                        <select
                          aria-label={t("role_of", { name: m.name || m.email })}
                          value={m.role}
                          disabled={busy}
                          onChange={(e) =>
                            void run(() =>
                              request("members/" + m.id, "PUT", {
                                role: e.target.value,
                              }),
                            )
                          }
                        >
                          {roles.map((r) => (
                            <option key={r} value={r}>
                              {t("role_" + r, { defaultValue: r })}
                            </option>
                          ))}
                        </select>
                      ) : (
                        t("role_" + m.role, { defaultValue: m.role })
                      )}
                    </td>
                    <td>
                      {(admin || self(m)) && (
                        <button
                          className="secondary"
                          disabled={busy}
                          onClick={() => void remove(m)}
                        >
                          {t(self(m) ? "leave_workspace" : "remove_member")}
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
        {admin && (
          <>
            <form className="panel" onSubmit={invite}>
              <h2>{t("invite_member")}</h2>
              <p className="hint">{t("invite_hint")}</p>
              <div className="inviteFields">
                <label>
                  {t("email")}
                  <input
                    type="email"
                    required
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                  />
                </label>
                <label>
                  {t("member_role")}
                  <select
                    value={role}
                    aria-describedby="role-help"
                    onChange={(e) =>
                      setRole(e.target.value as (typeof roles)[number])
                    }
                  >
                    {roles.map((r) => (
                      <option key={r} value={r}>
                        {t("role_" + r, { defaultValue: r })}
                      </option>
                    ))}
                  </select>
                  <small className="hint" id="role-help">
                    {t("role_help_" + role, { defaultValue: "" })}
                  </small>
                </label>
              </div>
              <div className="actions">
                <button className="primary" disabled={busy}>
                  <UserPlus size={15} />
                  {t("invite")}
                </button>
              </div>
              {created?.link && (
                <div
                  className="notice inviteLink"
                  role="status"
                  data-testid="invite-link"
                >
                  <p>
                    {t(
                      created.emailed
                        ? "invitation_emailed"
                        : "invitation_copy",
                      {
                        email: created.email,
                      },
                    )}
                  </p>
                  <code>{created.link}</code>{" "}
                  <button
                    type="button"
                    className="secondary"
                    onClick={() => {
                      void navigator.clipboard
                        ?.writeText(created.link!)
                        .then(() => setCopied(true));
                    }}
                  >
                    <Copy size={14} />
                    {t(copied ? "copied" : "copy_link")}
                  </button>
                </div>
              )}
            </form>
            <section className="panel">
              <h2>{t("open_invitations")}</h2>
              {invitations.length === 0 ? (
                <p className="hint">{t("no_invitations")}</p>
              ) : (
                <div className="tableWrap">
                  <table data-testid="invitations">
                    <thead>
                      <tr>
                        <th>{t("email")}</th>
                        <th>{t("member_role")}</th>
                        <th>{t("expires")}</th>
                        <th />
                      </tr>
                    </thead>
                    <tbody>
                      {invitations.map((i) => (
                        <tr key={i.id}>
                          <td>{i.email}</td>
                          <td>
                            {t("role_" + i.role, { defaultValue: i.role })}
                          </td>
                          <td>
                            {new Date(i.expiresAt).toLocaleDateString(lang)}
                          </td>
                          <td>
                            <button
                              className="secondary"
                              disabled={busy}
                              onClick={() =>
                                void run(() =>
                                  request("invitations/" + i.id, "DELETE"),
                                )
                              }
                            >
                              {t("revoke")}
                            </button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
            <WorkspacePolicies lang={lang} />
            <FailureAlerts lang={lang} />
            <AuditLogs lang={lang} />
          </>
        )}
      </div>
      {confirmDialog}
    </>
  );
}
