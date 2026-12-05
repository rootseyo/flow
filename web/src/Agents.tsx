import { useCallback, useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, Copy, Download, Play, RefreshCw, Terminal } from "lucide-react";
import { ApiError, request, type Identity } from "./api/client";
import type { components } from "./api/schema";
import i18n from "./locale";

type Inventory = components["schemas"]["AgentInventory"];
type AgentStatus = components["schemas"]["AgentStatus"];
type AgentRun = components["schemas"]["AgentRun"];
type Platform = "windows" | "linux" | "darwin";
type Setup = {
  name: string;
  token: string;
  tokenHash: string;
  tasks: string[];
  platform: Platform;
  commands: boolean;
};
const platforms: [Platform, string][] = [
  ["linux", "Linux"],
  ["darwin", "macOS"],
  ["windows", "Windows"],
];
const platformName = (value: string) =>
  platforms.find(([key]) => key === value)?.[1] ?? value;
const hex = (bytes: Uint8Array) =>
  Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
const active = (run: AgentRun) => run.state === "queued" || run.state === "running";

/** Turns typed text into a valid agent name: "Seans MacBook_Pro" becomes "seans-macbook-pro". */
export function agentName(value: string) {
  return value
    .toLowerCase()
    .replace(/[\s_.]+/g, "-")
    .replace(/[^a-z0-9-]/g, "")
    .replace(/^[^a-z]+/, "")
    .slice(0, 63);
}

/** The one-line command that downloads the agent and installs it as a service. */
export function installCommand(
  platform: Platform,
  origin: string,
  name: string,
  token: string,
  commands: boolean,
) {
  if (platform === "windows") {
    return `& ([scriptblock]::Create((irm ${origin}/api/agent/v1/install.ps1))) -Url ${origin} -Name ${name} -Token ${token}${commands ? " -AllowCommands" : ""}`;
  }
  const sudo = platform === "linux" ? "sudo " : "";
  return `curl -fsSL ${origin}/api/agent/v1/install.sh | ${sudo}sh -s -- --url ${origin} --name ${name} --token ${token}${commands ? " --allow-commands" : ""}`;
}

