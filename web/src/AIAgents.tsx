import { useCallback, useEffect, useState, type FormEvent } from "react";
import { Bot, History, Pencil, Play, Plus, RefreshCw, Trash2 } from "lucide-react";
import { ApiError, request, type Identity } from "./api/client";
import type { components } from "./api/schema";
import i18n from "./locale";
import { navigate } from "./route";
import { useConfirm } from "./ConfirmDialog";

type Inventory = components["schemas"]["AIAgentInventory"];
type AIAgent = components["schemas"]["AIAgent"];
type AIResult = components["schemas"]["AIResult"];
type Call = components["schemas"]["AIAgentCall"];
type Day = { day: string; calls: number; inputTokens: number; outputTokens: number };
type Provider = Inventory["providers"][number]["id"];

export const providerNames: Record<string, string> = {
  anthropic: "Anthropic Claude",
  openai: "OpenAI",
  gemini: "Google Gemini",
};

type Draft = {
  id?: string;
  name: string;
  provider: Provider;
  model: string;
  systemPrompt: string;
  apiKey: string;
  keyHint?: string;
};

const formatNumber = (n: number, lang: string) => new Intl.NumberFormat(lang).format(n);

/** A message key for an error code, or the fallback when there is none. */
function known(code: string | undefined, fallback: string): string {
  return code && i18n.exists(code) ? code : fallback;
}

function errorKey(e: unknown) {
  const code = e instanceof ApiError ? e.message : "failed";
  return i18n.exists(code) ? code : "failed";
}

