import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, Trash2, UserRound } from "lucide-react";
import i18n from "./locale";
import { ApiError, request } from "./api/client";
import type { components } from "./api/schema";

type AccountData = components["schemas"]["Account"];

/** Profile, password and account deletion. */
export function Account({
  lang,
  back,
  onDeleted,
}: {
  lang: string;
  back: () => void;
  onDeleted: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const [account, setAccount] = useState<AccountData | null>(null);
  const [name, setName] = useState("");
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [confirm, setConfirm] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);

  async function load() {
    const data = await request<AccountData>("account");
    setAccount(data);
    setName(data.name);
  }
  useEffect(() => {
    load().catch(() => setError("failed"));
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
          <section className="panel danger">
            <h2>{t("delete_account")}</h2>
            <p className="hint">{t("delete_account_hint")}</p>
            {account.sharedWorkspaces > 0 ? (
              <p role="alert">{t("shared_workspace")}</p>
            ) : !deleting ? (
              <button className="secondary" onClick={() => setDeleting(true)}>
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
