import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, KeyRound, Plug } from "lucide-react";
import type { components, operations } from "./api/schema";
import { ApiError, request } from "./api/client";
import i18n from "./locale";

type Connection = components["schemas"]["Connection"];
type Input = components["schemas"]["ConnectionInput"];
type Page =
  operations["listConnections"]["responses"][200]["content"]["application/json"];
type TestResult =
  operations["testConnection"]["responses"][200]["content"]["application/json"];
type JiraCloudSite = components["schemas"]["JiraCloudSite"];
type Kind = "jira_cloud" | "jira_dc" | "confluence" | "gmail" | "http";
const kinds: readonly Kind[] = [
  "jira_cloud",
  "jira_dc",
  "confluence",
  "gmail",
  "http",
];
type Catalogue = {
  items: {
    type: string;
    available?: boolean;
    jiraCloudAppAvailable?: boolean;
    authMethods?: { type: string }[];
  }[];
};
/**
 * Kinds a new connection can be. BrightFlow connects to Atlassian Cloud only:
 * Jira Data Center is offered only when the server lists its auth method
 * (BRIGHTFLOW_JIRA_DATA_CENTER=allow). Existing Data Center connections stay usable.
 */
export function creatableKinds(catalogue: Catalogue): Kind[] {
  const jira = catalogue.items.find((c) => c.type === "jira");
  const dataCenter = (jira?.authMethods ?? []).some(
    (m) => m.type === "oauth_authorization_code",
  );
  return kinds.filter((k) => k !== "jira_dc" || dataCenter);
}
export const callbackPath = "/api/connections/oauth/callback";
function kindOf(connection: { connector: string; authType: string; clientId?: string }): Kind {
  if (connection.connector === "confluence") return "confluence";
  if (connection.connector === "gmail") return "gmail";
  if (connection.connector === "http") return "http";
  return connection.authType === "oauth_authorization_code" && connection.clientId
    ? "jira_dc"
    : "jira_cloud";
}
const kindDefaults: Record<Kind, Pick<Input, "connector" | "authType">> = {
  jira_cloud: { connector: "jira", authType: "oauth_authorization_code" },
  jira_dc: { connector: "jira", authType: "oauth_authorization_code" },
  confluence: { connector: "confluence", authType: "oauth_client_credentials" },
  gmail: { connector: "gmail", authType: "oauth_authorization_code" },
  http: { connector: "http", authType: "http_bearer" },
};
const empty = (kind: Kind = "jira_cloud"): Input => ({
  name: "",
  ...kindDefaults[kind],
  site: "",
  email: "",
  cloudId: "",
  clientId: "",
  clientSecret: "",
  token: "",
  eventMode: "polling",
});
const authTypes = [
  "oauth_client_credentials",
  "api_token",
  "scoped_token",
  "service_account",
] as const;
const httpAuthTypes = ["http_bearer", "http_basic", "http_header"] as const;
/** The body sent for an HTTP connection: the user name travels as email and the header name as clientId. */
export function httpBody(input: Input): Input {
  return {
    ...input,
    cloudId: "",
    clientSecret: "",
    email: input.authType === "http_basic" ? input.email : "",
    clientId: input.authType === "http_header" ? input.clientId : "",
  };
}
const oauth = (input: Input) =>
  input.authType === "oauth_client_credentials" ||
  input.authType === "oauth_authorization_code";