export function uninstallCommand(platform: Platform, origin: string) {
  if (platform === "windows") {
    return `& ([scriptblock]::Create((irm ${origin}/api/agent/v1/install.ps1))) -Uninstall`;
  }
  return `curl -fsSL ${origin}/api/agent/v1/install.sh | ${platform === "linux" ? "sudo " : ""}sh -s -- --uninstall`;
}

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
  const [platform, setPlatform] = useState<Platform>("linux");
  const [allowCommands, setAllowCommands] = useState(true);
  const [taskText, setTaskText] = useState("version-check");
  const [manualArch, setManualArch] = useState<"amd64" | "arm64">("amd64");
  const [selected, setSelected] = useState<string>();
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState("");
  const [loadError, setLoadError] = useState("");
  const [error, setError] = useState("");
  const admin = identity.role === "Administrator";
  const origin = window.location.origin;
  const secure = window.location.protocol === "https:";
  const manualFile = `brightflow-agent-${platform}-${manualArch}${platform === "windows" ? ".exe" : ""}`;

  function errorCode(e: unknown) {
    const code = e instanceof ApiError ? e.message : "failed";
    return i18n.exists(code) ? code : "failed";
  }

  const load = useCallback(async () => {
    try {
      setInventory(await request<Inventory>("agents"));
      setLoadError("");
    } catch (e) {
      setLoadError(errorCode(e));
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 15000);
    return () => window.clearInterval(timer);
  }, [load]);

  async function copyLater(text: Promise<string>) {
    try {
      if (typeof ClipboardItem !== "undefined" && navigator.clipboard?.write) {
        await navigator.clipboard.write([
          new ClipboardItem({ "text/plain": text.then((value) => new Blob([value], { type: "text/plain" })) }),
        ]);
      } else {
        await navigator.clipboard.writeText(await text);
      }
      return true;
    } catch {
      // The command stays on screen with its own copy button.
      return false;
    }
  }

  async function copy(text: string, key: string) {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(key);
      window.setTimeout(() => setCopied(""), 2000);
    } catch {
      setError("agent_copy_failed");
    }
  }

  async function prepare(e: FormEvent) {
    e.preventDefault();
    setError("");
    if (!secure || !window.crypto.subtle) {
      setError("agent_https_required");
      return;
    }
    const agentName = name.trim();
    const tasks = [...new Set(taskText.split(",").map((task) => task.trim()).filter(Boolean))];
    if (
      !/^[a-z][a-z0-9-]{0,62}$/.test(agentName) ||
      tasks.length === 0 || tasks.length > 32 ||
      tasks.some((task) => !/^[a-z][a-z0-9-]{0,62}$/.test(task))
    ) {
      setError("invalid_agent");
      return;
    }
    setBusy(true);
    // The credential never leaves the browser; the server stores its hash.
    const token = hex(crypto.getRandomValues(new Uint8Array(32)));
    const registered = (async () => {
      const tokenHash = hex(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(token))));
      if (inventory?.mode === "managed") {
        await request("agents", "POST", { name: agentName, tokenHash, tasks });
      }
      return tokenHash;
    })();
    const text = registered.then(() => installCommand(platform, origin, agentName, token, allowCommands));
    // Start the copy while the click still counts as a user gesture; the
    // command becomes available once the registration succeeds.
    const copiedCommand = copyLater(text);
    try {
      const tokenHash = await registered;
      void load();
      setSetup({ name: agentName, token, tokenHash, tasks, platform, commands: allowCommands });
      setName("");
      if (await copiedCommand) {
        setCopied("install");
        window.setTimeout(() => setCopied(""), 3000);
      }
    } catch (e) {
      setError(errorCode(e));
    } finally {
      setBusy(false);
    }
  }

  function downloadConfig() {
    if (!setup) return;
    const config = { name: setup.name, masterUrl: origin, token: setup.token, allowCommands: setup.commands };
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
      if (selected === agent) setSelected(undefined);
      await load();
    } catch (e) {
      setError(errorCode(e));
    } finally {
      setBusy(false);
    }
  }

  const selectedAgent = inventory?.items.find((item) => item.name === selected);
  const command = setup && installCommand(setup.platform, origin, setup.name, setup.token, setup.commands);

  const preview = inventory && (
    <div className="agentSetup">
      <h3>{t("agent_install_command")}</h3>
      <p className="hint">{t(`agent_install_where_${platform}`)}</p>
      <div className="agentCommand">
        <pre className="agentCode" aria-label={t("agent_install_preview")}>
          {installCommand(platform, origin, name.trim() || "<name>", "<token>", allowCommands)}
        </pre>
        {admin && <button disabled={busy || !secure}>
          <Copy size={14} /> {t(inventory.mode === "managed" ? "agent_register_copy" : "agent_prepare_copy")}
        </button>}
      </div>
      <p className="hint">{t(admin ? "agent_install_preview_hint" : "agent_admin_required")}</p>
    </div>
  );

  const addPanel = inventory && (
      <section className="panel">
        <h2>{t("agents_add")}</h2>
        <p className="hint">{t(inventory.mode === "managed" ? "agent_add_guide" : inventory.mode === "registry" ? "agent_registry_guide" : "agent_disabled_guide")}</p>
        {!secure && inventory.mode !== "disabled" && <p className="hint">{t("agent_https_required")}</p>}
        {inventory.mode !== "disabled" && !admin && <p className="hint">{t("agent_admin_required")}</p>}
        <div className="agentChoices">
          <label>{t("agent_platform")}
            <select value={platform} disabled={!!setup} onChange={(e) => setPlatform(e.target.value as Platform)}>
              {platforms.map(([value, label]) => <option value={value} key={value}>{label}</option>)}
            </select>
          </label>
        </div>
        {admin && inventory.mode !== "disabled" && !setup &&
          <form className="agentForm" onSubmit={(e) => void prepare(e)}>
            <div className="agentChoices">
              <label>{t("field_agent")}
                <input value={name} required pattern="[a-z][a-z0-9\-]{0,62}" maxLength={63} placeholder="build-01"
                  title={t("agent_name_rule")} aria-describedby="agent-name-rule"
                  onChange={(e) => setName(agentName(e.target.value))} />
              </label>
              <small id="agent-name-rule" className="hint">{t("agent_name_rule")}</small>
            </div>
            <label className="checkOption">
              <input type="checkbox" className="check" checked={allowCommands} onChange={(e) => setAllowCommands(e.target.checked)} />
              {t("agent_allow_commands")}
            </label>
            <p className="hint">{t("agent_allow_commands_help")}</p>
            <details>
              <summary>{t("agent_advanced")}</summary>
              <label>{t("agent_tasks")} <input value={taskText} required maxLength={2079} onChange={(e) => setTaskText(e.target.value)} /></label>
              <p className="hint">{t("agent_task_allowlist")}</p>
            </details>
            {preview}
          </form>}
        {!admin && !setup && inventory.mode !== "disabled" && preview}
        {admin && setup && command && <div className="agentSetup">
          <h3>{t("agent_install_title", { name: setup.name, platform: platformName(setup.platform) })}</h3>
          {copied === "install" && <p role="status" className="notice">{t("agent_copied_registered")}</p>}
          <p className="hint">{t(`agent_install_where_${setup.platform}`)}</p>
          <div className="agentCommand">
            <pre className="agentCode" aria-label={t("agent_install_command")}>{command}</pre>
            <button className="secondary" onClick={() => void copy(command, "install")}>
              <Copy size={14} /> {t(copied === "install" ? "agent_copied" : "agent_copy")}
            </button>
          </div>
          <p className="hint">{t("agent_install_secret")}</p>
          <p className="hint">{t(`agent_install_result_${setup.platform}`)}</p>
          {inventory.mode === "registry" && <>
            <p className="hint">{t("agent_registry_snippet")}</p>
            <pre className="agentCode">{JSON.stringify({
              [setup.name]: { workspace: identity.workspaceId, tokenSha256: setup.tokenHash, tasks: setup.tasks },
            }, null, 2)}</pre>
          </>}
          <div className="connectionActions">
            <button className="secondary" onClick={downloadConfig}><Download size={15} /> {t("agent_download_config")}</button>
            <button onClick={() => setSetup(undefined)}>{t("agent_done")}</button>
          </div>
        </div>}
        <p className="hint">{t("agent_outbound", { origin })}</p>
        <details>
          <summary>{t("agents_manage")}</summary>
          <p className="hint">{t("agent_uninstall")}</p>
          <pre className="agentCode">{uninstallCommand(platform, origin)}</pre>
        </details>
        <details>
          <summary>{t("agent_manual")}</summary>
          <p className="hint">{t("agent_download_shared")}</p>
          <div className="agentChoices">
            <label>{t("agent_architecture")}
              <select value={manualArch} onChange={(e) => setManualArch(e.target.value as typeof manualArch)}>
                <option value="amd64">x64 (Intel / AMD)</option>
                <option value="arm64">{platform === "darwin" ? "ARM64 (Apple Silicon)" : "ARM64"}</option>
              </select>
            </label>
          </div>
          {inventory?.downloads.some((file) => file.platform === platform && file.architecture === manualArch)
            ? <p><a href={`/api/v1/agents/downloads/${manualFile}`} download><Download size={15} /> {t("agent_download", { arch: manualArch === "amd64" ? "x64" : "ARM64" })}</a></p>
            : inventory && <p className="hint">{t("agent_download_unavailable")}</p>}
          {inventory?.checksums && <p><a href="/api/v1/agents/downloads/SHA256SUMS" download>SHA256SUMS</a></p>}
          <p className="hint">{t("agent_put_files")}</p>
          <pre className="agentCode">{platform === "windows"
            ? `.\\${manualFile} .\\brightflow-agent.json`
            : `chmod 600 ./brightflow-agent.json\nchmod +x ./${manualFile}\n./${manualFile} ./brightflow-agent.json`}</pre>
        </details>
      </section>
  );

  return (
    <>
      <button className="secondary" onClick={back}><ArrowLeft size={15} /> {t("overview")}</button>
      <h1>{t("agents")}</h1>
      <p className="sub">{t("agents_sub")}</p>
      {loadError && <p role="alert" className="error">{t(loadError)}</p>}
      {error && <p role="alert" className="error">{t(error)}</p>}
      {/* Without agents, adding one is the first thing to do. */}
      {inventory?.items.length === 0 && addPanel}

      <section className="panel">
        <div className="connectionHeader">
          <h2>{t("agents_connected")}</h2>
          <button className="secondary" onClick={() => void load()}><RefreshCw size={14} /> {t("refresh")}</button>
        </div>
        {!inventory ? <p className="hint">{t("loading")}</p> :
          inventory.items.length === 0 ? <p className="hint">{t("agents_empty")}</p> :
            <ul className="agentsList">
              {inventory.items.map((item) => (
                <li key={item.name} className={selected === item.name ? "selected" : undefined}>
                  <div className="connectionHeader">
                    <strong>{item.name}</strong>
                    <span className={`status ${item.online ? "ok" : "warning"}`}>
                      {t(item.online ? "agent_online" : item.lastSeen ? "agent_disconnected" : "agent_never_connected")}
                    </span>
                    {item.lastSeen && <span className={`status ${item.commands ? "ok" : "muted"}`}>
                      {t(item.commands ? "agent_commands_on" : "agent_commands_off")}
                    </span>}
                    <span className="spacer" />
                    {admin && <button className="secondary" aria-label={t("agent_open_named", { name: item.name })}
                      onClick={() => setSelected(selected === item.name ? undefined : item.name)}>
                      <Terminal size={14} /> {t("agent_runs")}
                    </button>}
                    {admin && inventory.mode === "managed" &&
                      <button className="secondary" disabled={busy} aria-label={t("agent_revoke_named", { name: item.name })} onClick={() => void revoke(item.name)}>{t("agent_revoke")}</button>}
                  </div>
                  <p className="hint">
                    {item.platform && <>{platformName(item.platform)}{item.architecture && <> · {item.architecture === "amd64" ? "x64" : "ARM64"}</>} · </>}
                    {item.version && <>v{item.version} · </>}
                    {item.lastSeen ? t("agent_last_contact", { time: new Date(item.lastSeen).toLocaleString(lang) }) : t("agent_no_contact")}
                  </p>
                  <p className="hint">{t("agent_tasks_list")}: {item.tasks.join(", ")}</p>
                </li>
              ))}
            </ul>}
      </section>

      {admin && selectedAgent && <AgentConsole key={selectedAgent.name} agent={selectedAgent} lang={lang} />}

      {inventory?.items.length !== 0 && addPanel}
    </>
  );
}

