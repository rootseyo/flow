import { useCallback, useEffect, useState, type FormEvent } from "react";
import { ArrowLeft, Bot, Copy, Download, KeyRound, Play, RefreshCw, Server, Sparkles, SquareTerminal, Square, ListChecks, Tags } from "lucide-react";
import { ApiError, request, type Identity } from "./api/client";
import type { components } from "./api/schema";
import i18n from "./locale";
import { approve, createPasskey, passkeysSupported, runPayload } from "./passkey";
import { useConfirm } from "./ConfirmDialog";
import { AIAgents } from "./AIAgents";

type Inventory = components["schemas"]["AgentInventory"];
type AgentStatus = components["schemas"]["AgentStatus"];
type AgentRun = components["schemas"]["AgentRun"];
type Signer = components["schemas"]["AgentSigner"];
type Platform = "windows" | "linux" | "darwin";
type Setup = {
  name: string;
  dir: string;
  /** The one-time install code, or for a static registry the agent's token. */
  code: string;
  credential: "code" | "token";
  tokenHash?: string;
  tasks: string[];
  platform: Platform;
  commands: boolean;
  reissued?: boolean;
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
const newToken = () => hex(crypto.getRandomValues(new Uint8Array(32)));
const sha256 = async (value: string) =>
  hex(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value))));
const active = (run: AgentRun) => run.state === "queued" || run.state === "running" || run.state === "cancelling";
const namePattern = /^[a-z][a-z0-9-]{0,62}$/;
/** Splits "linux, GPU" into ["linux", "gpu"]; invalid names are returned as typed. */
export const parseLabels = (text: string) =>
  [...new Set(text.split(/[,\s]+/).map((label) => label.trim().toLowerCase()).filter(Boolean))];

/** The browser's operating system, a likely default for the machine to install on. */
function browserPlatform(): Platform {
  const agent = navigator.userAgent;
  if (/Mac OS X|Macintosh/.test(agent)) return "darwin";
  if (/Windows/.test(agent)) return "windows";
  return "linux";
}

/** Turns typed text into a valid agent name: "Seans MacBook_Pro" becomes "seans-macbook-pro". */
export function agentName(value: string) {
  return value
    .toLowerCase()
    .replace(/[\s_.]+/g, "-")
    .replace(/[^a-z0-9-]/g, "")
    .replace(/^[^a-z]+/, "")
    .slice(0, 63);
}

/**
 * The one-line command that downloads the agent and installs it as a service.
 * Its code works once, within an hour; the script exchanges it for the
 * agent's credential, so shell history keeps only a used code.
 */
export function installCommand(
  platform: Platform,
  origin: string,
  name: string,
  code: string,
  commands: boolean,
  dir = "",
  signers: string[] = [],
  credential: "code" | "token" = "code",
) {
  // Agents run only commands approved by one of these passkeys.
  const pinned = commands ? signers : [];
  if (platform === "windows") {
    const flag = credential === "code" ? "-Code" : "-Token";
    return `& ([scriptblock]::Create((irm ${origin}/api/agent/v1/install.ps1))) -Url ${origin} -Name ${name} ${flag} ${code}${commands ? " -AllowCommands" : ""}${pinned.length ? ` -Signer ${pinned.join(",")}` : ""}`;
  }
  const sudo = platform === "linux" ? "sudo " : "";
  return `curl -fsSL ${origin}/api/agent/v1/install.sh | ${sudo}sh -s -- --url ${origin} --name ${name} --${credential} ${code}${commands ? " --allow-commands" : ""}${pinned.map((key) => ` --signer ${key}`).join("")}${dir ? ` --dir ${dir}` : ""}`;
}

export function uninstallCommand(platform: Platform, origin: string, dir = "") {
  if (platform === "windows") {
    return `& ([scriptblock]::Create((irm ${origin}/api/agent/v1/install.ps1))) -Uninstall`;
  }
  return `curl -fsSL ${origin}/api/agent/v1/install.sh | ${platform === "linux" ? "sudo " : ""}sh -s -- --uninstall${dir ? ` --dir ${dir}` : ""}`;
}

/** An install folder the installer accepts; "~/" is expanded by the user's shell. */
export const validInstallDir = (dir: string) => dir === "" || /^(~|\/)[A-Za-z0-9._/-]*$/.test(dir);

