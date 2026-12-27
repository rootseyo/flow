// @vitest-environment jsdom
// @vitest-environment-options {"url":"https://flow.example/"}
import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { Agents } from "./Agents";
import i18n from "./locale";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const admin = { role: "Administrator", workspace: "Demo", workspaceId: "demo", email: "admin@example.test" } as never;
const signer = { id: "s1", name: "Mac", owner: "admin@example.test", mine: true, credentialId: "Y3JlZA", publicKey: "MFkwEwYHKoZIzj0CAQ", createdAt: "2026-12-06T00:00:00Z" };

type Registration = { name: string; tokenHash: string; codeHash: string; tasks: string[]; labels: string[] };

function setUp(register: (body: Registration) => Response) {
  let copied = "";
  vi.stubGlobal("navigator", {
    userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)",
    clipboard: { writeText: vi.fn(async (text: string) => { copied = text; }) },
  });
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init?: RequestInit) => {
    if (init?.method === "POST") return register(JSON.parse(String(init.body)));
    if (_url.endsWith("agents/signers")) return Response.json({ items: [signer] });
    return Response.json({ mode: "managed", checksums: true, downloads: [], items: [] });
  }));
  render(<Agents lang="en" identity={admin} back={() => {}} initialTab="machines" />);
  return () => copied;
}

const hash = async (value: string) => {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(value)));
  return Array.from(digest, (byte) => byte.toString(16).padStart(2, "0")).join("");
};

test("the install command shows its one-time code and register and copy copies exactly that", async () => {
  await i18n.changeLanguage("en");
  let registration: Registration | undefined;
  const copied = setUp((body) => {
    registration = body;
    return new Response(null, { status: 204 });
  });

  // The browser's operating system is preselected.
  expect((await screen.findByRole("radio", { name: /macOS/ }) as HTMLInputElement).checked).toBe(true);
  fireEvent.change(screen.getByLabelText("Agent name"), { target: { value: "Mac Agent" } });
  fireEvent.change(screen.getByLabelText("Labels"), { target: { value: "Mac, build" } });
  const preview = screen.getByLabelText("Install command preview").textContent ?? "";
  const code = /--code ([0-9a-f]{64}) /.exec(preview)?.[1] ?? "";
  expect(preview).toBe(`curl -fsSL https://flow.example/api/agent/v1/install.sh | sh -s -- --url https://flow.example --name mac-agent --code ${code} --allow-commands --signer ${signer.publicKey}`);

  fireEvent.click(screen.getByRole("button", { name: "Register and copy" }));
  await screen.findByRole("status");
  expect(copied()).toBe(preview);
  expect(screen.getByLabelText("Install command").textContent).toBe(preview);
  // The server received only the code's hash; the agent makes its own key.
  expect(registration).toEqual({ name: "mac-agent", codeHash: await hash(code), tasks: ["version-check"], labels: ["mac", "build"] });
});

test("a failed registration is reported next to the button", async () => {
  await i18n.changeLanguage("en");
  setUp(() => Response.json({ error: "agent_registration_conflict" }, { status: 409 }));
  fireEvent.change(await screen.findByLabelText("Agent name"), { target: { value: "mac-agent" } });
  fireEvent.click(screen.getByRole("button", { name: "Register and copy" }));
  expect((await screen.findByRole("alert")).textContent).toMatch(/already in use.*not registered/);
  expect(screen.queryByLabelText("Install command")).toBeNull();
});

