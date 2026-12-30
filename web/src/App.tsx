import { lazy, Suspense, useEffect, useState } from "react";
import {
  Activity,
  BadgeCheck,
  ChevronRight,
  Gauge,
  GitBranch,
  History,
  Globe2,
  LayoutGrid,
  Menu,
  MenuSquare,
  Moon,
  Plug,
  Radio,
  Server,
  Sun,
  UserRound,
  Users,
  X,
} from "lucide-react";
import i18n from "./locale";
import { Account, type AccountReturn } from "./Account";
import { Agents } from "./Agents";
import { Approvals } from "./Approvals";
import { Auth } from "./Auth";
import { Connections } from "./Connections";
import { Consent } from "./Consent";
import { EventSources } from "./EventSources";
import { Executions } from "./Executions";
import { Invitation, invitationKey } from "./Invitation";
import { Members } from "./Members";
import { Overview } from "./Overview";
import { System } from "./System";
import { Usage } from "./Usage";
import { UsageBanner } from "./UsageBanner";
import {
  api,
  ApiError,
  request,
  setUnauthorizedHandler,
  type Identity,
} from "./api/client";
import type { components } from "./api/schema";
import {
  isKnownRoute,
  navigate,
  setNavigationGuard,
  useRoute,
  type Route,
} from "./route";

type Membership = components["schemas"]["WorkspaceMembership"];

// The editor bundles React Flow, so load it only when it is opened.
const Workflows = lazy(() =>
  import("./workflow/Workflows").then((m) => ({ default: m.Workflows })),
);

type Page =
  | "loading"
  | "auth"
  | "home"
  | "connections"
  | "workflows"
  | "events"
  | "approvals"
  | "executions"
  | "agents"
  | "system"
  | "usage"
  | "account"
  | "members"
  | "invite"
  | "consent"
  | "error";

const sections: Partial<Record<Page, string>> = {
  auth: "signin",
  home: "overview",
  connections: "connections",
  workflows: "workflows",
  events: "event_sources",
  approvals: "approvals",
  executions: "execution_history",
  agents: "agents",
  system: "system_health",
  usage: "usage_page",
  account: "account_settings",
  members: "members",
  invite: "invitation_title",
  consent: "policies_update_title",
};

type Gate = "loading" | "auth" | "consent" | "invite" | "error" | "ready";

