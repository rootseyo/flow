// @vitest-environment jsdom
// @vitest-environment-options {"url":"https://flow.example/"}
import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Agents } from "./Agents";
import i18n from "./locale";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const admin = { role: "Administrator", workspace: "Demo", workspaceId: "demo" } as never;

function setUp(register: (body: { name: string; tokenHash: string }) => Response) {
  let copied = "";
  vi.stubGlobal("navigator", {
    userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)",
    clipboard: { writeText: vi.fn(async (text: string) => { copied = text; }) },
  });
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init?: RequestInit) => {
    if (init?.method === "POST") return register(JSON.parse(String(init.body)));
    return Response.json({ mode: "managed", checksums: true, downloads: [], items: [] });
  }));
  render(<Agents lang="en" identity={admin} back={() => {}} />);
  return () => copied;
}

test("the install command shows its token and register and copy copies exactly that", async () => {
  await i18n.changeLanguage("en");
  let registration: { name: string; tokenHash: string } | undefined;
  const copied = setUp((body) => {
    registration = body;
    return new Response(null, { status: 204 });
  });

  // The browser's operating system is preselected.
  expect((await screen.findByRole("radio", { name: /macOS/ }) as HTMLInputElement).checked).toBe(true);
  fireEvent.change(screen.getByLabelText("Agent name"), { target: { value: "Mac Agent" } });
  const preview = screen.getByLabelText("Install command preview").textContent ?? "";
  const token = /--token ([0-9a-f]{64}) /.exec(preview)?.[1];
  expect(preview).toBe(`curl -fsSL https://flow.example/api/agent/v1/install.sh | sh -s -- --url https://flow.example --name mac-agent --token ${token} --allow-commands`);

  fireEvent.click(screen.getByRole("button", { name: "Register and copy" }));
  await screen.findByRole("status");
  expect(copied()).toBe(preview);
  expect(screen.getByLabelText("Install command").textContent).toBe(preview);
  // The server received only the hash of the token.
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(token)));
  const hash = Array.from(digest, (byte) => byte.toString(16).padStart(2, "0")).join("");
  expect(registration).toEqual({ name: "mac-agent", tokenHash: hash, tasks: ["version-check"] });
});

test("a failed registration is reported next to the button", async () => {
  await i18n.changeLanguage("en");
  setUp(() => Response.json({ error: "agent_registration_conflict" }, { status: 409 }));
  fireEvent.change(await screen.findByLabelText("Agent name"), { target: { value: "mac-agent" } });
  fireEvent.click(screen.getByRole("button", { name: "Register and copy" }));
  expect((await screen.findByRole("alert")).textContent).toMatch(/already in use.*not registered/);
  expect(screen.queryByLabelText("Install command")).toBeNull();
});
