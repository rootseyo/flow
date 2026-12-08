import { useEffect, useState } from "react";
import { LogOut, UserPlus } from "lucide-react";
import i18n from "./locale";
import { ApiError, request, type Identity } from "./api/client";
import type { components } from "./api/schema";

type Info = components["schemas"]["InvitationInfo"];

/** The invitation link keeps its token here between sign-in and acceptance. */
export const invitationKey = "brightflow.invitation";

/**
 * Shows an invitation from a link. Signed out, it asks to sign in or sign up
 * with the invited address; signed in, it joins the workspace.
 */
export function Invitation({
  lang,
  token,
  identity,
  onDone,
  onSignOut,
}: {
  lang: string;
  token: string;
  identity: Identity | null;
  /** joined is true after the workspace was joined. */
  onDone: (joined: boolean) => void;
  onSignOut?: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const [info, setInfo] = useState<Info | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    request<Info>("invitations/lookup", "POST", { token })
      .then(setInfo)
      .catch((e) => {
        sessionStorage.removeItem(invitationKey);
        // An invited sign-up already joined when its address was verified.
        if (identity) onDone(false);
        else {
          const reason = e instanceof ApiError ? e.message : "failed";
          setError(i18n.exists(reason) ? reason : "failed");
        }
      });
  }, [token]);
  if (error)
    return (
      <p role="alert" className="panel">
        {t(error)}
      </p>
    );
  if (!info) return null;
  const text = t("invitation_body", {
    invitedBy: info.invitedBy || t("someone"),
    workspace: info.workspace,
    role: t("role_" + info.role, { defaultValue: info.role }),
  });
  if (!identity)
    return (
      <div className="panel notice" data-testid="invitation">
        <h2>{t("invitation_title")}</h2>
        <p>{text}</p>
        <p className="hint">
          {t("invitation_signin_hint", { email: info.email })}
        </p>
      </div>
    );
  const matches = identity.email === info.email;
  async function accept() {
    setBusy(true);
    try {
      await request("invitations/accept", "POST", { token });
      sessionStorage.removeItem(invitationKey);
      onDone(true);
    } catch (e) {
      const reason = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(reason) ? reason : "failed");
    } finally {
      setBusy(false);
    }
  }
  return (
    <div className="panel" data-testid="invitation">
      <h2>{t("invitation_title")}</h2>
      <p>{text}</p>
      {!matches && (
        <p role="alert">
          {t("invitation_wrong_account", {
            current: identity.email,
            email: info.email,
          })}
        </p>
      )}
      <div className="actions">
        {matches ? (
          <button className="primary" disabled={busy} onClick={accept}>
            <UserPlus size={15} />
            {t("join_workspace")}
          </button>
        ) : (
          <button className="primary" onClick={onSignOut}>
            <LogOut size={15} />
            {t("signout")}
          </button>
        )}
        <button
          className="secondary"
          onClick={() => {
            sessionStorage.removeItem(invitationKey);
            onDone(false);
          }}
        >
          {t("decline")}
        </button>
      </div>
    </div>
  );
}