export function Agents({
  lang,
  identity,
  back,
  initialTab = "ai",
}: {
  lang: string;
  identity: Identity;
  back: () => void;
  initialTab?: "ai" | "machines";
}) {
  const t = i18n.getFixedT(lang);
  const [inventory, setInventory] = useState<Inventory>();
  const [setup, setSetup] = useState<Setup>();
  const [name, setName] = useState("");
  // The enrollment code is created in the browser and shown in the command
  // before registration; the server only ever receives its hash.
  const [code, setCode] = useState(newToken);
  const [labelText, setLabelText] = useState("");
  const [formError, setFormError] = useState("");
  const [platform, setPlatform] = useState<Platform>(browserPlatform);
  const [allowCommands, setAllowCommands] = useState(true);
  const [taskText, setTaskText] = useState("version-check");
  const [installDir, setInstallDir] = useState("");
  const dir = platform === "windows" ? "" : installDir.trim();
  const [manualArch, setManualArch] = useState<"amd64" | "arm64">("amd64");
  const [selected, setSelected] = useState<string>();
  const [editing, setEditing] = useState<string>();
  const [signers, setSigners] = useState<Signer[]>([]);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState("");
  const [loadError, setLoadError] = useState("");
  const [error, setError] = useState("");
  const [tab, setTab] = useState<"ai" | "machines">(initialTab);
  const [confirm, confirmDialog] = useConfirm();
  const admin = identity.role === "Administrator";
  // Hosted plans can reserve machine agents for premium workspaces.
  const locked = Boolean(inventory?.premium?.required && !inventory.premium.active);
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
      if (admin) setSigners((await request<{ items: Signer[] }>("agents/signers")).items);
      setLoadError("");
    } catch (e) {
      setLoadError(errorCode(e));
    }
  }, [admin]);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => void load(), 15000);
    return () => window.clearInterval(timer);
  }, [load]);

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
    setFormError("");
    if (!secure || !window.crypto.subtle) {
      setFormError("agent_https_required");
      return;
    }
    const agentName = name.trim();
    const tasks = [...new Set(taskText.split(",").map((task) => task.trim()).filter(Boolean))];
    const labels = parseLabels(labelText);
    if (
      !namePattern.test(agentName) ||
      tasks.length === 0 || tasks.length > 32 ||
      tasks.some((task) => !namePattern.test(task))
    ) {
      setFormError("invalid_agent");
      return;
    }
    if (labels.length > 16 || labels.some((label) => !namePattern.test(label))) {
      setFormError("agent_invalid_labels");
      return;
    }
    if (!validInstallDir(dir)) {
      setFormError("agent_invalid_dir");
      return;
    }
    if (allowCommands && inventory?.mode === "managed" && signers.length === 0) {
      setFormError("agent_signer_required");
      return;
    }
    // A static registry takes a token the agent keeps; managed agents get a
    // one-time install code and make their own key.
    const credential = inventory?.mode === "managed" ? "code" : "token";
    const text = installCommand(platform, origin, agentName, code, allowCommands, dir, signerKeys, credential);
    // Copy the command shown on screen right away, while the click still
    // counts as a user gesture, then register its code.
    const copied = navigator.clipboard?.writeText(text).then(() => true, () => false) ?? Promise.resolve(false);
    setBusy(true);
    try {
      const hash = await sha256(code);
      if (inventory?.mode === "managed") {
        await request("agents", "POST", { name: agentName, codeHash: hash, tasks, labels });
      }
      void load();
      setSetup({ name: agentName, dir, code, credential, tokenHash: credential === "token" ? hash : undefined, tasks, platform, commands: allowCommands });
      setName("");
      setLabelText("");
      setCode(newToken());
      if (await copied) {
        setCopied("install");
        window.setTimeout(() => setCopied(""), 4000);
      }
    } catch (e) {
      setFormError(errorCode(e));
    } finally {
      setBusy(false);
    }
  }

  /** Opens a new install command for an agent that is already registered. */
  async function reissue(item: AgentStatus) {
    if (!secure || !window.crypto.subtle) {
      setError("agent_https_required");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const fresh = newToken();
      await request(`agents/${encodeURIComponent(item.name)}/enrollment`, "POST", { codeHash: await sha256(fresh) });
      const target = (item.platform || platform) as Platform;
      setSetup({ name: item.name, dir: "", code: fresh, credential: "code", tasks: item.tasks, platform: target, commands: item.lastSeen ? item.commands : allowCommands, reissued: true });
      await load();
      window.setTimeout(() => document.getElementById("agent-setup")?.scrollIntoView?.({ behavior: "smooth", block: "start" }), 0);
    } catch (e) {
      setError(errorCode(e));
    } finally {
      setBusy(false);
    }
  }

  async function saveLabels(agent: string, text: string) {
    const labels = parseLabels(text);
    if (labels.length > 16 || labels.some((label) => !namePattern.test(label))) {
      setError("agent_invalid_labels");
      return false;
    }
    setError("");
    try {
      await request(`agents/${encodeURIComponent(agent)}/labels`, "PUT", { labels });
      await load();
      return true;
    } catch (e) {
      setError(errorCode(e));
      return false;
    }
  }

  async function saveTasks(agent: string, text: string) {
    const tasks = parseLabels(text);
    if (tasks.length === 0 || tasks.length > 32 || tasks.some((task) => !namePattern.test(task))) {
      setError("agent_invalid_tasks");
      return false;
    }
    setError("");
    try {
      await request(`agents/${encodeURIComponent(agent)}/tasks`, "PUT", { tasks });
      await load();
      return true;
    } catch (e) {
      setError(errorCode(e));
      return false;
    }
  }

  async function addSigner() {
    setError("");
    setBusy(true);
    try {
      const key = await createPasskey({ id: "", email: identity.email });
      const name = t("agent_signer_default_name", { email: identity.email, date: new Date().toLocaleDateString(lang) });
      await request("agents/signers", "POST", { name, ...key });
      await load();
    } catch (e) {
      setError(e instanceof ApiError ? errorCode(e) : e instanceof Error && i18n.exists(e.message) ? e.message : "agent_passkey_failed");
    } finally {
      setBusy(false);
    }
  }

  async function removeSigner(signer: Signer) {
    const ok = await confirm({
      title: t("agent_signer_remove_title"),
      body: t("agent_signer_remove_confirm", { name: signer.name }),
      confirmLabel: t("agent_signer_remove"),
      destructive: true,
    });
    if (!ok) return;
    setError("");
    try {
      await request(`agents/signers/${signer.id}`, "DELETE");
      await load();
    } catch (e) {
      setError(errorCode(e));
    }
  }

  function downloadConfig() {
    if (setup?.credential !== "token") return;
    const config = { name: setup.name, masterUrl: origin, token: setup.code, allowCommands: setup.commands };
    const url = URL.createObjectURL(new Blob([JSON.stringify(config, null, 2)], { type: "application/json" }));
    const link = document.createElement("a");
    link.href = url;
    link.download = "brightflow-agent.json";
    link.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  }

  async function revoke(agent: string) {
    const ok = await confirm({
      title: t("agent_revoke_title"),
      body: t("agent_revoke_confirm", { name: agent }),
      confirmLabel: t("agent_revoke"),
      destructive: true,
    });
    if (!ok) return;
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
  const signerKeys = signers.map((signer) => signer.publicKey);
  const mySigners = signers.filter((signer) => signer.mine).map((signer) => signer.credentialId);
  const command = setup && installCommand(setup.platform, origin, setup.name, setup.code, setup.commands, setup.dir, signerKeys, setup.credential);
  const online = inventory?.items.filter((item) => item.online).length ?? 0;
  const canRegister = admin && inventory?.mode !== "disabled";
  const platformOptions = platforms.map(([value, label]) => ({ value, label, detail: t(`agent_os_detail_${value}`) }));

  const signerPanel = (
    <div className="signers">
      <p className="hint">{t("agent_signers_help")}</p>
      {signers.length === 0
        ? <p className="notice muted">{t("agent_signer_required")}</p>
        : <ul className="signerList">
          {signers.map((signer) => (
            <li key={signer.id}>
              <KeyRound size={14} aria-hidden="true" />
              <span>{signer.name}{signer.owner && signer.owner !== identity.email ? ` · ${signer.owner}` : ""}</span>
              <button type="button" className="quiet danger" aria-label={t("agent_signer_remove_named", { name: signer.name })}
                onClick={() => void removeSigner(signer)}>{t("agent_signer_remove")}</button>
            </li>
          ))}
        </ul>}
      {passkeysSupported()
        ? <button type="button" className="secondary" disabled={busy || !secure} onClick={() => void addSigner()}>
          <KeyRound size={14} /> {t("agent_signer_add")}
        </button>
        : <p className="hint">{t("agent_passkey_unsupported")}</p>}
    </div>
  );

  const addPanel = inventory && (
    <section className="panel">
      <div className="panelIntro">
        <h2>{t("agents_add")}</h2>
        <p className="hint">{t(inventory.mode === "managed" ? "agent_add_guide" : inventory.mode === "registry" ? "agent_registry_guide" : "agent_disabled_guide")}</p>
      </div>
      {!secure && inventory.mode !== "disabled" && <p className="error">{t("agent_https_required")}</p>}
      {inventory.mode !== "disabled" && !admin && <p className="notice">{t("agent_admin_required")}</p>}

      {setup && command ? (
        <div className="agentResult" id="agent-setup">
          {copied === "install" && <p role="status" className="notice">{t("agent_copied_registered")}</p>}
          {setup.reissued && <p role="status" className="notice">{t("agent_reissued", { name: setup.name })}</p>}
          <h3>{t("agent_install_title", { name: setup.name, platform: platformName(setup.platform) })}</h3>
          {setup.reissued && <Segmented name="agent-setup-platform" label={t("agent_platform")} value={setup.platform}
            options={platformOptions} onChange={(value) => setSetup({ ...setup, platform: value })} />}
          <p className="hint">{t(`agent_install_where_${setup.platform}`)}</p>
          <Terminal prompt={setup.platform === "windows" ? "PS>" : "$"} label={t("agent_install_command")} text={command} />
          <div className="connectionActions">
            <button type="button" className="primary" onClick={() => void copy(command, "install")}>
              <Copy size={14} /> {t(copied === "install" ? "agent_copied" : "agent_copy")}
            </button>
            {setup.credential === "token" && <button type="button" className="secondary" onClick={downloadConfig}><Download size={15} /> {t("agent_download_config")}</button>}
            <button type="button" className="secondary" onClick={() => setSetup(undefined)}>{t("agent_done")}</button>
          </div>
          <p className="hint">{t("agent_install_secret")}</p>
          <p className="hint">{t(`agent_install_result_${setup.platform}`)}</p>
          {inventory.mode === "registry" && setup.tokenHash && <>
            <p className="hint">{t("agent_registry_snippet")}</p>
            <pre className="agentCode">{JSON.stringify({
              [setup.name]: { workspace: identity.workspaceId, tokenSha256: setup.tokenHash, tasks: setup.tasks },
            }, null, 2)}</pre>
          </>}
        </div>
      ) : inventory.mode !== "disabled" && (
        <form onSubmit={(e) => void prepare(e)}>
          <ol className="steps">
            <li>
              <h3>{t("agent_step_machine")}</h3>
              <Segmented name="agent-platform" label={t("agent_platform")} value={platform} options={platformOptions} onChange={setPlatform} />
            </li>
            <li>
              <h3><label htmlFor="agent-name">{t("field_agent")}</label></h3>
              <input id="agent-name" className="agentName" value={name} required disabled={!canRegister}
                pattern="[a-z][a-z0-9\-]{0,62}" maxLength={63} placeholder="build-01" autoComplete="off" spellCheck={false}
                title={t("agent_name_rule")} aria-describedby="agent-name-rule"
                onChange={(e) => setName(agentName(e.target.value))} />
              <p id="agent-name-rule" className="hint">{t("agent_name_rule")}</p>
            </li>
            <li>
              <h3>{t("agent_step_permission")}</h3>
              <label className={`toggleCard${allowCommands ? " on" : ""}`}>
                <input type="checkbox" className="check" checked={allowCommands} disabled={!canRegister} onChange={(e) => setAllowCommands(e.target.checked)} />
                <span>
                  <strong>{t("agent_allow_commands")}</strong>
                  <span className="hint">{t("agent_allow_commands_help")}</span>
                </span>
              </label>
              {allowCommands && inventory.mode === "managed" && admin && signerPanel}
              <details className="disclosure">
                <summary>{t("agent_advanced")}</summary>
                <label htmlFor="agent-tasks">{t("agent_tasks")}</label>
                <input id="agent-tasks" value={taskText} required maxLength={2079} disabled={!canRegister} onChange={(e) => setTaskText(e.target.value)} />
                <p className="hint">{t("agent_task_allowlist")}</p>
                {inventory.mode === "managed" && <>
                  <label htmlFor="agent-labels">{t("agent_labels")}</label>
                  <input id="agent-labels" value={labelText} disabled={!canRegister} placeholder="linux, build"
                    autoComplete="off" spellCheck={false} onChange={(e) => setLabelText(e.target.value)} />
                  <p className="hint">{t("agent_labels_help")}</p>
                </>}
                {platform !== "windows" && <>
                  <label htmlFor="agent-dir">{t("agent_install_dir")}</label>
                  <input id="agent-dir" className="agentName" value={installDir} disabled={!canRegister} placeholder="~/work/agent"
                    autoComplete="off" spellCheck={false} aria-invalid={!validInstallDir(installDir.trim())}
                    onChange={(e) => setInstallDir(e.target.value)} />
                  <p className="hint">{t("agent_install_dir_help")}</p>
                </>}
              </details>
            </li>
            <li>
              <h3>{t("agent_step_install")}</h3>
              <p className="hint">{t(`agent_install_where_${platform}`)}</p>
              <Terminal prompt={platform === "windows" ? "PS>" : "$"} label={t("agent_install_preview")}
                text={installCommand(platform, origin, name.trim() || "<name>", canRegister && secure ? code : inventory.mode === "managed" ? "<code>" : "<token>",
                  allowCommands, dir, signerKeys, inventory.mode === "managed" ? "code" : "token")} />
              {formError && <p role="alert" className="error">{t(formError)}{formError !== "agent_https_required" && formError !== "invalid_agent" ? ` ${t("agent_copied_unregistered")}` : ""}</p>}
              {canRegister && <div className="connectionActions">
                <button className="primary" disabled={busy || !secure || name.trim() === "" || (allowCommands && inventory.mode === "managed" && signers.length === 0)}>
                  <Copy size={14} /> {t(inventory.mode === "managed" ? "agent_register_copy" : "agent_prepare_copy")}
                </button>
              </div>}
              <p className="hint">{t(canRegister ? "agent_install_preview_hint" : "agent_admin_required")}</p>
            </li>
          </ol>
        </form>
      )}

      <p className="hint outbound">{t("agent_outbound", { origin })}</p>
      <details className="disclosure">
        <summary>{t("agents_manage")}</summary>
        <p className="hint">{t("agent_uninstall")}</p>
        <Terminal prompt={platform === "windows" ? "PS>" : "$"} label={t("agents_manage")} text={uninstallCommand(platform, origin, dir)} />
      </details>
      <details className="disclosure">
        <summary>{t("agent_manual")}</summary>
        <p className="hint">{t("agent_download_shared")}</p>
        <Segmented name="agent-arch" label={t("agent_architecture")} value={manualArch} onChange={setManualArch} options={[
          { value: "amd64", label: "x64", detail: "Intel / AMD" },
          { value: "arm64", label: "ARM64", detail: platform === "darwin" ? "Apple Silicon" : "ARM" },
        ]} />
        <div className="connectionActions">
          {inventory.downloads.some((file) => file.platform === platform && file.architecture === manualArch)
            ? <a className="secondary buttonLink" href={`/api/v1/agents/downloads/${manualFile}`} download><Download size={15} /> {t("agent_download", { arch: manualArch === "amd64" ? "x64" : "ARM64" })}</a>
            : <p className="hint">{t("agent_download_unavailable")}</p>}
          {inventory.checksums && <a className="secondary buttonLink" href="/api/v1/agents/downloads/SHA256SUMS" download>SHA256SUMS</a>}
        </div>
        <p className="hint">{t("agent_put_files")}</p>
        <Terminal prompt={platform === "windows" ? "PS>" : "$"} label={t("agent_manual")} text={inventory.mode !== "managed"
          ? platform === "windows"
            ? `.\\${manualFile} .\\brightflow-agent.json`
            : `chmod 600 ./brightflow-agent.json\nchmod +x ./${manualFile}\n./${manualFile} ./brightflow-agent.json`
          : platform === "windows"
            ? `Set-Content -NoNewline code.txt '<code>'\n.\\${manualFile} enroll --url ${origin} --name <name> --code-file code.txt --config-out agent.json --key-out agent.key --key-path "$PWD\\agent.key" --work-dir "$PWD"${allowCommands ? ` --allow-commands${signerKeys.map((key) => ` --signer ${key}`).join("")}` : ""}\n.\\${manualFile} agent.json`
            : `printf '%s' '<code>' > code.txt\nchmod +x ./${manualFile}\n./${manualFile} enroll --url ${origin} --name <name> --code-file code.txt --config-out agent.json --key-out agent.key --key-path "$PWD/agent.key" --work-dir "$PWD"${allowCommands ? ` --allow-commands${signerKeys.map((key) => ` --signer ${key}`).join("")}` : ""}\n./${manualFile} agent.json`} />
      </details>
    </section>
  );

  return (
    <div className="agentsPage">
      <button className="secondary" onClick={back}><ArrowLeft size={15} /> {t("overview")}</button>
      <h1>{t("agents")}</h1>
      <p className="sub">{t("agents_sub")}</p>
      <div className="agentTabs" role="tablist" aria-label={t("agents")}>
        <button type="button" role="tab" id="agents-tab-ai" aria-selected={tab === "ai"} aria-controls="agents-panel-ai"
          onClick={() => setTab("ai")}>
          <Bot size={15} /> {t("ai_agents")}
        </button>
        <button type="button" role="tab" id="agents-tab-machines" aria-selected={tab === "machines"} aria-controls="agents-panel-machines"
          onClick={() => setTab("machines")}>
          <Server size={15} /> {t("machine_agents")}
          {inventory?.premium?.required && <span className="pill premium">{t("premium")}</span>}
        </button>
      </div>
      {tab === "ai" && (
        <div role="tabpanel" id="agents-panel-ai" aria-labelledby="agents-tab-ai">
          <AIAgents lang={lang} identity={identity} />
        </div>
      )}
      {tab === "machines" && (
      <div role="tabpanel" id="agents-panel-machines" aria-labelledby="agents-tab-machines">
      {loadError && <p role="alert" className="error">{t(loadError)}</p>}
      {error && <p role="alert" className="error">{t(error)}</p>}
      {locked && (
        <section className="panel premiumNotice">
          <h2><Sparkles size={16} /> {t("premium_agents_title")}</h2>
          <p className="hint">{t("premium_agents_body")}</p>
        </section>
      )}
      {/* Without agents, adding one is the first thing to do. */}
      {!locked && inventory?.items.length === 0 && addPanel}

      <section className="panel">
        <div className="connectionHeader">
          <div className="panelIntro">
            <h2>{t("agents_connected")}</h2>
            {inventory && inventory.items.length > 0 &&
              <p className="hint">{t("agent_summary", { online, total: inventory.items.length })}</p>}
          </div>
          <button className="secondary" onClick={() => void load()}><RefreshCw size={14} /> {t("refresh")}</button>
        </div>
        {!inventory ? <p className="hint">{t("loading")}</p> :
          inventory.items.length === 0 ? <p className="empty">{t("agents_empty")}</p> :
            <ul className="agentsList">
              {inventory.items.map((item) => {
                const state = item.online ? "ok" : item.lastSeen ? "warn" : "muted";
                const open = selected === item.name;
                return (
                  <li key={item.name} className={open ? "selected" : undefined}>
                    <span className={`dot ${state}`} aria-hidden="true" />
                    <div className="agentMain">
                      <div className="agentTitle">
                        <strong>{item.name}</strong>
                        <span className={`pill ${state}`}>
                          {t(item.online ? "agent_online" : item.lastSeen ? "agent_disconnected" : "agent_never_connected")}
                        </span>
                        {item.lastSeen && <span className={`pill ${item.commands ? "info" : "muted"}`}>
                          {t(item.commands ? "agent_commands_on" : "agent_commands_off")}
                        </span>}
                        {item.enrolling && <span className="pill warn" title={t("agent_enrolling_help")}>{t("agent_enrolling")}</span>}
                        {item.labels.map((label) => <span key={label} className="pill label">{label}</span>)}
                      </div>
                      <p className="agentMeta">
                        {item.platform && <span>{platformName(item.platform)}{item.architecture && ` · ${item.architecture === "amd64" ? "x64" : "ARM64"}`}</span>}
                        {item.version && <span>v{item.version}</span>}
                        {item.lastSeen
                          ? <time dateTime={item.lastSeen} title={new Date(item.lastSeen).toLocaleString(lang)}>
                            {t("agent_last_contact", { time: ago(item.lastSeen, lang) })}
                          </time>
                          : <span>{t("agent_no_contact")}</span>}
                        <span>{t("agent_tasks_list")}: {item.tasks.join(", ")}</span>
                      </p>
                      {editing === item.name && <LabelEditor lang={lang} initial={item.labels.join(", ")}
                        onCancel={() => setEditing(undefined)}
                        onSave={async (text) => { if (await saveLabels(item.name, text)) setEditing(undefined); }} />}
                      {editing === "tasks:" + item.name && <LabelEditor lang={lang} initial={item.tasks.join(", ")}
                        label={t("agent_tasks_list")} placeholder="version-check, run-backup" help={t("agent_tasks_edit_help")}
                        onCancel={() => setEditing(undefined)}
                        onSave={async (text) => { if (await saveTasks(item.name, text)) setEditing(undefined); }} />}
                    </div>
                    <div className="agentRowActions">
                      {admin && !locked && <button className={open ? "primary" : "secondary"} aria-expanded={open}
                        aria-label={t("agent_open_named", { name: item.name })}
                        onClick={() => setSelected(open ? undefined : item.name)}>
                        <SquareTerminal size={14} /> {t("agent_runs")}
                      </button>}
                      {admin && inventory.mode === "managed" && <>
                        <button className="quiet" disabled={busy} aria-label={t("agent_labels_named", { name: item.name })}
                          title={t("agent_labels")} onClick={() => setEditing(editing === item.name ? undefined : item.name)}>
                          <Tags size={14} />
                        </button>
                        <button className="quiet" disabled={busy} aria-label={t("agent_tasks_named", { name: item.name })}
                          title={t("agent_tasks_list")}
                          onClick={() => setEditing(editing === "tasks:" + item.name ? undefined : "tasks:" + item.name)}>
                          <ListChecks size={14} />
                        </button>
                        <button className="quiet" disabled={busy} aria-label={t("agent_reissue_named", { name: item.name })}
                          title={t("agent_reissue")} onClick={() => void reissue(item)}>
                          <KeyRound size={14} />
                        </button>
                      </>}
                      {admin && inventory.mode === "managed" &&
                        <button className="quiet danger" disabled={busy} aria-label={t("agent_revoke_named", { name: item.name })} onClick={() => void revoke(item.name)}>{t("agent_revoke")}</button>}
                    </div>
                  </li>
                );
              })}
            </ul>}
      </section>

      {admin && !locked && selectedAgent && <AgentConsole key={selectedAgent.name} agent={selectedAgent} lang={lang} signers={mySigners} />}

      {!locked && inventory?.items.length !== 0 && addPanel}
      </div>
      )}
      {confirmDialog}
    </div>
  );
}

