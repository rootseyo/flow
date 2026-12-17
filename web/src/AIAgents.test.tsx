// @vitest-environment jsdom
import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { AIAgents } from "./AIAgents";
import { Agents } from "./Agents";
import i18n from "./locale";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const admin = { role: "Administrator", workspace: "Demo", workspaceId: "demo", email: "admin@example.test" } as never;
const viewer = { role: "Viewer", workspace: "Demo", workspaceId: "demo", email: "viewer@example.test" } as never;

const providers = [
  { id: "anthropic", defaultModel: "claude-opus-5-5", suggestedModels: ["claude-opus-5-5", "claude-sonnet-5-5"] },
  { id: "openai", defaultModel: "gpt-4.1", suggestedModels: ["gpt-4.1"] },
  { id: "gemini", defaultModel: "gemini-2.5-flash", suggestedModels: ["gemini-2.5-flash"] },
];
const writer = {
  id: "11111111-1111-4111-8111-111111111111", name: "Writer", provider: "anthropic", model: "claude-opus-5-5",
  systemPrompt: "", keyHint: "…3456", createdAt: "2026-12-01T00:00:00Z", updatedAt: "2026-12-01T00:00:00Z",
  lastTestAt: "2026-12-02T00:00:00Z", lastTestOk: true,
  usage: { calls: 12, failures: 1, inputTokens: 34567, outputTokens: 890 },
};

type Handler = (url: string, init?: RequestInit) => Response | undefined;

function stub(extra: Handler = () => undefined) {
  const requests: [string, string, unknown][] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    requests.push([init?.method ?? "GET", url, init?.body ? JSON.parse(String(init.body)) : undefined]);
    const custom = extra(url, init);
    if (custom) return custom;
    if (url.endsWith("/ai-agents")) return Response.json({ enabled: true, providers, items: [writer] });
    return new Response(null, { status: 204 });
  }));
  return requests;
}

test("an administrator adds an agent with a key and a model loaded from the provider", async () => {
  await i18n.changeLanguage("en");
  const requests = stub((url) => url.endsWith("ai-agents/models")
    ? Response.json({ items: ["gpt-4.1", "gpt-5-preview"] })
    : undefined);
  render(<AIAgents lang="en" identity={admin} />);
  expect(await screen.findByText("Writer")).toBeTruthy();
  expect(screen.getByText("34,567")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: /Add AI agent/ }));
  fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Summarizer" } });
  fireEvent.click(screen.getByRole("radio", { name: "OpenAI" }));
  expect((screen.getByLabelText("Model") as HTMLInputElement).value).toBe("gpt-4.1");
  const load = screen.getByRole("button", { name: /Load models/ }) as HTMLButtonElement;
  expect(load.disabled).toBe(true);
  fireEvent.change(screen.getByLabelText("API key"), { target: { value: "sk-openai-123456" } });
  fireEvent.click(load);
  await screen.findByText("2 models available to this key.");
  fireEvent.change(screen.getByLabelText("Model"), { target: { value: "gpt-5-preview" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(requests.some(([m, u]) => m === "POST" && u.endsWith("/ai-agents"))).toBe(true));
  expect(requests.find(([m, u]) => m === "POST" && u.endsWith("ai-agents/models"))?.[2])
    .toEqual({ provider: "openai", apiKey: "sk-openai-123456" });
  expect(requests.find(([m, u]) => m === "POST" && u.endsWith("/ai-agents"))?.[2]).toEqual({
    name: "Summarizer", provider: "openai", model: "gpt-5-preview", systemPrompt: "", apiKey: "sk-openai-123456",
  });
});