function AgentConsole({ agent, lang }: { agent: AgentStatus; lang: string }) {
  const t = i18n.getFixedT(lang);
  const [runs, setRuns] = useState<AgentRun[]>();
  const [command, setCommand] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const path = `agents/${encodeURIComponent(agent.name)}/runs`;

  const load = useCallback(async () => {
    try {
      setRuns((await request<{ items: AgentRun[] }>(path)).items);
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(code) ? code : "failed");
    }
  }, [path]);

  const running = runs?.some(active) ?? false;
  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), running ? 2000 : 15000);
    return () => window.clearInterval(timer);
  }, [load, running]);

  async function run(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    try {
      await request(path, "POST", { command });
      await load();
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(code) ? code : "failed");
    } finally {
      setBusy(false);
    }
  }

  const ready = agent.online && agent.commands;
  const shell = agent.platform === "windows" ? "PowerShell" : "sh";
  return (
    <section className="panel" aria-label={t("agent_console_named", { name: agent.name })}>
      <h2>{t("agent_console_title", { name: agent.name })}</h2>
      {!agent.online
        ? <p className="hint">{t("agent_console_offline")}</p>
        : !agent.commands && <p className="hint">{t("agent_console_disabled")}</p>}
      {error && <p role="alert" className="error">{t(error)}</p>}
      <form className="agentRun" onSubmit={(e) => void run(e)}>
        <label htmlFor="agent-command">{t("agent_command_label", { shell })}</label>
        <textarea id="agent-command" className="code" rows={3} spellCheck={false} maxLength={4096}
          value={command} disabled={!ready} placeholder={agent.platform === "windows" ? "Get-ComputerInfo | Select-Object OsName" : "uname -a"}
          onChange={(e) => setCommand(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) e.currentTarget.form?.requestSubmit();
          }} />
        <div className="connectionActions">
          <button disabled={!ready || busy || command.trim() === ""}><Play size={14} /> {t("agent_run")}</button>
          <span className="hint">{t("agent_run_limits")}</span>
        </div>
      </form>
      <h3>{t("agent_recent_runs")}</h3>
      {!runs ? <p className="hint">{t("loading")}</p> : runs.length === 0 ? <p className="hint">{t("agent_no_runs")}</p> :
        <ul className="agentRuns">
          {runs.map((item) => (
            <li key={item.id}>
              <div className="connectionHeader">
                <code>{item.command ?? item.task}</code>
                <span className={`status ${item.state === "succeeded" ? "ok" : active(item) ? "muted" : "warning"}`}>
                  {t(`agent_run_${item.state}`)}{item.exitCode !== null && item.state !== "succeeded" ? ` (${item.exitCode})` : ""}
                </span>
              </div>
              <p className="hint">
                {t(item.workflow ? "agent_run_from_workflow" : "agent_run_from_console")} · {new Date(item.requestedAt).toLocaleString(lang)}
                {item.startedAt && item.finishedAt && <> · {t("agent_run_duration", { seconds: Math.max(0, Math.round((Date.parse(item.finishedAt) - Date.parse(item.startedAt)) / 100) / 10) })}</>}
              </p>
              {item.output !== "" && <pre className="agentOutput">{item.output}</pre>}
            </li>
          ))}
        </ul>}
    </section>
  );
}