/** Relative time such as "5 seconds ago", in the interface language. */
function ago(iso: string, lang: string) {
  const seconds = Math.round((Date.parse(iso) - Date.now()) / 1000);
  if (!Number.isFinite(seconds)) return "";
  const format = new Intl.RelativeTimeFormat(lang, { numeric: "auto" });
  const size = Math.abs(seconds);
  if (size < 60) return format.format(seconds, "second");
  if (size < 3600) return format.format(Math.round(seconds / 60), "minute");
  if (size < 86400) return format.format(Math.round(seconds / 3600), "hour");
  return format.format(Math.round(seconds / 86400), "day");
}

/** A choice of a few options shown side by side instead of a select box. */
function Segmented<T extends string>({ name, label, value, options, onChange }: {
  name: string;
  label: string;
  value: T;
  options: { value: T; label: string; detail?: string }[];
  onChange: (value: T) => void;
}) {
  return (
    <div className="segmented" role="radiogroup" aria-label={label}>
      {options.map((option) => (
        <label key={option.value} className={option.value === value ? "on" : undefined}>
          <input type="radio" name={name} value={option.value} checked={option.value === value}
            onChange={() => onChange(option.value)} />
          <span className="segmentLabel">{option.label}</span>
          {option.detail && <span className="segmentDetail">{option.detail}</span>}
        </label>
      ))}
    </div>
  );
}