test("editing keeps the stored key unless a new one is typed", async () => {
  await i18n.changeLanguage("en");
  const requests = stub();
  render(<AIAgents lang="en" identity={admin} />);
  fireEvent.click(await screen.findByRole("button", { name: "Edit Writer" }));
  expect((screen.getByLabelText("API key") as HTMLInputElement).placeholder).toContain("…3456");
  expect(screen.getByRole("radio", { name: "OpenAI" }).closest("fieldset")?.disabled).toBe(true);
  fireEvent.change(screen.getByLabelText("Model"), { target: { value: "claude-sonnet-5-5" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(requests.some(([m]) => m === "PUT")).toBe(true));
  expect(requests.find(([m]) => m === "PUT")).toEqual(["PUT", `/api/v1/ai-agents/${writer.id}`, {
    name: "Writer", provider: "anthropic", model: "claude-sonnet-5-5", systemPrompt: "", apiKey: "",
  }]);
});

test("a test run shows the answer and tokens, and a refusal shows the provider's reason", async () => {
  await i18n.changeLanguage("en");
  let ok = true;
  stub((url) => url.endsWith("/test")
    ? Response.json(ok
      ? { ok: true, result: { text: "OK", model: "claude-opus-5-5", stopReason: "end_turn", inputTokens: 14, outputTokens: 2, callId: 9, agent: "Writer", provider: "anthropic", durationMs: 1234 } }
      : { ok: false, error: "ai_authentication_failed" })
    : undefined);
  render(<AIAgents lang="en" identity={admin} />);
  fireEvent.click(await screen.findByRole("button", { name: /^Test$/ }));
  fireEvent.change(screen.getByLabelText("Test prompt"), { target: { value: "Say OK" } });
  fireEvent.click(screen.getByRole("button", { name: /Send/ }));
  const result = await screen.findByRole("status");
  expect(result.textContent).toContain("14 in · 2 out tokens");
  expect(result.textContent).toContain("1.2 s");
  expect(within(result).getByText("OK")).toBeTruthy();
  ok = false;
  fireEvent.click(screen.getByRole("button", { name: /Send/ }));
  expect((await screen.findByRole("alert")).textContent).toBe("The provider rejected the API key.");
});

test("viewers see usage and answers but cannot test, edit or delete", async () => {
  await i18n.changeLanguage("en");
  stub((url) => url.includes("/calls")
    ? Response.json({
      days: [{ day: "2026-12-16", calls: 2, inputTokens: 30, outputTokens: 6 }],
      items: [
        { id: 2, source: "workflow", executionId: "22222222-2222-4222-8222-222222222222", nodeId: "ask", model: "claude-opus-5-5", prompt: "Summarize BF-7", response: "BF-7 is urgent", inputTokens: 20, outputTokens: 4, durationMs: 800, status: "succeeded", createdAt: "2026-12-16T01:00:00Z" },
        { id: 1, source: "test", model: "claude-opus-5-5", prompt: "ping", response: "", inputTokens: 10, outputTokens: 2, durationMs: 300, status: "failed", errorCode: "ai_rate_limited", createdAt: "2026-12-16T00:00:00Z" },
      ],
    })
    : undefined);
  render(<AIAgents lang="en" identity={viewer} />);
  await screen.findByText("Writer");
  expect(screen.queryByRole("button", { name: /^Test$/ })).toBeNull();
  expect(screen.queryByRole("button", { name: "Edit Writer" })).toBeNull();
  expect(screen.queryByRole("button", { name: /Add AI agent/ })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: /Usage & answers/ }));
  expect(await screen.findByLabelText("2026-12-16: 2 calls, 30 in, 6 out tokens")).toBeTruthy();
  expect(screen.getByText("The provider's rate limit was reached; try again shortly.")).toBeTruthy();
  fireEvent.click(screen.getByText("Answered").closest("button")!);
  expect(screen.getByText("Summarize BF-7")).toBeTruthy();
  expect(screen.getByText("BF-7 is urgent")).toBeTruthy();
  expect(screen.getByRole("link", { name: "Open the run (step ask)" })).toBeTruthy();
});

test("machine agents show a Premium notice instead of setup when the plan lacks them", async () => {
  await i18n.changeLanguage("en");
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url.endsWith("agents/signers")) return Response.json({ items: [] });
    if (url.endsWith("/ai-agents")) return Response.json({ enabled: true, providers, items: [] });
    return Response.json({ mode: "managed", checksums: true, downloads: [], items: [], premium: { required: true, active: false } });
  }));
  render(<Agents lang="en" identity={admin} back={() => {}} />);
  // AI agents are the first tab and open for every plan.
  expect(await screen.findByText(/No AI agents yet/)).toBeTruthy();
  const machines = screen.getByRole("tab", { name: /Machine agents/ });
  expect(machines.textContent).toContain("Premium");
  fireEvent.click(machines);
  expect(await screen.findByText("Machine agents are a Premium feature")).toBeTruthy();
  expect(screen.queryByLabelText("Agent name")).toBeNull();
});
