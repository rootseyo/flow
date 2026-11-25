import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, Plug } from "lucide-react";
import type { components, operations } from "./api/schema";
import { ApiError, request } from "./api/client";
import i18n from "./locale";

type Connection = components["schemas"]["Connection"];
type Input = components["schemas"]["ConnectionInput"];
type Page =
  operations["listConnections"]["responses"][200]["content"]["application/json"];
type TestResult =
  operations["testConnection"]["responses"][200]["content"]["application/json"];
const empty = (): Input => ({
  name: "",
  authType: "oauth_client_credentials",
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
const oauth = (input: Input) => input.authType === "oauth_client_credentials";

export function Connections({
  lang,
  back,
}: {
  lang: string;
  back: () => void;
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
    void run(load);
  }, []);
  function select(connection: Connection | null) {
    setSelected(connection);
    setInput(
      connection
        ? {
            name: connection.name,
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
        : empty(),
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
    const body: Input = {
      ...input,
      site: input.authType === "api_token" ? input.site : "",
      cloudId: input.authType === "api_token" ? "" : input.cloudId,
      email:
        input.authType === "api_token" || input.authType === "scoped_token"
          ? input.email
          : "",
      clientId: oauth(input) ? input.clientId : "",
      clientSecret: oauth(input) ? input.clientSecret : "",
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
  function check() {
    if (!selected) return;
    void run(async () => {
      const result = await request<TestResult>(
        "connections/" + selected.id + "/test",
        "POST",
      );
      setMessage(
        t("jira_test_pass", { name: result.displayName || result.accountId }),
      );
      setSelected(await request<Connection>("connections/" + selected.id));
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
              <h2>{t("connections")}</h2>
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
            {list.items.map((item) => (
              <button
                className="connectionRow"
                key={item.id}
                disabled={busy}
                aria-pressed={selected?.id === item.id}
                onClick={() => select(item)}
              >
                <strong>{item.name}</strong>
                <span>
                  {t(item.authType)} ·{" "}
                  <span className={"status " + item.status}>
                    {t("status_" + item.status)}
                  </span>
                </span>
              </button>
            ))}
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
                  {selected.accountTimeZone && (
                    <div>
                      <dt>{t("account_time_zone")}</dt>
                      <dd>{selected.accountTimeZone}</dd>
                    </div>
                  )}
                </dl>
              )}
              {oauth(input) ? (
                <p className="notice">{t("oauth_pending_notice")}</p>
              ) : (
                <p className="notice warning">{t("internal_only_notice")}</p>
              )}
              <form onSubmit={save}>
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
                  <label>
                    {t("auth_type")}
                    <select
                      value={input.authType}
                      onChange={(e) =>
                        set("authType", e.target.value as Input["authType"])
                      }
                    >
                      {authTypes.map((type) => (
                        <option key={type} value={type}>
                          {t(type)}
                        </option>
                      ))}
                    </select>
                  </label>
                  {input.authType === "api_token" ? (
                    <label>
                      {t("jira_site")}
                      <input
                        type="url"
                        required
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
                  {oauth(input) && (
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
                          onChange={(e) => set("clientSecret", e.target.value)}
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
                  {selected && <small>{t("keep_token")}</small>}
                  <div className="actions">
                    <button className="primary">{t("save_connection")}</button>
                  </div>
                </fieldset>
              </form>
              {selected && (
                <div className="connectionActions">
                  <button className="secondary" disabled={busy} onClick={check}>
                    {t("test_connection")}
                  </button>
                  <button
                    className="secondary"
                    disabled={busy}
                    onClick={refresh}
                  >
                    {t("refresh_projects")}
                  </button>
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
                      className="secondary"
                      disabled={busy}
                      onClick={() => setRemove(true)}
                    >
                      {t("delete_connection")}
                    </button>
                  )}
                </div>
              )}
              {projects !== null && (
                <pre className="jiraResult">
                  {JSON.stringify(projects, null, 2)}
                </pre>
              )}
            </section>
          )}
        </div>
      )}
    </>
  );
}
