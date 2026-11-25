import { lazy, Suspense, useEffect, useState, type FormEvent } from "react";
import {
  Activity,
  ArrowLeft,
  ArrowRight,
  Check,
  ChevronRight,
  Database,
  Eye,
  EyeOff,
  GitBranch,
  GitFork,
  History,
  Globe2,
  Layers3,
  LayoutGrid,
  LoaderCircle,
  LogOut,
  MenuSquare,
  Moon,
  Network,
  Plug,
  Radio,
  Server,
  ShieldCheck,
  Sun,
  Workflow,
} from "lucide-react";
import i18n from "./locale";
import { Connections } from "./Connections";
import { EventSources } from "./EventSources";
import { Executions } from "./Executions";
import { System } from "./System";
import { api, ApiError, type Identity } from "./api/client";

// The editor bundles React Flow, so load it only when it is opened.
const Workflows = lazy(() =>
  import("./workflow/Workflows").then((m) => ({ default: m.Workflows })),
);

type Page =
  | "loading"
  | "setup"
  | "login"
  | "home"
  | "connections"
  | "workflows"
  | "events"
  | "executions"
  | "system"
  | "error";
export function App() {
  const [page, setPage] = useState<Page>("loading");
  const [step, setStep] = useState(0);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [workspace, setWorkspace] = useState("");
  const [timezone, setTimezone] = useState(
    Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC",
  );
  const [identity, setIdentity] = useState<Identity | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  // Hosted operation signs in with Bright SSO instead of local accounts.
  const [sso, setSso] = useState(false);
  const [busy, setBusy] = useState(false);
  const [visible, setVisible] = useState(false);
  const [lang, setLang] = useState(i18n.language);
  const [dark, setDark] = useState(
    () => localStorage.getItem("theme") === "dark",
  );
  const t = i18n.getFixedT(lang);
  useEffect(() => {
    document.documentElement.lang = lang;
    localStorage.setItem("language", lang);
  }, [lang]);
  useEffect(() => {
    document.documentElement.dataset.theme = dark ? "dark" : "light";
    localStorage.setItem("theme", dark ? "dark" : "light");
  }, [dark]);
  async function open() {
    setPage("loading");
    setError("");
    try {
      const state = await api("setup");
      setSso(state.sso === true);
      if (!state.configured) {
        setPage("setup");
        return;
      }
      setIdentity(await api("auth/me"));
      setPage("home");
    } catch (e) {
      if (e instanceof ApiError && e.message === "sign_in_required") {
        // The SSO callback reports failures as ?sso_error=<code>; show it once.
        const failure = new URLSearchParams(window.location.search).get(
          "sso_error",
        );
        if (failure) {
          setError(i18n.exists(failure) ? failure : "sso_failed");
          window.history.replaceState(null, "", "/");
        }
        setPage("login");
      } else {
        setPage("error");
      }
    }
  }
  useEffect(() => {
    void open();
  }, []);
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    setError("");
    setNotice("");
    if (page === "setup" && step < 2) {
      setStep(step + 1);
      return;
    }
    setBusy(true);
    try {
      if (page === "setup") {
        await api("setup", { email, password, workspace, timezone });
        setPassword("");
        setVisible(false);
        setNotice("complete");
        setPage("login");
      } else {
        await api("auth/login", { email, password });
        setPassword("");
        setVisible(false);
        await open();
      }
    } catch (e) {
      const reason = e instanceof ApiError ? e.message : "failed";
      if (reason === "setup_complete") {
        setPassword("");
        setPage("login");
      }
      setError(i18n.exists(reason) ? reason : "failed");
    } finally {
      setBusy(false);
    }
  }
  async function logout() {
    try {
      await api("auth/logout", {});
      setIdentity(null);
      setPage("login");
      setNotice("");
      setError("");
    } catch {
      setError("failed");
    }
  }
  const steps = [
    { name: "identity", desc: "identityDesc", icon: ShieldCheck },
    { name: "space", desc: "spaceDesc", icon: Layers3 },
    { name: "review", desc: "reviewDesc", icon: Check },
  ];
  const section = t(
    page === "setup"
      ? "setup"
      : page === "home"
        ? "overview"
        : page === "connections"
          ? "connections"
          : page === "workflows"
            ? "workflows"
            : page === "events"
              ? "event_sources"
              : page === "executions"
                ? "execution_history"
                : page === "system"
                  ? "system_health"
                  : "signin",
  );
  return (
    <div className="shell">
      <aside>
        <div className="brand">
          <span className="brandIcon">
            <Workflow size={23} />
          </span>
          BrightFlow
        </div>
        <div className="railTitle">
          {page === "setup" ? t("progress") : t("instance")}
        </div>
        {identity && page !== "setup" && page !== "login" ? (
          <nav aria-label={t("navigation")}>
            {(
              [
                { page: "home", name: "overview", icon: LayoutGrid },
                { page: "workflows", name: "workflows", icon: GitBranch },
                {
                  page: "executions",
                  name: "execution_history",
                  icon: History,
                },
                { page: "events", name: "event_sources", icon: Radio },
                { page: "system", name: "system_health", icon: Activity },
                ...(identity.role === "Administrator"
                  ? [{ page: "connections", name: "connections", icon: Plug }]
                  : []),
              ] as const
            ).map((item) => (
              <button
                key={item.page}
                className={"railItem " + (page === item.page ? "active" : "")}
                aria-current={page === item.page ? "page" : undefined}
                onClick={() => setPage(item.page as Page)}
              >
                <span className="railIcon">
                  <item.icon size={17} />
                </span>
                <div>{t(item.name)}</div>
              </button>
            ))}
          </nav>
        ) : (
          (page === "setup"
            ? steps
            : [{ name: "signin", desc: "", icon: ShieldCheck }]
          ).map((s, i) => (
            <div
              className={
                "railItem " + (page !== "setup" || i === step ? "active" : "")
              }
              key={s.name}
              aria-current={page === "setup" && i === step ? "step" : undefined}
            >
              <span className="railIcon">
                {page === "setup" && i < step ? (
                  <Check size={16} />
                ) : (
                  <s.icon size={17} />
                )}
              </span>
              <div>
                {t(s.name)}
                {s.desc && <small>{t(s.desc)}</small>}
              </div>
            </div>
          ))
        )}
        <div className="railFoot">
          <Server size={16} />
          {t("self")}
        </div>
      </aside>
      <main>
        <header>
          <div className="crumb">
            <MenuSquare size={17} />
            <span>BrightFlow</span>
            <ChevronRight size={13} />
            <strong>{section}</strong>
          </div>
          <div className="tools">
            <Globe2 size={15} />
            <select
              aria-label={t("lang")}
              value={lang}
              onChange={(e) => setLang(e.target.value)}
            >
              <option value="en">English</option>
              <option value="ko">한국어</option>
            </select>
            <button
              className="icon"
              aria-label={t(dark ? "light" : "dark")}
              onClick={() => setDark(!dark)}
            >
              {dark ? <Sun size={17} /> : <Moon size={17} />}
            </button>
          </div>
        </header>
        <section
          className={
            "content" +
            (page === "workflows" || page === "events" || page === "executions"
              ? " wide"
              : "")
          }
        >
          {page === "loading" || page === "error" ? (
            <div className="panel">
              <h1>{t(page === "loading" ? "loading" : "failed")}</h1>
              {page === "error" && <button onClick={open}>{t("retry")}</button>}
            </div>
          ) : page === "connections" && identity?.role === "Administrator" ? (
            <Connections lang={lang} back={() => setPage("home")} />
          ) : page === "executions" && identity ? (
            <Executions lang={lang} back={() => setPage("home")} />
          ) : page === "system" && identity ? (
            <System lang={lang} back={() => setPage("home")} />
          ) : page === "events" && identity ? (
            <EventSources
              lang={lang}
              role={identity.role}
              back={() => setPage("home")}
            />
          ) : page === "workflows" && identity ? (
            <Suspense fallback={<p className="hint">{t("loading")}</p>}>
              <Workflows
                lang={lang}
                role={identity.role}
                back={() => setPage("home")}
              />
            </Suspense>
          ) : page === "home" && identity ? (
            <>
              <div className="eyebrow">
                <LayoutGrid size={15} />
                {t("overview")}
              </div>
              <h1>{identity.workspace}</h1>
              <div className="panel">
                <h2>{t("details")}</h2>
                <dl>
                  {[
                    ["account", identity.email],
                    ["role", identity.role],
                    ["timezone", identity.timezone],
                  ].map(([key, value]) => (
                    <div key={key}>
                      <dt>{t(key)}</dt>
                      <dd>{value}</dd>
                    </div>
                  ))}
                </dl>
                {error && <p role="alert">{t(error)}</p>}
                <div className="connectionActions">
                  <button
                    className="secondary"
                    onClick={() => setPage("workflows")}
                  >
                    <GitBranch size={15} />
                    {t("workflows")}
                  </button>
                  <button
                    className="secondary"
                    onClick={() => setPage("events")}
                  >
                    <Radio size={15} />
                    {t("event_sources")}
                  </button>
                  {identity.role === "Administrator" && (
                    <button
                      className="secondary"
                      onClick={() => setPage("connections")}
                    >
                      <Plug size={15} />
                      {t("connections")}
                    </button>
                  )}
                  <button className="secondary" onClick={logout}>
                    <LogOut size={15} />
                    {t("signout")}
                  </button>
                </div>
              </div>
            </>
          ) : (
            <>
              <div className="eyebrow">
                {page === "setup" ? (
                  <GitFork size={16} />
                ) : (
                  <ShieldCheck size={16} />
                )}{" "}
                {section}
              </div>
              <h1>{t(page === "setup" ? "title" + step : "welcome")}</h1>
              <p className="sub">
                {t(page === "setup" ? "sub" + step : "loginDesc")}
              </p>
              <div className="columns">
                {page === "login" && sso ? (
                  <div className="panel">
                    <div className="panelHead">
                      <h2>{t("signin")}</h2>
                    </div>
                    <p className="hint">{t("sso_hint")}</p>
                    {error && <p role="alert">{t(error)}</p>}
                    <div className="actions">
                      <button
                        className="primary"
                        onClick={() => {
                          window.location.href = "/api/auth/sso/start";
                        }}
                      >
                        {t("sso_continue")}
                        <ArrowRight size={16} />
                      </button>
                    </div>
                  </div>
                ) : (
                  <form className="panel" onSubmit={submit}>
                    <div className="panelHead">
                      <h2>
                        {t(page === "setup" ? steps[step].name : "signin")}
                      </h2>
                      {page === "setup" && (
                        <span>{t("stage", { current: step + 1 })}</span>
                      )}
                    </div>
                    {notice && (
                      <p className="notice" role="status">
                        {t(notice)}
                      </p>
                    )}
                    {(page === "login" || step === 0) && (
                      <>
                        <label>
                          {t("email")}
                          <input
                            type="email"
                            required
                            autoComplete="username"
                            placeholder="admin@example.com"
                            maxLength={254}
                            value={email}
                            onChange={(e) => setEmail(e.target.value)}
                          />
                        </label>
                        <label htmlFor="pw">{t("password")}</label>
                        <div className="pw">
                          <input
                            id="pw"
                            type={visible ? "text" : "password"}
                            autoComplete={
                              page === "setup"
                                ? "new-password"
                                : "current-password"
                            }
                            required
                            minLength={page === "setup" ? 12 : 1}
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
                        {page === "setup" && (
                          <small className="hint">{t("hint")}</small>
                        )}
                      </>
                    )}
                    {page === "setup" && step === 1 && (
                      <>
                        <label>
                          {t("workspace")}
                          <input
                            required
                            maxLength={120}
                            value={workspace}
                            onChange={(e) => setWorkspace(e.target.value)}
                          />
                        </label>
                        <label>
                          {t("timezone")}
                          <input
                            required
                            value={timezone}
                            onChange={(e) => setTimezone(e.target.value)}
                          />
                        </label>
                      </>
                    )}
                    {page === "setup" && step === 2 && (
                      <dl>
                        {[
                          ["email", email],
                          ["workspace", workspace],
                          ["timezone", timezone],
                        ].map(([k, v]) => (
                          <div key={k}>
                            <dt>{t(k)}</dt>
                            <dd>{v}</dd>
                          </div>
                        ))}
                      </dl>
                    )}
                    {error && (
                      <p role="alert" className="error">
                        {t(error)}
                      </p>
                    )}
                    <div className="actions">
                      {page === "setup" && step > 0 && (
                        <button
                          type="button"
                          disabled={busy}
                          className="secondary"
                          onClick={() => {
                            setStep(step - 1);
                            setError("");
                          }}
                        >
                          <ArrowLeft size={15} />
                          {t("back")}
                        </button>
                      )}
                      <button className="primary" disabled={busy}>
                        {t(
                          busy
                            ? "working"
                            : page === "login"
                              ? "signin"
                              : step === 2
                                ? "create"
                                : "next",
                        )}
                        {busy ? (
                          <LoaderCircle size={16} />
                        ) : (
                          <ArrowRight size={16} />
                        )}
                      </button>
                    </div>
                  </form>
                )}
                <section className="runtime">
                  <div className="diagram" aria-hidden="true">
                    <div className="diagramLine" />
                    <div>
                      <Network />
                    </div>
                    <div className="central">
                      <Workflow />
                    </div>
                    <div>
                      <Database />
                    </div>
                  </div>
                  <h2>{t("config")}</h2>
                  {[
                    { icon: Server, k: "infra", v: "BrightFlow" },
                    { icon: Database, k: "storage", v: "PostgreSQL" },
                    { icon: Activity, k: "queue", v: "River" },
                  ].map((x) => (
                    <div className="spec" key={x.k}>
                      <x.icon size={15} />
                      <span>{t(x.k)}</span>
                      <b>{x.v}</b>
                    </div>
                  ))}
                </section>
              </div>
            </>
          )}
        </section>
      </main>
    </div>
  );
}