/** A command shown as it would appear in a terminal. */
function Terminal({ prompt, label, text }: { prompt: string; label: string; text: string }) {
  return (
    <div className="terminal">
      <span className="terminalPrompt" aria-hidden="true">{prompt}</span>
      <pre aria-label={label}>{text}</pre>
    </div>
  );
}

function LabelEditor({ lang, initial, onSave, onCancel, label, placeholder = "linux, build", help }: {
  lang: string;
  initial: string;
  label?: string;
  placeholder?: string;
  help?: string;
  onSave: (text: string) => Promise<void>;
  onCancel: () => void;
}) {
  const t = i18n.getFixedT(lang);
  const [text, setText] = useState(initial);
  const [saving, setSaving] = useState(false);
  return (
    <form className="labelEditor" onSubmit={(e) => {
      e.preventDefault();
      setSaving(true);
      void onSave(text).finally(() => setSaving(false));
    }}>
      <label htmlFor="agent-label-edit" className="srOnly">{label ?? t("agent_labels")}</label>
      <input id="agent-label-edit" value={text} autoFocus placeholder={placeholder} autoComplete="off" spellCheck={false}
        onChange={(e) => setText(e.target.value)} onKeyDown={(e) => { if (e.key === "Escape") onCancel(); }} />
      <button className="primary" disabled={saving}>{t("save")}</button>
      <button type="button" className="secondary" onClick={onCancel}>{t("cancel")}</button>
      {help && <p className="hint">{help}</p>}
    </form>
  );
}

