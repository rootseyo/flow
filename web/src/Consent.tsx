import { useEffect, useState, type FormEvent } from "react";
import { FileCheck2, LogOut, UserRound } from "lucide-react";
import i18n from "./locale";
import { ApiError, request } from "./api/client";
import type { components } from "./api/schema";

type Options = components["schemas"]["AuthOptions"];

/**
 * Asks a signed-in account to accept changed terms and privacy policy
 * (terms article 3(2), privacy policy section 11). The API refuses everything
 * else until it is accepted; the account can still sign out or delete itself.
 */
export function Consent({
  lang,
  onAccepted,
  onSignOut,
  onManageAccount,
}: {
  lang: string;
  onAccepted: () => Promise<void>;
  onSignOut: () => void;
  onManageAccount: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const [options, setOptions] = useState<Options | null>(null);
  const [accepted, setAccepted] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    request<Options>("auth/options")
      .then(setOptions)
      .catch(() => setError("failed"));
  }, []);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (!options) return;
    setBusy(true);
    setError("");
    try {
      await request("account/policies", "POST", {
        termsVersion: options.termsVersion ?? "",
        privacyVersion: options.privacyVersion ?? "",
      });
      await onAccepted();
    } catch (failure) {
      const reason = failure instanceof ApiError ? failure.message : "failed";
      // terms_required: the policies changed again while this screen was open.
      if (reason === "terms_required") {
        setError("policies_changed_again");
        setAccepted(false);
        request<Options>("auth/options")
          .then(setOptions)
          .catch(() => {});
      } else {
        setError(i18n.exists(reason) ? reason : "failed");
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="authLayout">
      <h1>{t("policies_update_title")}</h1>
      <p className="sub">{t("policies_update_sub")}</p>
      <form className="panel authPanel" onSubmit={(e) => void submit(e)}>
        {error && <p role="alert">{t(error)}</p>}
        <p>
          <a href={options?.termsUrl} target="_blank" rel="noreferrer">
            {t("terms")}
          </a>
          {options?.termsVersion && (
            <span className="hint">
              {" "}
              ({t("policy_version", { version: options.termsVersion })})
            </span>
          )}
          <br />
          <a href={options?.privacyUrl} target="_blank" rel="noreferrer">
            {t("privacy")}
          </a>
          {options?.privacyVersion && (
            <span className="hint">
              {" "}
              ({t("policy_version", { version: options.privacyVersion })})
            </span>
          )}
        </p>
        <label className="checkOption">
          <input
            type="checkbox"
            required
            checked={accepted}
            onChange={(e) => setAccepted(e.target.checked)}
          />
          <span>{t("policies_update_accept")}</span>
        </label>
        <button type="submit" disabled={!accepted || busy || !options}>
          <FileCheck2 size={15} />
          {t("policies_update_agree")}
        </button>
        <p className="hint">{t("policies_update_refuse")}</p>
        <div className="connectionActions">
          <button type="button" className="secondary" onClick={onManageAccount}>
            <UserRound size={15} />
            {t("account_settings")}
          </button>
          <button type="button" className="secondary" onClick={onSignOut}>
            <LogOut size={15} />
            {t("signout")}
          </button>
        </div>
      </form>
    </div>
  );
}
