import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, Trash2, UserRound } from "lucide-react";
import i18n from "./locale";
import { ApiError, request } from "./api/client";
import type { components } from "./api/schema";

type AccountData = components["schemas"]["Account"];
type Options = components["schemas"]["AuthOptions"];

/** What a Google link or an email change link returned with (/?account=…). */
export type AccountReturn = { notice?: string; error?: string };

/** Profile, sign-in methods, email address, password and account deletion. */
export function Account({
  lang,
  back,
  onDeleted,
  returned,
}: {
  lang: string;
  back: () => void;
  onDeleted: () => void;
  returned?: AccountReturn;
}) {
  const t = i18n.getFixedT(lang);
  const [account, setAccount] = useState<AccountData | null>(null);
  const [options, setOptions] = useState<Options | null>(null);
  const [name, setName] = useState("");
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [newEmail, setNewEmail] = useState("");
  const [emailPassword, setEmailPassword] = useState("");
  const [unlinkPassword, setUnlinkPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [deleting, setDeleting] = useState(false);
  const known = (key?: string) =>
    key && i18n.exists(key) ? key : key ? "failed" : "";
  const [error, setError] = useState(known(returned?.error));
  const [notice, setNotice] = useState(known(returned?.notice));
  const [busy, setBusy] = useState(false);

  async function load() {
    const data = await request<AccountData>("account");
    setAccount(data);
    setName(data.name);
  }
  useEffect(() => {
    load().catch(() => setError("failed"));
    request<Options>("auth/options")
      .then(setOptions)
      .catch(() => setOptions(null));
  }, []);
  async function run(job: () => Promise<void>, done?: string) {
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await job();
      if (done) setNotice(done);
    } catch (e) {
      const reason = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(reason) ? reason : "failed");
    } finally {
      setBusy(false);
    }
  }
  const submit = (job: () => Promise<void>, done: string) => (e: FormEvent) => {
    e.preventDefault();
    void run(job, done);
  };

  return (
    <>
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <div className="eyebrow">
        <UserRound size={15} />
        {t("account_settings")}
      </div>
      <h1>{account?.email ?? t("loading")}</h1>
      {notice && (
        <p className="notice" role="status">
          {t(notice)}
        </p>
      )}
      {error && <p role="alert">{t(error)}</p>}
      {account && (
        <div className="accountGrid">
          <form
            className="panel"
            onSubmit={submit(async () => {
              await request("account", "PUT", { name });
              await load();
            }, "profile_saved")}
          >
            <h2>{t("profile")}</h2>
            <label>
              {t("your_name")}
              <input
                required
                maxLength={80}
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <p className="hint">
              {t("sign_in_methods")}:{" "}
              {[
                account.hasPassword && t("method_password"),
                account.google && "Google",
              ]
                .filter(Boolean)
                .join(", ")}
            </p>
            <div className="actions">
              <button className="primary" disabled={busy}>
                {t("save")}
              </button>
            </div>
          </form>
          {(account.google || options?.google) && (
            <section className="panel" data-testid="google-link">
              <h2>Google</h2>
              {account.google ? (
                <>
                  <p className="hint">{t("google_linked_hint")}</p>
                  {account.hasPassword && (
                    <form
                      onSubmit={submit(async () => {
                        await request("account/google/unlink", "POST", {
                          password: unlinkPassword,
                        });
                        setUnlinkPassword("");
                        await load();
                      }, "google_unlinked")}
                    >
                      <label>
                        {t("current_password")}
                        <input
                          type="password"
                          required
                          autoComplete="current-password"
                          value={unlinkPassword}
                          onChange={(e) => setUnlinkPassword(e.target.value)}
                        />
                      </label>
                      <div className="actions">
                        <button className="secondary" disabled={busy}>
                          {t("unlink_google")}
                        </button>
                      </div>
                    </form>
                  )}
                </>
              ) : (
                <>
                  <p className="hint">
                    {t("link_google_hint", { email: account.email })}
                  </p>
                  <div className="actions">
                    <button
                      className="secondary"
                      disabled={busy}
                      onClick={() =>
                        void run(async () => {
                          const { url } = await request<{ url: string }>(
                            "account/google",
                            "POST",
                          );
                          window.location.assign(url);
                        })
                      }
                    >
                      {t("link_google")}
                    </button>
                  </div>
                </>
              )}
            </section>
          )}
          <section className="panel" data-testid="email-change">
            <h2>{t("email_address")}</h2>
            {!options?.passwordReset ? (
              <p className="hint">{t("email_change_unavailable")}</p>
            ) : !account.hasPassword ? (
              <p className="hint">{t("email_change_needs_password")}</p>
            ) : (
              <form
                onSubmit={submit(async () => {
                  await request("account/email", "POST", {
                    email: newEmail,
                    password: emailPassword,
                  });
                  setEmailPassword("");
                }, "check_new_email")}
              >
                <label>
                  {t("new_email")}
                  <input
                    type="email"
                    required
                    autoComplete="email"
                    value={newEmail}
                    onChange={(e) => setNewEmail(e.target.value)}
                  />
                </label>
                <label>
                  {t("current_password")}
                  <input
                    type="password"
                    required
                    autoComplete="current-password"
                    value={emailPassword}
                    onChange={(e) => setEmailPassword(e.target.value)}
                  />
                </label>
                <small className="hint">{t("email_change_hint")}</small>
                <div className="actions">
                  <button className="primary" disabled={busy}>
                    {t("change_email")}
                  </button>
                </div>
              </form>
            )}
          </section>
          <section className="panel">
            <h2>{t("password")}</h2>
            {account.hasPassword ? (
              <form
                onSubmit={submit(async () => {
                  await request("account/password", "POST", {
                    current,
                    password: next,
                  });
                  setCurrent("");
                  setNext("");
                }, "password_changed")}
              >
                <label>
                  {t("current_password")}
                  <input
                    type="password"
                    required
                    autoComplete="current-password"
                    value={current}
                    onChange={(e) => setCurrent(e.target.value)}
                  />
                </label>
                <label>
                  {t("new_password")}
                  <input
                    type="password"
                    required
                    minLength={12}
                    maxLength={256}
                    autoComplete="new-password"
                    value={next}
                    onChange={(e) => setNext(e.target.value)}
                  />
                </label>
                <small className="hint">{t("hint")}</small>
                <div className="actions">
                  <button className="primary" disabled={busy}>
                    {t("change_password")}
                  </button>
                </div>
              </form>
            ) : (
              <>
                <p className="hint">{t("no_password")}</p>
                <button
                  className="secondary"
                  disabled={busy}
                  onClick={() =>
                    void run(
                      () =>
                        request("auth/password-reset", "POST", {
                          email: account.email,
                        }),
                      "check_email_reset",
                    )
                  }
                >
                  {t("send_reset_link")}
                </button>
              </>
            )}
          </section>
          {account.termsVersion && account.privacyVersion && (
            <section className="panel" data-testid="accepted-policies">
              <h2>{t("accepted_policies")}</h2>
              <ul className="policyList">
                {(
                  [
                    ["terms", account.termsVersion, options?.termsUrl, options?.termsVersion],
                    ["privacy", account.privacyVersion, options?.privacyUrl, options?.privacyVersion],
                  ] as const
                ).map(([key, version, url, published]) => (
                  <li key={key}>
                    {/* The published page is linked only if it is the accepted version. */}
                    {url && published === version ? (
                      <a href={url} target="_blank" rel="noreferrer">
                        {t(key)}
                      </a>
                    ) : (
                      t(key)
                    )}{" "}
                    <span className="badge">({t("policy_version", { version })})</span>
                  </li>
                ))}
              </ul>
              {account.policiesAcceptedAt && (
                <p className="hint">
                  {t("policies_accepted_on", {
                    date: new Date(account.policiesAcceptedAt).toLocaleString(lang),
                  })}
                </p>
              )}
            </section>
          )}
          <section className="panel danger">
            <h2>{t("delete_account")}</h2>
            <p className="hint">{t("delete_account_hint")}</p>
            {account.sharedWorkspaces > 0 ? (
              <p role="alert">{t("shared_workspace")}</p>
            ) : !deleting ? (
              <button className="secondary destructive" onClick={() => setDeleting(true)}>
                <Trash2 size={15} />
                {t("delete_account")}
              </button>
            ) : (
              <form
                onSubmit={submit(async () => {
                  await request("account/delete", "POST", {
                    password: account.hasPassword ? confirm : "",
                    confirm: account.hasPassword ? "" : confirm,
                  });
                  onDeleted();
                }, "")}
              >
                <label>
                  {t(
                    account.hasPassword
                      ? "confirm_with_password"
                      : "confirm_with_email",
                  )}
                  <input
                    type={account.hasPassword ? "password" : "email"}
                    required
                    value={confirm}
                    onChange={(e) => setConfirm(e.target.value)}
                  />
                </label>
                <div className="actions">
                  <button
                    type="button"
                    className="secondary"
                    onClick={() => setDeleting(false)}
                  >
                    {t("cancel")}
                  </button>
                  <button className="primary destructive" disabled={busy}>
                    {t("delete_permanently")}
                  </button>
                </div>
              </form>
            )}
          </section>
        </div>
      )}
    </>
  );
}
