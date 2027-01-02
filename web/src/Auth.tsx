import { useEffect, useState, type FormEvent } from "react";
import { ArrowRight, Eye, EyeOff, LoaderCircle } from "lucide-react";
import i18n from "./locale";
import { ApiError, request } from "./api/client";
import type { components } from "./api/schema";

type Options = components["schemas"]["AuthOptions"];
type Mode = "signin" | "signup" | "forgot" | "reset" | "sent" | "code";

type Shape = Pick<Options, "signup" | "google" | "passwordReset">;
const SHAPE_KEY = "brightflow.auth.options";

/**
 * Which optional controls this server showed last time. Until the options
 * arrive their space is kept free, so the form does not jump. A first visit
 * assumes the hosted service, which shows all of them.
 */
function expectedShape(): Shape {
  try {
    const saved: unknown = JSON.parse(localStorage.getItem(SHAPE_KEY) ?? "");
    if (saved && typeof saved === "object") {
      const shape = saved as Partial<Shape>;
      return {
        signup: shape.signup === true,
        google: shape.google === true,
        passwordReset: shape.passwordReset === true,
      };
    }
  } catch {
    // Nothing remembered, or storage is not available.
  }
  return { signup: true, google: true, passwordReset: true };
}

function rememberShape({ signup, google, passwordReset }: Options) {
  try {
    localStorage.setItem(
      SHAPE_KEY,
      JSON.stringify({ signup, google, passwordReset }),
    );
  } catch {
    // Private browsing: the next visit uses the default.
  }
}

function code(e: unknown) {
  const reason = e instanceof ApiError ? e.message : "failed";
  return i18n.exists(reason) ? reason : "failed";
}