export function Connections({
  lang,
  back,
  returned,
}: {
  lang: string;
  back: () => void;
  /** Set when the browser returns from an OAuth authorization. */
  returned?: { id?: string; error?: string };
}) {
  const t = i18n.getFixedT(lang);
  const [list, setList] = useState<Page>({ items: [] });
  const [input, setInput] = useState<Input | null>(null);
  const [selected, setSelected] = useState<Connection | null>(null);
  const [error, setError] = useState("");
  const [message, setMessage] = useState("");
  const [projects, setProjects] = useState<unknown>(null);
  const [busy, setBusy] = useState(true);
  const [remove, setRemove] = useState(false);
  const [disabled, setDisabled] = useState(false);
  const [gmailAvailable, setGmailAvailable] = useState(false);
  const [offered, setOffered] = useState<Kind[]>(
    kinds.filter((k) => k !== "jira_dc"),
  );
  const [jiraAvailable, setJiraAvailable] = useState(false);
  const [sites, setSites] = useState<JiraCloudSite[]>([]);
  const [newKind, setNewKind] = useState<Kind>("jira_cloud");
  const kind = selected ? kindOf(selected) : newKind;
  const jiraApp = kind === "jira_cloud" && input?.authType === "oauth_authorization_code";
  const newJiraApp = jiraApp && !selected;
  async function load(next?: string) {
    const data = await request<Page>(
      "connections" + (next ? "?after=" + encodeURIComponent(next) : ""),
    );
    setList((previous) =>
      next ? { ...data, items: [...previous.items, ...data.items] } : data,
    );
  }
  async function run(job: () => Promise<void>) {
    setBusy(true);
    setError("");
    setMessage("");
    try {
      await job();
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      if (code === "jira_disabled") setDisabled(true);
      setError(i18n.exists(code) ? code : "jira_request_rejected");
    } finally {
      setBusy(false);
    }
  }
  useEffect(() => {
    void run(async () => {
      await load();
      const connectors = await request<Catalogue>("connectors");
      setOffered(creatableKinds(connectors));
      const hasJiraApp = connectors.items.some((c) => c.type === "jira" && c.jiraCloudAppAvailable);
      setJiraAvailable(hasJiraApp);
      setGmailAvailable(
        connectors.items.some((c) => c.type === "gmail" && c.available),
      );
      if (returned?.id) {
        select(await request<Connection>("connections/" + returned.id));
        setMessage(t("connection_authorized"));
      } else if (hasJiraApp) {
        const pending = await request<{ items: JiraCloudSite[] }>("connections/jira-cloud/sites");
        setSites(pending.items);
      }
      if (returned?.error) {
        setError(
          i18n.exists(returned.error) ? returned.error : "authorization_failed",
        );
      }
    });
  }, []);
  function newInput(kind: Kind): Input {
    const value = empty(kind);
    if (kind === "jira_cloud" && !jiraAvailable) value.authType = "oauth_client_credentials";
    return value;
  }
  function select(connection: Connection | null) {
    setSelected(connection);
    setNewKind("jira_cloud");
    setInput(
      connection
        ? {
            name: connection.name,
            connector: connection.connector,
            authType: connection.authType,
            email: connection.email,
            site: connection.site,
            cloudId: connection.cloudId,
            clientId: connection.clientId,
            eventMode: "polling",
            revision: connection.revision,
            token: "",
            clientSecret: "",
          }
        : newInput("jira_cloud"),
    );
    setError("");
    setMessage("");
    setProjects(null);
    setRemove(false);
  }
  function set<K extends keyof Input>(field: K, value: Input[K]) {
    setInput((previous) => previous && { ...previous, [field]: value });
  }
  function save(e: FormEvent) {
    e.preventDefault();
    if (!input || busy) return;
    const siteBased = input.authType === "api_token" || kind === "jira_dc" || jiraApp;
    const body: Input =
      kind === "http"
        ? httpBody(input)
        : {
            ...input,
            site: siteBased ? input.site : "",
            cloudId: siteBased || kind === "gmail" ? "" : input.cloudId,
            email:
              input.authType === "api_token" ||
              input.authType === "scoped_token"
                ? input.email
                : "",
            clientId: oauth(input) && kind !== "gmail" && !jiraApp ? input.clientId : "",
            clientSecret:
              oauth(input) && kind !== "gmail" && !jiraApp ? input.clientSecret : "",
            token: oauth(input) ? "" : input.token,
          };
    void run(async () => {
      const saved = await request<Connection>(
        selected ? "connections/" + selected.id : "connections",
        selected ? "PUT" : "POST",
        body,
      );
      select(saved);
      setMessage(t("connection_saved"));
      await load();
    });
  }
  async function openAuthorization(target: string) {
    const started = await request<{ url: string }>("connections/" + target + "/authorize", "POST");
    window.location.assign(started.url);
  }
  function authorize() {
    if (!selected) return;
    void run(() => openAuthorization(selected.id));
  }
  function pickSite(site: JiraCloudSite) {
    void run(async () => {
      const result = await request<{ id: string }>("connections/jira-cloud/sites", "POST", { siteId: site.id });
      setSites([]);
      select(await request<Connection>("connections/" + result.id));
      await load();
      setMessage(t("connection_authorized"));
    });
  }
  function check() {
    if (!selected) return;
    void run(async () => {
      const path = "connections/" + selected.id;
      try {
        const result = await request<TestResult>(path + "/test", "POST");
        const name = result.displayName || result.accountId;
        const service = t("kind_" + kindOf(selected));
        setMessage(t(selected.connector === "http" ? "http_test_pass" : name ? "connection_test_account" : "connection_test_pass", { service, name }));
      } finally {
        // Failed tests can also change the stored health status.
        const latest = await request<Connection>(path).catch(() => null);
        if (latest) {
          setSelected(latest);
          setList((previous) => ({
            ...previous,
            items: previous.items.map((item) => item.id === latest.id ? latest : item),
          }));
        }
      }
    });
  }
  function refresh() {
    if (!selected) return;
    void run(async () => {
      setProjects(
        await request("connections/" + selected.id + "/refresh", "POST"),
      );
      setMessage(t("jira_projects_loaded"));
    });
  }
  function deleteConnection() {
    if (!selected) return;
    void run(async () => {
      await request(
        "connections/" + selected.id + "?revision=" + selected.revision,
        "DELETE",
      );
      setSelected(null);
      setInput(null);
      setRemove(false);
      setProjects(null);
      await load();
      setMessage(t("connection_deleted"));
    });
  }
  return (
    <>
      <button className="secondary" onClick={back}>
        <ArrowLeft size={15} />
        {t("overview")}
      </button>
      <h1>{t("connections")}</h1>
      {error && (
        <p role="alert" className="error">
          {t(error)}
        </p>
      )}
      {message && (
        <p role="status" className="notice">
          {message}
        </p>
      )}
      {!disabled && (
        <div className="columns">
          <section className="panel">
            <div className="connectionHeader">
              <h2>{t("saved_connections")}</h2>
              <button
                className="secondary"
                disabled={busy}
                onClick={() => select(null)}
              >
                <Plug size={16} />
                {t("add_connection")}
              </button>
            </div>
            {list.items.length === 0 && (
              <p>{t(busy ? "working" : "empty_connections")}</p>
            )}
            {kinds.map((service) => {
              const items = list.items.filter((item) => kindOf(item) === service);
              if (items.length === 0) return null;
              return (
                <section key={service} aria-labelledby={"connection-group-" + service}>
                  <h3 id={"connection-group-" + service}>{t("kind_" + service)}</h3>
                  {items.map((item) => (
                    <button
                      className="connectionRow"
                      key={item.id}
                      disabled={busy}
                      aria-pressed={selected?.id === item.id}
                      onClick={() => select(item)}
                    >
                      <strong>{item.name}</strong>
                      <span className={"status " + item.status}>
                        {t("status_" + item.status)}
                      </span>
                    </button>
                  ))}
                </section>
              );
            })}
            {list.next && (
              <button
                className="secondary"
                disabled={busy}
                onClick={() => void run(() => load(list.next))}
              >
                {t("load_more")}
              </button>
            )}
          </section>
          {!input && sites.length > 0 && (
            <section className="panel">
              <h2>{t("jira_cloud_choose_site")}</h2>
              {sites.map((site) => (
                <button key={site.id} type="button" className="connectionRow" disabled={busy} onClick={() => pickSite(site)}>
                  <strong>{site.name}</strong>
                  <span>{site.url}</span>
                </button>
              ))}
            </section>
          )}
          {input && (
            <section className="panel">
              <h2>{t(selected ? "edit_connection" : "add_connection")}</h2>
              {selected && (
                <dl className="compact">
                  <div>
                    <dt>{t("connection_status")}</dt>
                    <dd className={"status " + selected.status}>
                      {t("status_" + selected.status)}
                    </dd>
                  </div>
                  <div>
                    <dt>{t("last_tested")}</dt>
                    <dd>
                      {selected.lastTestedAt
                        ? new Date(selected.lastTestedAt).toLocaleString(lang)
                        : "—"}
                    </dd>
                  </div>
                  <div>
                    <dt>{t("connection_last_success")}</dt>
                    <dd>
                      {selected.lastSuccessAt
                        ? new Date(selected.lastSuccessAt).toLocaleString(lang)
                        : "—"}
                    </dd>
                  </div>
                  {selected.rateLimitedUntil && (
                    <div data-testid="rate-limit">
                      <dt>{t("connection_paused_until")}</dt>
                      <dd>
                        {new Date(selected.rateLimitedUntil).toLocaleString(
                          lang,
                        )}{" "}
                        <span className="hint">
                          (
                          {t(
                            selected.rateLimitReason
                              ? "rate_limit_reason_" + selected.rateLimitReason
                              : "rate_limit_reason_unknown",
                          )}
                          )
                        </span>
                      </dd>
                    </div>
                  )}
                  {selected.accountTimeZone && (
                    <div>
                      <dt>{t("account_time_zone")}</dt>
                      <dd>{selected.accountTimeZone}</dd>
                    </div>
                  )}
                </dl>
              )}
              {selected?.nearLimitAt && (
                <p className="notice warning" data-testid="near-limit">
                  {t("connection_near_limit", {
                    at: new Date(selected.nearLimitAt).toLocaleString(lang),
                  })}
                </p>
              )}
              {!selected && (
                <div
                  className="kindPicker"
                  role="radiogroup"
                  aria-label={t("connection_kind")}
                >
                  {offered.map((k) => (
                    <button
                      key={k}
                      type="button"
                      role="radio"
                      aria-checked={kind === k}
                      className={"kindOption" + (kind === k ? " active" : "")}
                      disabled={busy || (k === "gmail" && !gmailAvailable)}
                      onClick={() => {
                        setNewKind(k);
                        setInput(newInput(k));
                      }}
                    >
                      <strong>{t("kind_" + k)}</strong>
                      <small>
                        {k === "gmail" && !gmailAvailable
                          ? t("gmail_not_configured")
                          : t("kind_" + k + "_hint")}
                      </small>
                    </button>
                  ))}
                </div>
              )}
              {kind === "jira_dc" && (
                <div className="notice">
                  <p>{t("jira_dc_notice")}</p>
                  <code className="copyable">
                    {window.location.origin + callbackPath}
                  </code>
                </div>
              )}
              {kind === "gmail" && (
                <p className="notice">{t("gmail_notice")}</p>
              )}
              {kind === "confluence" && (
                <p className="notice">{t("confluence_notice")}</p>
              )}
              {kind === "http" && <p className="notice">{t("http_notice")}</p>}
              {jiraApp && (newJiraApp || !jiraAvailable) && (
                <p className="notice">
                  {t(jiraAvailable ? "jira_cloud_app_notice" : "jira_cloud_not_configured")}
                </p>
              )}
              {kind === "jira_cloud" && !jiraApp &&
                (oauth(input) ? (
                  <p className="notice">{t("oauth_pending_notice")}</p>
                ) : (
                  <p className="notice warning">{t("internal_only_notice")}</p>
                ))}
              {selected &&
                selected.authType === "oauth_authorization_code" &&
                selected.status !== "CONNECTED" && (
                  <p className="notice warning">{t("authorization_needed")}</p>
                )}
              {newJiraApp ? (
                <div className="actions">
                  <button type="button" className="primary" disabled={busy || !jiraAvailable} onClick={() => void run(() => openAuthorization("jira-cloud"))}>
                    {t("jira_cloud_connect")}
                  </button>
                </div>
              ) : <form onSubmit={save}>
                <fieldset disabled={busy}>
                  <label>
                    {t("connection_name")}
                    <input
                      required
                      value={input.name}
                      maxLength={120}
                      onChange={(e) => set("name", e.target.value)}
                    />
                  </label>
                  {kind === "http" ? (
                    <>
                      <label>
                        {t("http_base_url")}
                        <input
                          type="url"
                          required
                          maxLength={500}
                          placeholder="https://api.example.com/v1"
                          value={input.site}
                          onChange={(e) => set("site", e.target.value)}
                        />
                      </label>
                      <label>
                        {t("auth_type")}
                        <select
                          value={input.authType}
                          onChange={(e) =>
                            set("authType", e.target.value as Input["authType"])
                          }
                        >
                          {httpAuthTypes.map((type) => (
                            <option key={type} value={type}>
                              {t(type)}
                            </option>
                          ))}
                        </select>
                      </label>
                      {input.authType === "http_basic" && (
                        <label>
                          {t("http_username")}
                          <input
                            required
                            autoComplete="off"
                            maxLength={200}
                            value={input.email}
                            onChange={(e) => set("email", e.target.value)}
                          />
                        </label>
                      )}
                      {input.authType === "http_header" && (
                        <label>
                          {t("http_header_name")}
                          <input
                            required
                            autoComplete="off"
                            maxLength={128}
                            placeholder="X-API-Key"
                            value={input.clientId}
                            onChange={(e) => set("clientId", e.target.value)}
                          />
                        </label>
                      )}
                      <label>
                        {t("http_secret")}
                        <input
                          type="password"
                          autoComplete="new-password"
                          required={!selected}
                          maxLength={4096}
                          value={input.token}
                          onChange={(e) => set("token", e.target.value)}
                        />
                      </label>
                    </>
                  ) : (
                    <>
                      {kind === "jira_cloud" && !jiraApp && (
                        <label>
                          {t("auth_type")}
                          <select
                            value={input.authType}
                            onChange={(e) =>
                              set(
                                "authType",
                                e.target.value as Input["authType"],
                              )
                            }
                          >
                            {authTypes.map((type) => (
                              <option key={type} value={type}>
                                {t(type)}
                              </option>
                            ))}
                          </select>
                        </label>
                      )}
                      {kind === "gmail" ? (
                        selected?.email && (
                          <p className="hint">
                            {t("gmail_account", { email: selected.email })}
                          </p>
                        )
                      ) : kind === "jira_dc" ? (
                        <label>
                          {t("jira_dc_site")}
                          <input
                            type="url"
                            required
                            placeholder="https://jira.example.com"
                            value={input.site}
                            onChange={(e) => set("site", e.target.value)}
                          />
                        </label>
                      ) : jiraApp || input.authType === "api_token" ? (
                        <label>
                          {t("jira_site")}
                          <input
                            type="url"
                            required
                            readOnly={jiraApp && !!selected}
                              placeholder="https://example.atlassian.net"
                            value={input.site}
                            onChange={(e) => set("site", e.target.value)}
                          />
                        </label>
                      ) : (
                        <label>
                          {t("cloud_id")}
                          <input
                            required
                            value={input.cloudId}
                            onChange={(e) => set("cloudId", e.target.value)}
                          />
                        </label>
                      )}
                      {oauth(input) && kind !== "gmail" && !jiraApp && (
                        <>
                          <label>
                            {t("client_id")}
                            <input
                              required
                              autoComplete="off"
                              maxLength={128}
                              value={input.clientId}
                              onChange={(e) => set("clientId", e.target.value)}
                            />
                          </label>
                          <label>
                            {t("client_secret")}
                            <input
                              type="password"
                              autoComplete="new-password"
                              required={!selected}
                              maxLength={4096}
                              value={input.clientSecret}
                              onChange={(e) =>
                                set("clientSecret", e.target.value)
                              }
                            />
                          </label>
                        </>
                      )}
                      {(input.authType === "api_token" ||
                        input.authType === "scoped_token") && (
                        <label>
                          {t("email")}
                          <input
                            type="email"
                            autoComplete="off"
                            required
                            value={input.email}
                            onChange={(e) => set("email", e.target.value)}
                          />
                        </label>
                      )}
                      {!oauth(input) && (
                        <label>
                          {t("jira_token")}
                          <input
                            type="password"
                            autoComplete="new-password"
                            required={!selected}
                            maxLength={4096}
                            value={input.token}
                            onChange={(e) => set("token", e.target.value)}
                          />
                        </label>
                      )}
                    </>
                  )}
                  {selected && kind !== "gmail" && !jiraApp && (
                    <small>{t("keep_token")}</small>
                  )}
                  <div className="actions">
                    <button className="primary" disabled={jiraApp && !jiraAvailable}>
                      {t("save_connection")}
                    </button>
                  </div>
                </fieldset>
              </form>}
              {selected && (
                <div className="connectionActions connectionManage">
                  {selected.authType === "oauth_authorization_code" && (
                    <button
                      className="primary"
                      disabled={busy || (jiraApp && !jiraAvailable)}
                      onClick={authorize}
                    >
                      <KeyRound size={15} />
                      {t(
                        selected.status === "CONNECTED"
                          ? "reauthorize_connection"
                          : "authorize_connection",
                      )}
                    </button>
                  )}
                  <button className="secondary" disabled={busy} onClick={check}>
                    {t("test_connection")}
                  </button>
                  {selected.connector === "jira" && (
                    <button
                      className="secondary"
                      disabled={busy}
                      onClick={refresh}
                    >
                      {t("refresh_projects")}
                    </button>
                  )}
                  {remove ? (
                    <button
                      className="secondary"
                      disabled={busy}
                      onClick={deleteConnection}
                    >
                      {t("confirm_delete")}
                    </button>
                  ) : (
                    <button
                      className="secondary destructive"
                      disabled={busy}
                      onClick={() => setRemove(true)}
                    >
                      {t("delete_connection")}
                    </button>
                  )}
                </div>
              )}
              {projects !== null && (() => {
                const items = (
                  projects as {
                    values?: {
                      id?: string;
                      key?: string;
                      name?: string;
                      projectTypeKey?: string;
                      style?: string;
                    }[];
                  }
                )?.values;
                if (Array.isArray(items)) {
                  return (
                    <div className="tableWrap">
                      <table>
                        <thead>
                          <tr>
                            <th>{t("jira_project_key")}</th>
                            <th>{t("jira_project_name")}</th>
                            <th>{t("jira_project_type")}</th>
                            <th>{t("jira_project_style")}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {items.map((p, i) => (
                            <tr key={p.id ?? p.key ?? i}>
                              <td>
                                <code>{p.key ?? "—"}</code>
                              </td>
                              <td>{p.name ?? "—"}</td>
                              <td>{p.projectTypeKey ?? "—"}</td>
                              <td>{p.style ?? "—"}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  );
                }
                return (
                  <pre className="jiraResult">
                    {JSON.stringify(projects, null, 2)}
                  </pre>
                );
              })()}
            </section>
          )}
        </div>
      )}
    </>
  );
}