function AgentConsole({ agent, lang, signers }: { agent: AgentStatus; lang: string; signers: string[] }) {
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
      if (signers.length === 0) throw new Error("agent_signer_mine_required");
      // The agent runs the command only with this passkey approval.
      const approval = await approve(runPayload(agent.name, command), signers);
      await request(path, "POST", { approval });
      await load();
    } catch (e) {
      const code = e instanceof Error ? e.message : "failed";
      setError(i18n.exists(code) ? code : e instanceof DOMException ? "agent_approval_cancelled" : "failed");
    } finally {
      setBusy(false);
    }
  }

  async function cancel(id: string) {
    setError("");
    try {
      await request(`${path}/${id}/cancel`, "POST");
      await load();
    } catch (e) {
      const code = e instanceof ApiError ? e.message : "failed";
      setError(i18n.exists(code) ? code : "failed");
    }
  }

  const ready = agent.online && agent.commands;
  const shell = agent.platform === "windows" ? "PowerShell" : "sh";
  const tone = (run: AgentRun) => run.state === "succeeded" ? "ok" : active(run) ? "info" : run.state === "cancelled" ? "muted" : "bad";
  return (
    <section className="panel console" aria-label={t("agent_console_named", { name: agent.name })}>
      <div className="panelIntro">
        <h2>{t("agent_console_title", { name: agent.name })}</h2>
        <p className="hint">{t("agent_run_limits")}</p>
      </div>
      {!agent.online
        ? <p className="notice muted">{t("agent_console_offline")}</p>
        : !agent.commands && <p className="notice muted">{t("agent_console_disabled")}</p>}
      {error && <p role="alert" className="error">{t(error)}</p>}
      <form className="agentRun" onSubmit={(e) => void run(e)}>
        <label htmlFor="agent-command">{t("agent_command_label", { shell })}</label>
        <div className="commandInput">
          <textarea id="agent-command" className="code" rows={2} spellCheck={false} maxLength={4096}
            value={command} disabled={!ready} placeholder={agent.platform === "windows" ? "Get-ComputerInfo | Select-Object OsName" : "uname -a"}
            onChange={(e) => setCommand(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) e.currentTarget.form?.requestSubmit();
            }} />
          <button className="primary" disabled={!ready || busy || command.trim() === ""}><Play size={14} /> {t("agent_run")}</button>
        </div>
        <p className="hint">{t("agent_run_shortcut")}</p>
      </form>
      <h3>{t("agent_recent_runs")}</h3>
      {!runs ? <p className="hint">{t("loading")}</p> : runs.length === 0 ? <p className="empty">{t("agent_no_runs")}</p> :
        <ul className="agentRuns">
          {runs.map((item) => (
            <li key={item.id}>
              <div className="runHead">
                <code>{item.command ?? item.task}</code>
                <span className="runState">
                  <span className={`pill ${tone(item)}`}>
                    {t(`agent_run_${item.state}`)}{item.exitCode !== null && item.state !== "succeeded" ? ` · ${item.exitCode}` : ""}
                  </span>
                  {(item.state === "queued" || item.state === "running") &&
                    <button className="quiet danger" aria-label={t("agent_run_cancel_named", { command: item.command ?? item.task })}
                      onClick={() => void cancel(item.id)}><Square size={12} /> {t("agent_run_cancel")}</button>}
                </span>
              </div>
              <p className="agentMeta">
                <span>{item.requestedBy
                  ? t("agent_run_by", { name: item.requestedBy })
                  : t(item.workflow ? "agent_run_from_workflow" : "agent_run_from_console")}</span>
                {item.label && <span>{t("agent_run_label", { label: item.label })}</span>}
                <time dateTime={item.requestedAt} title={new Date(item.requestedAt).toLocaleString(lang)}>{ago(item.requestedAt, lang)}</time>
                {item.startedAt && item.finishedAt && <span>{t("agent_run_duration", { seconds: Math.max(0, Math.round((Date.parse(item.finishedAt) - Date.parse(item.startedAt)) / 100) / 10) })}</span>}
              </p>
              {item.output !== "" && <pre className="agentOutput" aria-live={active(item) ? "polite" : undefined}>{item.output}</pre>}
            </li>
          ))}
        </ul>}
    </section>
  );
}