test("an administrator opens a new install command for a registered agent", async () => {
  await i18n.changeLanguage("en");
  const calls: [string, string, string][] = [];
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (X11; Linux x86_64)", clipboard: { writeText: vi.fn() } });
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("agents/signers")) return Response.json({ items: [signer] });
    if (init?.method && init.method !== "GET") {
      calls.push([init.method, url, String(init.body)]);
      return new Response(null, { status: 204 });
    }
    return Response.json({ mode: "managed", checksums: true, downloads: [], items: [
      { name: "win-01", online: false, commands: true, version: "1.0.0", lastSeen: "2026-12-04T03:00:00Z", platform: "windows", architecture: "amd64", tasks: ["version-check"], labels: ["gpu"], enrolling: false },
    ] });
  }));
  render(<Agents lang="en" identity={admin} back={() => {}} initialTab="machines" />);
  expect(await screen.findByText("gpu")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "New install command for win-01" }));
  const command = (await screen.findByLabelText("Install command")).textContent ?? "";
  const code = /-Code ([0-9a-f]{64}) /.exec(command)?.[1] ?? "";
  expect(command).toBe(`& ([scriptblock]::Create((irm https://flow.example/api/agent/v1/install.ps1))) -Url https://flow.example -Name win-01 -Code ${code} -AllowCommands -Signer ${signer.publicKey}`);
  expect(calls[0]).toEqual(["POST", "/api/v1/agents/win-01/enrollment", JSON.stringify({ codeHash: await hash(code) })]);
  // No connection file: the browser holds no credential for this agent.
  expect(screen.queryByRole("button", { name: /connection file/ })).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "Edit labels of win-01" }));
  fireEvent.change(screen.getByLabelText("Labels"), { target: { value: "gpu, Windows" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls[1]).toEqual(["PUT", "/api/v1/agents/win-01/labels", JSON.stringify({ labels: ["gpu", "windows"] })]));

  // The allowed task list is shown and editable; an empty list is refused.
  expect(screen.getByText(/Named tasks: version-check/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Edit allowed tasks of win-01" }));
  fireEvent.change(screen.getByLabelText("Named tasks"), { target: { value: " " } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  expect(await screen.findByText(/Enter 1 to 32 task names/)).toBeTruthy();
  expect(calls).toHaveLength(2);
  fireEvent.change(screen.getByLabelText("Named tasks"), { target: { value: "version-check, run-backup" } });
  fireEvent.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => expect(calls[2]).toEqual(["PUT", "/api/v1/agents/win-01/tasks", JSON.stringify({ tasks: ["version-check", "run-backup"] })]));
});

test("remote commands need a registered passkey before registering", async () => {
  await i18n.changeLanguage("en");
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (X11; Linux x86_64)", clipboard: { writeText: vi.fn() } });
  vi.stubGlobal("fetch", vi.fn(async (url: string) =>
    url.endsWith("agents/signers") ? Response.json({ items: [] }) : Response.json({ mode: "managed", checksums: true, downloads: [], items: [] })));
  render(<Agents lang="en" identity={admin} back={() => {}} initialTab="machines" />);
  fireEvent.change(await screen.findByLabelText("Agent name"), { target: { value: "build-01" } });
  expect(screen.getByText("Register a passkey before allowing remote commands.")).toBeTruthy();
  expect((screen.getByRole("button", { name: "Register and copy" }) as HTMLButtonElement).disabled).toBe(true);
  // Without remote commands no passkey is needed.
  fireEvent.click(screen.getByRole("checkbox", { name: /Allow remote commands/ }));
  expect((screen.getByRole("button", { name: "Register and copy" }) as HTMLButtonElement).disabled).toBe(false);
});

test("revoking an agent asks for confirmation before deleting", async () => {
  await i18n.changeLanguage("en");
  const deletes: string[] = [];
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (X11; Linux x86_64)", clipboard: { writeText: vi.fn() } });
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("agents/signers")) return Response.json({ items: [signer] });
    if (init?.method === "DELETE") {
      deletes.push(url);
      return new Response(null, { status: 204 });
    }
    return Response.json({
      mode: "managed", checksums: true, downloads: [],
      items: [{ name: "win-01", online: false, commands: true, version: "1.0.0", lastSeen: "2026-12-04T03:00:00Z", platform: "windows", architecture: "amd64", tasks: ["version-check"], labels: [], enrolling: false }],
    });
  }));
  render(<Agents lang="en" identity={admin} back={() => {}} initialTab="machines" />);
  fireEvent.click(await screen.findByRole("button", { name: "Revoke win-01" }));
  await screen.findByRole("dialog", { name: "Revoke agent?" });
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(deletes).toHaveLength(0);

  fireEvent.click(screen.getByRole("button", { name: "Revoke win-01" }));
  const dialog = await screen.findByRole("dialog", { name: "Revoke agent?" });
  const confirmBtn = dialog.querySelector("button.destructive") as HTMLButtonElement;
  fireEvent.click(confirmBtn);
  await waitFor(() => expect(deletes).toEqual(["/api/v1/agents/win-01"]));
});