export function AIAgents({ lang, identity }: { lang: string; identity: Identity }) {
  const t = i18n.getFixedT(lang);
  const admin = identity.role === "Administrator";
  const [inventory, setInventory] = useState<Inventory>();
  const [draft, setDraft] = useState<Draft>();
  const [models, setModels] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [formError, setFormError] = useState("");
  const [testing, setTesting] = useState<string>();
  const [history, setHistory] = useState<string>();
  const [confirm, confirmDialog] = useConfirm();

  const load = useCallback(async () => {
    try {
      setInventory(await request<Inventory>("ai-agents"));
      setError("");
    } catch (e) {
      setError(errorKey(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const providers = inventory?.providers ?? [];
  const suggested = (provider: string) =>
    providers.find((p) => p.id === provider)?.suggestedModels ?? [];

  function startCreate() {
    const first = providers[0];
    if (!first) return;
    setDraft({ name: "", provider: first.id, model: first.defaultModel, systemPrompt: "", apiKey: "" });
    setModels([]);
    setFormError("");
  }

  function startEdit(agent: AIAgent) {
    setDraft({
      id: agent.id, name: agent.name, provider: agent.provider, model: agent.model,
      systemPrompt: agent.systemPrompt, apiKey: "", keyHint: agent.keyHint,
    });
    setModels([]);
    setFormError("");
  }

  async function loadModels() {
    if (!draft) return;
    setBusy(true);
    setFormError("");
    try {
      const out = await request<{ items: string[] }>("ai-agents/models", "POST", {
        id: draft.id, provider: draft.provider, apiKey: draft.apiKey,
      });
      setModels(out.items);
      if (out.items.length === 0) setFormError("ai_no_models");
    } catch (e) {
      setFormError(errorKey(e));
    } finally {
      setBusy(false);
    }
  }

  async function save(e: FormEvent) {
    e.preventDefault();
    if (!draft) return;
    setBusy(true);
    setFormError("");
    const body = {
      name: draft.name.trim(), provider: draft.provider, model: draft.model.trim(),
      systemPrompt: draft.systemPrompt, apiKey: draft.apiKey.trim(),
    };
    try {
      if (draft.id) {
        await request("ai-agents/" + draft.id, "PUT", body);
      } else {
        await request("ai-agents", "POST", body);
      }
      setDraft(undefined);
      await load();
    } catch (e) {
      setFormError(errorKey(e));
    } finally {
      setBusy(false);
    }
  }

  async function remove(agent: AIAgent) {
    const ok = await confirm({
      title: t("ai_delete_title", { name: agent.name }),
      body: t("ai_delete_message"),
      confirmLabel: t("ai_delete"),
      destructive: true,
    });
    if (!ok) return;
    try {
      await request("ai-agents/" + agent.id, "DELETE");
      if (history === agent.id) setHistory(undefined);
      if (testing === agent.id) setTesting(undefined);
      await load();
    } catch (e) {
      setError(errorKey(e));
    }
  }

  const options = [...new Set([...(draft ? suggested(draft.provider) : []), ...models])];

  const form = draft && (
    <section className="panel aiForm">
      <h2>{draft.id ? t("ai_edit_title", { name: draft.name }) : t("ai_add")}</h2>
      <form onSubmit={(e) => void save(e)}>
        <div className="field">
          <label htmlFor="ai-name">{t("ai_name")}</label>
          <input id="ai-name" required maxLength={63} value={draft.name}
            placeholder={t("ai_name_placeholder")}
            onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
        </div>
        <fieldset className="field" disabled={Boolean(draft.id)}>
          <legend>{t("ai_provider")}</legend>
          <div className="segmented" role="radiogroup" aria-label={t("ai_provider")}>
            {providers.map((p) => (
              <label key={p.id} className={p.id === draft.provider ? "on" : undefined}>
                <input type="radio" name="ai-provider" value={p.id} checked={p.id === draft.provider}
                  onChange={() => { setDraft({ ...draft, provider: p.id, model: p.defaultModel }); setModels([]); }} />
                <span className="segmentLabel">{providerNames[p.id] ?? p.id}</span>
              </label>
            ))}
          </div>
          {draft.id && <small className="hint">{t("ai_provider_fixed")}</small>}
        </fieldset>
        <div className="field">
          <label htmlFor="ai-key">{t("ai_api_key")}</label>
          <input id="ai-key" type="password" autoComplete="off" spellCheck={false}
            required={!draft.id} value={draft.apiKey}
            placeholder={draft.id ? t("ai_api_key_keep", { hint: draft.keyHint }) : t("ai_api_key_placeholder")}
            onChange={(e) => setDraft({ ...draft, apiKey: e.target.value })} />
          <small className="hint">{t("ai_api_key_help")}</small>
        </div>
        <div className="field">
          <label htmlFor="ai-model">{t("ai_model")}</label>
          <div className="aiModelRow">
            <input id="ai-model" required list="ai-model-options" spellCheck={false} value={draft.model}
              onChange={(e) => setDraft({ ...draft, model: e.target.value })} />
            <datalist id="ai-model-options">
              {options.map((m) => <option key={m} value={m} />)}
            </datalist>
            <button type="button" className="secondary" disabled={busy || (!draft.id && !draft.apiKey.trim())}
              onClick={() => void loadModels()}>
              <RefreshCw size={14} /> {t("ai_load_models")}
            </button>
          </div>
          {models.length > 0
            ? <small className="hint">{t("ai_models_loaded", { count: models.length })}</small>
            : <small className="hint">{t("ai_model_help")}</small>}
        </div>
        <div className="field">
          <label htmlFor="ai-system">{t("ai_system_prompt")}</label>
          <textarea id="ai-system" rows={3} maxLength={20000} value={draft.systemPrompt}
            placeholder={t("ai_system_prompt_placeholder")}
            onChange={(e) => setDraft({ ...draft, systemPrompt: e.target.value })} />
        </div>
        {formError && <p role="alert" className="error">{t(formError)}</p>}
        <div className="actions">
          <button className="primary" disabled={busy}>{t("save")}</button>
          <button type="button" className="secondary" onClick={() => setDraft(undefined)}>{t("cancel")}</button>
        </div>
      </form>
    </section>
  );

  return (
    <>
      {error && <p role="alert" className="error">{t(error)}</p>}
      <section className="panel">
        <div className="connectionHeader">
          <div className="panelIntro">
            <h2>{t("ai_agents")}</h2>
            <p className="hint">{t("ai_agents_sub")}</p>
          </div>
          {admin && inventory?.enabled && !draft &&
            <button className="primary" onClick={startCreate}><Plus size={14} /> {t("ai_add")}</button>}
        </div>
        {!inventory ? <p className="hint">{t("loading")}</p> :
          !inventory.enabled ? <p className="notice muted">{t("ai_agents_disabled")}</p> :
            inventory.items.length === 0 ? <p className="empty">{t("ai_empty")}</p> :
              <ul className="aiList">
                {inventory.items.map((agent) => (
                  <li key={agent.id}>
                    <div className="aiHead">
                      <Bot size={18} aria-hidden="true" />
                      <strong>{agent.name}</strong>
                      <span className="pill info">{providerNames[agent.provider] ?? agent.provider}</span>
                      <code className="aiModel">{agent.model}</code>
                      {agent.lastTestAt && (
                        <span className={`pill ${agent.lastTestOk ? "ok" : "bad"}`}
                          title={new Date(agent.lastTestAt).toLocaleString(lang)}>
                          {agent.lastTestOk ? t("ai_test_passed") : t(known(agent.lastError, "ai_test_failed"))}
                        </span>
                      )}
                    </div>
                    <dl className="aiStats" aria-label={t("ai_usage_30d")}>
                      <div><dt>{t("ai_calls")}</dt><dd>{formatNumber(agent.usage.calls, lang)}</dd></div>
                      <div><dt>{t("ai_failures")}</dt><dd>{formatNumber(agent.usage.failures, lang)}</dd></div>
                      <div><dt>{t("ai_input_tokens")}</dt><dd>{formatNumber(agent.usage.inputTokens, lang)}</dd></div>
                      <div><dt>{t("ai_output_tokens")}</dt><dd>{formatNumber(agent.usage.outputTokens, lang)}</dd></div>
                      <div><dt>{t("ai_key")}</dt><dd><code>{agent.keyHint}</code></dd></div>
                    </dl>
                    <div className="agentRowActions">
                      {admin && <button className={testing === agent.id ? "primary" : "secondary"}
                        aria-expanded={testing === agent.id}
                        onClick={() => setTesting(testing === agent.id ? undefined : agent.id)}>
                        <Play size={14} /> {t("ai_test")}
                      </button>}
                      <button className={history === agent.id ? "primary" : "secondary"}
                        aria-expanded={history === agent.id}
                        onClick={() => setHistory(history === agent.id ? undefined : agent.id)}>
                        <History size={14} /> {t("ai_history")}
                      </button>
                      {admin && <button className="quiet" aria-label={t("ai_edit_named", { name: agent.name })}
                        title={t("ai_edit")} onClick={() => startEdit(agent)}><Pencil size={14} /></button>}
                      {admin && <button className="quiet danger" aria-label={t("ai_delete_named", { name: agent.name })}
                        onClick={() => void remove(agent)}><Trash2 size={14} /></button>}
                    </div>
                    {testing === agent.id && <TestPanel lang={lang} agent={agent} onDone={load} />}
                    {history === agent.id && <HistoryPanel lang={lang} agent={agent} />}
                  </li>
                ))}
              </ul>}
      </section>
      {form}
      {confirmDialog}
    </>
  );
}

function TestPanel({ lang, agent, onDone }: { lang: string; agent: AIAgent; onDone: () => Promise<void> }) {
  const t = i18n.getFixedT(lang);
  const [prompt, setPrompt] = useState("");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<AIResult>();
  const [error, setError] = useState("");

  async function run(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setError("");
    setResult(undefined);
    try {
      const out = await request<{ ok: boolean; error?: string; result?: AIResult }>(
        `ai-agents/${agent.id}/test`, "POST", { prompt: prompt.trim() || undefined },
      );
      if (out.ok && out.result) setResult(out.result);
      else setError(known(out.error, "ai_test_failed"));
    } catch (err) {
      setError(errorKey(err));
    } finally {
      setBusy(false);
      void onDone();
    }
  }

  return (
    <form className="aiPanel" onSubmit={(e) => void run(e)} aria-label={t("ai_test_named", { name: agent.name })}>
      <label htmlFor={`ai-test-${agent.id}`}>{t("ai_test_prompt")}</label>
      <textarea id={`ai-test-${agent.id}`} rows={3} value={prompt} placeholder={t("ai_test_prompt_placeholder")}
        onChange={(e) => setPrompt(e.target.value)} />
      <div className="actions">
        <button className="primary" disabled={busy}><Play size={14} /> {busy ? t("ai_testing") : t("ai_run_test")}</button>
        <small className="hint">{t("ai_test_billed")}</small>
      </div>
      {error && <p role="alert" className="error">{t(error)}</p>}
      {result && (
        <div className="aiResult" role="status">
          <p className="aiMeta">
            <span className="pill ok">{t("ai_test_passed")}</span>
            <code>{result.model}</code>
            <span>{t("ai_tokens_line", { input: formatNumber(result.inputTokens, lang), output: formatNumber(result.outputTokens, lang) })}</span>
            <span>{t("ai_duration", { seconds: (result.durationMs / 1000).toFixed(1) })}</span>
          </p>
          <pre>{result.text || t("ai_empty_response")}</pre>
        </div>
      )}
    </form>
  );
}

function HistoryPanel({ lang, agent }: { lang: string; agent: AIAgent }) {
  const t = i18n.getFixedT(lang);
  const [calls, setCalls] = useState<Call[]>();
  const [days, setDays] = useState<Day[]>([]);
  const [more, setMore] = useState(false);
  const [error, setError] = useState("");
  const [open, setOpen] = useState<number>();
  const pageSize = 20;

  const fetchPage = useCallback(async (before?: number) => {
    try {
      const out = await request<{ items: Call[]; days: Day[] }>(
        `ai-agents/${agent.id}/calls?limit=${pageSize}${before ? `&before=${before}` : ""}`,
      );
      setCalls((prev) => (before ? [...(prev ?? []), ...out.items] : out.items));
      setDays(out.days);
      setMore(out.items.length === pageSize);
      setError("");
    } catch (e) {
      setError(errorKey(e));
    }
  }, [agent.id]);

  useEffect(() => {
    void fetchPage();
  }, [fetchPage]);

  const peak = Math.max(1, ...days.map((d) => d.inputTokens + d.outputTokens));

  return (
    <div className="aiPanel" aria-label={t("ai_history_named", { name: agent.name })}>
      {error && <p role="alert" className="error">{t(error)}</p>}
      {days.length > 0 && (
        <figure className="aiChart">
          <figcaption>{t("ai_daily_tokens")}</figcaption>
          <div className="aiBars">
            {days.map((d) => {
              const total = d.inputTokens + d.outputTokens;
              return (
                <div key={d.day} className="aiBar"
                  style={{ height: `${Math.max(4, (total / peak) * 100)}%` }}
                  title={t("ai_day_title", { day: d.day, calls: d.calls, input: formatNumber(d.inputTokens, lang), output: formatNumber(d.outputTokens, lang) })}
                  aria-label={t("ai_day_title", { day: d.day, calls: d.calls, input: formatNumber(d.inputTokens, lang), output: formatNumber(d.outputTokens, lang) })} />
              );
            })}
          </div>
        </figure>
      )}
      {!calls ? <p className="hint">{t("loading")}</p> :
        calls.length === 0 ? <p className="empty">{t("ai_no_calls")}</p> :
          <ul className="aiCalls">
            {calls.map((c) => (
              <li key={c.id}>
                <button type="button" className="aiCallRow" aria-expanded={open === c.id}
                  onClick={() => setOpen(open === c.id ? undefined : c.id)}>
                  <span className={`pill ${c.status === "succeeded" ? "ok" : "bad"}`}>
                    {c.status === "succeeded" ? t("ai_call_succeeded") : t(known(c.errorCode, "ai_call_failed"))}
                  </span>
                  <time dateTime={c.createdAt}>{new Date(c.createdAt).toLocaleString(lang)}</time>
                  <span className="pill muted">{t(c.source === "test" ? "ai_source_test" : "ai_source_workflow")}</span>
                  <code>{c.model}</code>
                  <span>{t("ai_tokens_line", { input: formatNumber(c.inputTokens, lang), output: formatNumber(c.outputTokens, lang) })}</span>
                  <span>{t("ai_duration", { seconds: (c.durationMs / 1000).toFixed(1) })}</span>
                </button>
                {open === c.id && (
                  <div className="aiCallDetail">
                    {c.executionId && (
                      <p>
                        <a href={`/executions/${c.executionId}`} onClick={(e) => {
                          e.preventDefault();
                          navigate({ page: "executions", id: c.executionId });
                        }}>{t("ai_open_execution", { node: c.nodeId ?? "" })}</a>
                      </p>
                    )}
                    <h4>{t("ai_prompt")}</h4>
                    <pre>{c.prompt}</pre>
                    <h4>{t("ai_response")}</h4>
                    <pre>{c.response || (c.errorCode ? t(known(c.errorCode, "ai_call_failed")) : t("ai_empty_response"))}</pre>
                  </div>
                )}
              </li>
            ))}
          </ul>}
      {more && calls && (
        <button type="button" className="secondary" onClick={() => void fetchPage(calls[calls.length - 1].id)}>
          {t("ai_load_more")}
        </button>
      )}
    </div>
  );
}