/** Sign-in, sign-up, password reset and email verification messages. */
export function Auth({
  lang,
  noticeKey,
  onSignedIn,
}: {
  lang: string;
  noticeKey?: string;
  onSignedIn: () => Promise<void>;
}) {
  const t = i18n.getFixedT(lang);
  const [options, setOptions] = useState<Options | null>(null);
  const [mode, setMode] = useState<Mode>("signin");
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [visible, setVisible] = useState(false);
  const [accepted, setAccepted] = useState(false);
  const [resetToken, setResetToken] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState(noticeKey ?? "");
  const [unverified, setUnverified] = useState(false);
  const [busy, setBusy] = useState(false);
  // The second sign-in step: the challenge from the server and the code the
  // user received by email.
  const [challenge, setChallenge] = useState("");
  const [loginCode, setLoginCode] = useState("");

  const [optionsError, setOptionsError] = useState(false);
  const [expected] = useState(expectedShape);
  const shape: Shape | null = options ?? (optionsError ? null : expected);
  // Space only: not visible, not focusable and not announced.
  const reserved = options ? undefined : ({ visibility: "hidden" } as const);

  useEffect(() => {
    if (noticeKey) setNotice(noticeKey);
  }, [noticeKey]);

  function loadOptions() {
    setOptionsError(false);
    setError("");
    request<Options>("auth/options")
      .then((loaded) => {
        rememberShape(loaded);
        setOptions(loaded);
      })
      .catch(() => {
        setOptionsError(true);
        setError("failed");
      });
  }

  useEffect(() => {
    // Links from emails and the Google callback carry one-time parameters;
    // read them once and clear the address bar.
    const params = new URLSearchParams(window.location.search);
    const reset = params.get("reset");
    if (reset) {
      setResetToken(reset);
      setMode("reset");
    }
    if (params.get("verified")) setNotice("email_verified");
    const failure = params.get("auth_error");
    if (failure) {
      setError(i18n.exists(failure) ? failure : "auth_failed");
      if (failure === "terms_required") setMode("signup");
    }
    if (params.toString()) window.history.replaceState(null, "", "/");
    loadOptions();
  }, []);

  function go(next: Mode) {
    setMode(next);
    setError("");
    setNotice("");
    setUnverified(false);
    setPassword("");
    setVisible(false);
  }
  async function run(job: () => Promise<void>) {
    if (busy) return;
    setBusy(true);
    setError("");
    setNotice("");
    try {
      await job();
    } catch (e) {
      const reason = code(e);
      setUnverified(reason === "email_not_verified");
      setError(reason);
    } finally {
      setBusy(false);
    }
  }
  function submit(e: FormEvent) {
    e.preventDefault();
    void run(async () => {
      if (mode === "signin") {
        const started = await request<{ challenge?: string } | undefined>("auth/login", "POST", { email, password });
        if (started?.challenge) {
          setChallenge(started.challenge);
          setLoginCode("");
          setMode("code");
          setNotice("login_code_sent");
          return;
        }
        setPassword("");
        await onSignedIn();
      } else if (mode === "code") {
        try {
          await request("auth/login/code", "POST", { challenge, code: loginCode });
        } catch (e) {
          if (e instanceof ApiError && e.message === "login_code_expired") {
            setChallenge("");
            setMode("signin");
          }
          throw e;
        }
        setPassword("");
        setChallenge("");
        await onSignedIn();
      } else if (mode === "signup") {
        await request("auth/signup", "POST", {
          name,
          email,
          password,
          termsVersion: options?.termsVersion,
          privacyVersion: options?.privacyVersion,
        });
        setPassword("");
        setMode("sent");
        setNotice("check_email_signup");
      } else if (mode === "forgot") {
        await request("auth/password-reset", "POST", { email });
        setMode("sent");
        setNotice("check_email_reset");
      } else if (mode === "reset") {
        await request("auth/password-reset/confirm", "POST", {
          token: resetToken,
          password,
        });
        go("signin");
        setNotice("password_reset_done");
      }
    });
  }
  const resend = () =>
    run(async () => {
      await request("auth/verification", "POST", { email });
      setUnverified(false);
      setNotice("check_email_signup");
    });

  const google = shape?.google && (mode === "signin" || mode === "signup");
  const title = {
    signin: "welcome",
    signup: "signup_title",
    forgot: "forgot_title",
    reset: "reset_title",
    sent: "sent_title",
    code: "login_code_title",
  }[mode];
  const policies = (
    <span>
      {t("accept_prefix")}
      <a href={options?.termsUrl} target="_blank" rel="noreferrer">
        {t("terms")}
      </a>
      {t("accept_and")}
      <a href={options?.privacyUrl} target="_blank" rel="noreferrer">
        {t("privacy")}
      </a>
      {t("accept_suffix")}
    </span>
  );
  const consent = options?.termsUrl && (
    <label className="checkOption">
      <input
        type="checkbox"
        required
        checked={accepted}
        onChange={(e) => setAccepted(e.target.checked)}
      />
      {policies}
    </label>
  );

  return (
    <div className="authLayout">
      <h1>{t(title)}</h1>
      <p className="sub">{t(title + "_sub")}</p>
      <div className="panel authPanel">
        {notice && (
          <p className="notice" role="status">
            {t(notice)}
          </p>
        )}
        {error && <p role="alert">{t(error)}</p>}
        {optionsError && !options && (
          <button type="button" className="secondary" onClick={loadOptions}>
            {t("retry")}
          </button>
        )}
        {unverified && (
          <button
            type="button"
            className="secondary"
            disabled={busy}
            onClick={() => void resend()}
          >
            {t("resend_verification")}
          </button>
        )}
        {mode === "signup" && options && !options.signup ? (
          <p className="hint">{t("signup_closed")}</p>
        ) : mode === "signup" && options && !options.email ? (
          // Without email delivery an account can only be created with Google.
          consent
        ) : mode === "sent" ? (
          <button className="secondary" onClick={() => go("signin")}>
            {t("back_to_signin")}
          </button>
        ) : mode === "code" ? (
          <form onSubmit={submit}>
            <label>
              {t("login_code")}
              <input
                className="loginCode"
                required
                inputMode="numeric"
                autoComplete="one-time-code"
                pattern="[0-9]{6}"
                maxLength={6}
                autoFocus
                value={loginCode}
                onChange={(e) => setLoginCode(e.target.value.replace(/\D/g, "").slice(0, 6))}
              />
            </label>
            <small className="hint">{t("login_code_help", { email })}</small>
            <div className="actions">
              <button className="primary" disabled={busy || loginCode.length !== 6}>
                {t(busy ? "working" : "login_code_verify")}
                {busy ? <LoaderCircle size={16} /> : <ArrowRight size={16} />}
              </button>
              <button
                type="button"
                className="secondary"
                disabled={busy}
                onClick={() =>
                  void run(async () => {
                    const started = await request<{ challenge?: string }>("auth/login", "POST", { email, password });
                    if (started?.challenge) setChallenge(started.challenge);
                    setLoginCode("");
                    setNotice("login_code_resent");
                  })
                }
              >
                {t("login_code_resend")}
              </button>
              <button type="button" className="quiet" onClick={() => go("signin")}>
                {t("back_to_signin")}
              </button>
            </div>
          </form>
        ) : (
          <form onSubmit={submit}>
            {mode === "signup" && (
              <label>
                {t("your_name")}
                <input
                  required
                  maxLength={80}
                  autoComplete="name"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                />
              </label>
            )}
            {mode !== "reset" && (
              <label>
                {t("email")}
                <input
                  type="email"
                  required
                  autoComplete={mode === "signup" ? "email" : "username"}
                  maxLength={254}
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                />
              </label>
            )}
            {mode !== "forgot" && (
              <>
                <label htmlFor="pw">
                  {t(mode === "reset" ? "new_password" : "password")}
                </label>
                <div className="pw">
                  <input
                    id="pw"
                    type={visible ? "text" : "password"}
                    required
                    autoComplete={
                      mode === "signin" ? "current-password" : "new-password"
                    }
                    minLength={mode === "signin" ? 1 : 12}
                    maxLength={256}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                  />
                  <button
                    type="button"
                    aria-label={t(visible ? "hide" : "show")}
                    onClick={() => setVisible(!visible)}
                  >
                    {visible ? <EyeOff size={16} /> : <Eye size={16} />}
                  </button>
                </div>
                {mode !== "signin" && (
                  <small className="hint">{t("hint")}</small>
                )}
              </>
            )}
            {mode === "signup" && consent}
            <div className="actions">
              <button className="primary" disabled={busy || !options}>
                {t(
                  busy
                    ? "working"
                    : {
                        signin: "signin",
                        signup: "create_account",
                        forgot: "send_reset_link",
                        reset: "set_password",
                      }[mode],
                )}
                {busy ? <LoaderCircle size={16} /> : <ArrowRight size={16} />}
              </button>
            </div>
          </form>
        )}
        {google && (
          <div className="authAlt" style={reserved}>
            <span className="hint">{t("or")}</span>
            <button
              type="button"
              className="secondary google"
              disabled={busy || (mode === "signup" && !accepted)}
              onClick={() => {
                window.location.href =
                  "/api/auth/google/start" +
                  (mode === "signup" && accepted ? "?accept=1" : "");
              }}
            >
              {t("continue_google")}
            </button>
            {mode === "signup" && !accepted && (
              <small className="hint">{t("accept_first")}</small>
            )}
          </div>
        )}
        <div className="authLinks">
          {mode === "signin" && (
            <>
              {shape?.signup && (
                <button className="link" style={reserved} onClick={() => go("signup")}>
                  {t("no_account")}
                </button>
              )}
              {shape?.passwordReset && (
                <button className="link" style={reserved} onClick={() => go("forgot")}>
                  {t("forgot_password")}
                </button>
              )}
            </>
          )}
          {(mode === "signup" || mode === "forgot" || mode === "reset") && (
            <button className="link" onClick={() => go("signin")}>
              {t("have_account")}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