export function App() {
  const [gate, setGate] = useState<Gate>("loading");
  const route = useRoute();
  const [identity, setIdentity] = useState<Identity | null>(null);
  const [workspaces, setWorkspaces] = useState<Membership[]>([]);
  const [invitation, setInvitation] = useState(
    () => sessionStorage.getItem(invitationKey) ?? "",
  );
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [sessionExpired, setSessionExpired] = useState(false);
  const [accountReturn, setAccountReturn] = useState<AccountReturn>();
  const [returned, setReturned] = useState<
    { id?: string; error?: string } | undefined
  >();
  const [lang, setLang] = useState(i18n.language);
  const [dark, setDark] = useState(
    () => localStorage.getItem("theme") === "dark",
  );
  const [menuOpen, setMenuOpen] = useState(false);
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
    setError("");
    const params = new URLSearchParams(window.location.search);
    // An invitation link (/?invite=…) is kept until it is accepted or declined.
    const invite = params.get("invite");
    if (invite) {
      sessionStorage.setItem(invitationKey, invite);
      setInvitation(invite);
      window.history.replaceState(null, "", "/");
    }
    try {
      const me = await api("auth/me");
      setIdentity(me);
      // Changed policies must be accepted before anything else works; the
      // invitation and return parameters wait until then.
      if (me.policiesPending) {
        setGate("consent");
        return;
      }
      request<{ items: Membership[] }>("account/workspaces")
        .then((list) => setWorkspaces(list.items))
        .catch(() => setWorkspaces([]));
      // The email confirmation link signs in and lands here with ?verified=1.
      if (params.get("verified")) {
        setNotice("email_verified");
        navigate({ page: "home" }, { replace: true });
        setGate("ready");
        return;
      }
      // Linking Google and the email change link return with ?account= or ?account_error=.
      const result = params.get("account");
      const refused = params.get("account_error");
      if (result || refused) {
        setAccountReturn({
          notice: result ?? undefined,
          error: refused ?? undefined,
        });
        navigate({ page: "account" }, { replace: true });
        setGate("ready");
        return;
      }
      // A connection authorization returns with ?connection= or ?connection_error=.
      const connection = params.get("connection");
      const failure = params.get("connection_error");
      if (connection || failure) {
        setReturned({
          id:
            connection && /^[0-9a-f-]{36}$/.test(connection)
              ? connection
              : undefined,
          error: failure ?? undefined,
        });
        navigate({ page: "connections" }, { replace: true });
        setGate("ready");
        return;
      }
      setGate(sessionStorage.getItem(invitationKey) ? "invite" : "ready");
    } catch (e) {
      setIdentity(null);
      setGate(
        e instanceof ApiError && e.message === "sign_in_required"
          ? "auth"
          : "error",
      );
    }
  }
  useEffect(() => {
    void open();
  }, []);
  useEffect(() => {
    setUnauthorizedHandler(() => {
      setNavigationGuard(null);
      setIdentity(null);
      setSessionExpired(true);
      setGate("auth");
    });
    return () => setUnauthorizedHandler(null);
  }, []);
  async function logout() {
    try {
      setNavigationGuard(null);
      await api("auth/logout", {});
      setIdentity(null);
      setGate("auth");
    } catch {
      setError("failed");
    }
  }
  const page: Page =
    gate === "ready"
      ? route.page
      : gate === "consent" && route.page === "account"
        ? "account"
        : gate;
  useEffect(() => {
    if (gate !== "ready") return;
    if (!isKnownRoute(window.location.pathname)) {
      setNotice("page_not_found");
      navigate({ page: "home" }, { replace: true });
      return;
    }
    if (
      identity &&
      ((route.page === "connections" && identity.role !== "Administrator") ||
        (route.page === "system" && !identity.selfHosted))
    ) {
      navigate({ page: "home" }, { replace: true });
    }
  }, [gate, identity, route]);
  useEffect(() => {
    const key = sections[page];
    document.title = key ? `${t(key)} · BrightFlow` : "BrightFlow";
  }, [page, t]);
  const signedIn =
    identity &&
    !identity.policiesPending &&
    page !== "auth" &&
    page !== "loading";
  const nav: readonly {
    page: Route["page"];
    name: string;
    icon: typeof LayoutGrid;
  }[] = [
    { page: "home", name: "overview", icon: LayoutGrid },
    { page: "workflows", name: "workflows", icon: GitBranch },
    { page: "executions", name: "execution_history", icon: History },
    { page: "approvals", name: "approvals", icon: BadgeCheck },
    { page: "events", name: "event_sources", icon: Radio },
    { page: "agents", name: "agents", icon: Server },
    ...(identity?.selfHosted
      ? [{ page: "system" as const, name: "system_health", icon: Activity }]
      : [{ page: "usage" as const, name: "usage_page", icon: Gauge }]),
    { page: "members", name: "members", icon: Users },
    ...(identity?.role === "Administrator"
      ? [{ page: "connections" as const, name: "connections", icon: Plug }]
      : []),
    { page: "account", name: "account_settings", icon: UserRound },
  ];
  const home = () => navigate({ page: "home" });
  // The account page shows what a returning link reported only once.
  useEffect(() => {
    if (page !== "account") setAccountReturn(undefined);
    setMenuOpen(false);
  }, [page]);
  useEffect(() => {
    if (!menuOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setMenuOpen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [menuOpen]);
  return (
    <div className="shell">
      <a className="skipLink" href="#main-content">
        {t("skip_to_content")}
      </a>
      <aside className={menuOpen ? "menuOpen" : undefined}>
        <div className="railTop">
          <div className="brand">
            <img className="brandIcon" src="/icon.svg" alt="" />
            BrightFlow
          </div>
          {signedIn && (
            <button
              type="button"
              className="mobileMenuToggle"
              aria-expanded={menuOpen}
              aria-controls="workspace-nav"
              aria-label={t(menuOpen ? "close_menu" : "open_menu")}
              onClick={() => setMenuOpen((v) => !v)}
            >
              {menuOpen ? <X size={18} /> : <Menu size={18} />}
              <span>{t(menuOpen ? "close_menu" : "open_menu")}</span>
            </button>
          )}
        </div>
        {signedIn ? (
          <>
            {workspaces.length > 1 ? (
              <select
                className="railTitle workspaceSelect"
                aria-label={t("switch_workspace")}
                value={identity.workspaceId}
                onChange={(e) => {
                  setMenuOpen(false);
                  void request("auth/workspace", "POST", {
                    workspaceId: e.target.value,
                  })
                    .then(open)
                    .catch(() => setError("failed"));
                }}
              >
                {workspaces.map((w) => (
                  <option key={w.id} value={w.id} disabled={w.suspended}>
                    {w.name}
                  </option>
                ))}
              </select>
            ) : (
              <div className="railTitle">{identity.workspace}</div>
            )}
            <nav id="workspace-nav" aria-label={t("navigation")}>
              {nav.map((item) => (
                <button
                  key={item.page}
                  className={"railItem " + (page === item.page ? "active" : "")}
                  aria-current={page === item.page ? "page" : undefined}
                  onClick={() => {
                    setMenuOpen(false);
                    navigate({ page: item.page });
                  }}
                >
                  <span className="railIcon">
                    <item.icon size={17} />
                  </span>
                  <div>{t(item.name)}</div>
                </button>
              ))}
            </nav>
          </>
        ) : (
          <p className="railPitch">{t("pitch")}</p>
        )}
        <div className="railFoot">{t("tagline")}</div>
      </aside>
      <main>
        <header>
          <div className="crumb">
            <MenuSquare size={17} />
            <span>BrightFlow</span>
            {sections[page] && (
              <>
                <ChevronRight size={13} />
                <strong>{t(sections[page]!)}</strong>
              </>
            )}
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
        {signedIn && (
          <UsageBanner
            lang={lang}
            workspaceId={identity.workspaceId}
            selfHosted={identity.selfHosted}
          />
        )}
        <section
          id="main-content"
          tabIndex={-1}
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
          ) : page === "auth" || !identity ? (
            <>
              {invitation && (
                <Invitation
                  lang={lang}
                  token={invitation}
                  identity={null}
                  onDone={() => setInvitation("")}
                />
              )}
              <Auth
                lang={lang}
                noticeKey={sessionExpired ? "session_expired" : undefined}
                onSignedIn={() => {
                  setSessionExpired(false);
                  return open();
                }}
              />
            </>
          ) : identity.policiesPending && page !== "account" ? (
            <Consent
              lang={lang}
              onAccepted={open}
              onSignOut={() => void logout()}
              onManageAccount={() => navigate({ page: "account" })}
            />
          ) : page === "invite" && invitation ? (
            <Invitation
              lang={lang}
              token={invitation}
              identity={identity}
              onSignOut={logout}
              onDone={(joined) => {
                setInvitation("");
                setNotice(joined ? "joined_workspace" : "");
                void open();
              }}
            />
          ) : page === "members" ? (
            <Members
              lang={lang}
              identity={identity}
              back={home}
              onChanged={() => {
                setIdentity(null);
                setGate("auth");
              }}
            />
          ) : page === "connections" && identity.role === "Administrator" ? (
            <Connections lang={lang} back={home} returned={returned} />
          ) : page === "executions" ? (
            <Executions
              lang={lang}
              back={home}
              id={route.page === "executions" ? route.id : undefined}
              role={identity.role}
            />
          ) : page === "agents" ? (
            <Agents key={identity.workspaceId} lang={lang} identity={identity} back={home} />
          ) : page === "system" && identity.selfHosted ? (
            <System lang={lang} back={home} />
          ) : page === "usage" ? (
            <Usage lang={lang} back={home} />
          ) : page === "approvals" ? (
            <Approvals
              key={identity.workspaceId}
              lang={lang}
              back={home}
              role={identity.role}
              timezone={identity.timezone}
            />
          ) : page === "events" ? (
            <EventSources lang={lang} role={identity.role} back={home} />
          ) : page === "account" ? (
            <Account
              lang={lang}
              back={home}
              returned={accountReturn}
              onDeleted={() => {
                setIdentity(null);
                setGate("auth");
              }}
            />
          ) : page === "workflows" ? (
            <Suspense fallback={<p className="hint">{t("loading")}</p>}>
              <Workflows
                lang={lang}
                role={identity.role}
                back={home}
                id={route.page === "workflows" ? route.id : undefined}
              />
            </Suspense>
          ) : (
            <Overview
              lang={lang}
              identity={identity}
              notice={notice}
              error={error}
              onSignOut={() => void logout()}
            />
          )}
        </section>
      </main>
    </div>
  );
}
