import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, Download, RefreshCw } from "lucide-react";
import { ApiError, request, type Identity } from "./api/client";
import type { components } from "./api/schema";
import i18n from "./locale";

type Inventory = components["schemas"]["AgentInventory"];
type Setup = { name: string; token: string; tokenHash: string; tasks: string[] };
const platforms = [
  ["windows", "Windows"],
  ["linux", "Linux"],
  ["darwin", "macOS"],
] as const;
const hex = (bytes: Uint8Array) =>
  Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");

export function Agents({
  lang,
  identity,
  back,
}: {
  lang: string;
  identity: Identity;
  back: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const [inventory, setInventory] = useState<Inventory>();
  const [setup, setSetup] = useState<Setup>();
  const [name, setName] = useState("");
  const [taskText, setTaskText] = useState("version-check");
  const [platform, setPlatform] = useState<(typeof platforms)[number][0]>("windows");
  const [arch, setArch] = useState<"amd64" | "arm64">("amd64");
  const [busy, setBusy] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [error, setError] = useState("");
  const admin = identity.role === "Administrator";
  const origin = window.location.origin;
  const secure = window.location.protocol === "https:";
  const selectedFile = `brightflow-agent-${platform}-${arch}${platform === "windows" ? ".exe" : ""}`;

  function errorCode(e: unknown) {
    const code = e instanceof ApiError ? e.message : "failed";
    return i18n.exists(code) ? code : "failed";
  }

  async function load() {
    try {
      setInventory(await request<Inventory>("agents"));
      setLoadError("");
    } catch (e) {
      setLoadError(errorCode(e));
    }
  }

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 15000);
    return () => window.clearInterval(timer);
  }, []);

  async function prepare(e: FormEvent) {
    e.preventDefault();
    setError("");
    if (!secure || !window.crypto.subtle) {
      setError("agent_https_required");
      return;
    }
    setBusy(true);
    try {
      const agentName = name.trim();
      const tasks = [...new Set(taskText.split(",").map((task) => task.trim()).filter(Boolean))];
      if (tasks.length === 0 || tasks.length > 32 || tasks.some((task) => !/^[a-z][a-z0-9-]{0,62}$/.test(task))) {
        setError("invalid_agent");
        return;
      }
      const token = hex(crypto.getRandomValues(new Uint8Array(32)));
      const tokenHash = hex(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(token))));
      if (inventory?.mode === "managed") {
        await request("agents", "POST", { name: agentName, tokenHash, tasks });
        void load();
      }
      setSetup({ name: agentName, token, tokenHash, tasks });
    } catch (e) {
      setError(errorCode(e));
    } finally {
      setBusy(false);
    }
  }

  function downloadConfig() {
    if (!setup) return;
    const config = { name: setup.name, masterUrl: origin, token: setup.token };
    const url = URL.createObjectURL(new Blob([JSON.stringify(config, null, 2)], { type: "application/json" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = "brightflow-agent.json";
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  async function revoke(agent: string) {
    if (!window.confirm(t("agent_revoke_confirm", { name: agent }))) return;
    setBusy(true);
    setError("");
    try {
      await request(`agents/${encodeURIComponent(agent)}`, "DELETE");
      if (setup?.name === agent) setSetup(undefined);
      await load();
    } catch (e) {
      setError(errorCode(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <button className="secondary" onClick={back}><ArrowLeft size={15} /> {t("overview")}</button>
      <h1>{t("agents")}</h1>
      <p className="sub">{t("agents_sub")}</p>
      {loadError && <p role="alert" className="error">{t(loadError)}</p>}
      {error && <p role="alert" className="error">{t(error)}</p>}

      <section className="panel">
        <div className="connectionHeader">
          <h2>{t("agents_connected")}</h2>
          <button className="secondary" onClick={() => void load()}><RefreshCw size={14} /> {t("refresh")}</button>
        </div>
        {!inventory ? <p className="hint">{t("loading")}</p> :
          inventory.items.length === 0 ? <p className="hint">{t("agents_empty")}</p> :
            <ul className="agentsList">
              {inventory.items.map((item) => (
                <li key={item.name}>
                  <div className="connectionHeader">
                    <strong>{item.name}</strong>
                    <span className={`status ${item.online ? "ok" : "warning"}`}>
                      {t(item.online ? "agent_online" : item.lastSeen ? "agent_disconnected" : "agent_never_connected")}
                    </span>
                    {admin && inventory.mode === "managed" &&
                      <button className="secondary" disabled={busy} aria-label={t("agent_revoke_named", { name: item.name })} onClick={() => void revoke(item.name)}>{t("agent_revoke")}</button>}
                  </div>
                  <p className="hint">
                    {item.platform && <>{platforms.find(([value]) => value === item.platform)?.[1]} · {item.architecture} · </>}
                    {item.lastSeen ? t("agent_last_contact", { time: new Date(item.lastSeen).toLocaleString(lang) }) : t("agent_no_contact")}
                  </p>
                  <p className="hint">{t("agent_tasks")}: {item.tasks.join(", ")}</p>
                </li>
              ))}
            </ul>}
      </section>

      <section className="panel">
        <h2>{t("agents_install")}</h2>
        <p className="hint">{t("agent_download_shared")}</p>
        <div className="agentChoices">
          <label>{t("agent_platform")}
            <select value={platform} onChange={(e) => setPlatform(e.target.value as typeof platform)}>
              {platforms.map(([value, label]) => <option value={value} key={value}>{label}</option>)}
            </select>
          </label>
          <label>{t("agent_architecture")}
            <select value={arch} onChange={(e) => setArch(e.target.value as typeof arch)}>
              <option value="amd64">x64 (Intel / AMD)</option>
              <option value="arm64">{platform === "darwin" ? "ARM64 (Apple Silicon)" : "ARM64"}</option>
            </select>
          </label>
        </div>
        {inventory?.downloads.some((file) => file.platform === platform && file.architecture === arch)
          ? <p><a href={`/api/v1/agents/downloads/${selectedFile}`} download><Download size={15} /> {t("agent_download", { arch: arch === "amd64" ? "x64" : "ARM64" })}</a></p>
          : inventory && <p className="hint">{t("agent_download_unavailable")}</p>}
        {inventory?.checksums && <p><a href="/api/v1/agents/downloads/SHA256SUMS" download>SHA256SUMS</a></p>}
        <p className="hint">{t("agent_put_files_together")}</p>
        <pre className="agentCode">{platform === "windows"
          ? `.\\${selectedFile} .\\brightflow-agent.json`
          : `chmod 600 ./brightflow-agent.json\nchmod +x ./${selectedFile}\n./${selectedFile} ./brightflow-agent.json`}</pre>
        <p className="hint">{t("agent_outbound", { origin })}</p>
      </section>

      {inventory && <section className="panel">
        <h2>{t("agents_connect")}</h2>
        <p className="hint">{t(inventory.mode === "managed" ? "agent_managed_guide" : inventory.mode === "registry" ? "agent_registry_guide" : "agent_disabled_guide")}</p>
        {!secure && <p className="hint">{t("agent_https_required")}</p>}
        {inventory.mode !== "disabled" && !admin && <p className="hint">{t("agent_admin_required")}</p>}
        {admin && inventory.mode !== "disabled" && !setup &&
          <form className="agentChoices" onSubmit={(e) => void prepare(e)}>
            <label>{t("field_agent")} <input value={name} required pattern="[a-z][a-z0-9\\-]{0,62}" maxLength={63} onChange={(e) => setName(e.target.value)} /></label>
            <label>{t("agent_tasks")} <input value={taskText} required maxLength={2079} onChange={(e) => setTaskText(e.target.value)} /></label>
            <button disabled={busy || !secure}>{t(inventory.mode === "managed" ? "agent_register" : "agent_prepare_config")}</button>
          </form>}
        {admin && setup && <>
          <p className="hint">{t("agent_config_private")}</p>
          <div className="connectionActions">
            <button onClick={downloadConfig}><Download size={15} /> {t("agent_download_config")}</button>
            <button className="secondary" onClick={() => setSetup(undefined)}>{t("agent_done")}</button>
          </div>
          {inventory.mode === "registry" && <>
            <p className="hint">{t("agent_registry_snippet")}</p>
            <pre className="agentCode">{JSON.stringify({
              [setup.name]: { workspace: identity.workspaceId, tokenSha256: setup.tokenHash, tasks: setup.tasks },
            }, null, 2)}</pre>
          </>}
        </>}
        <p className="hint">{t("agent_task_allowlist")}</p>
      </section>}
    </>
  );
}
