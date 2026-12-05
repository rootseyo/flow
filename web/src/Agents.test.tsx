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

test("register and copy puts the install command with its token on the clipboard", async () => {
  await i18n.changeLanguage("en");
  let copied = "";
  vi.stubGlobal("navigator", {
    clipboard: { writeText: vi.fn(async (text: string) => { copied = text; }) },
  });
  let registration: { name: string; tokenHash: string } | undefined;
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      registration = JSON.parse(String(init.body));
      return new Response(null, { status: 204 });
    }
    return Response.json({ mode: "managed", checksums: true, downloads: [], items: [] });
  }));
  render(<Agents lang="en" identity={{ role: "Administrator", workspace: "Demo", workspaceId: "demo" } as never} back={() => {}} />);

  fireEvent.change(await screen.findByLabelText("Operating system"), { target: { value: "darwin" } });
  fireEvent.change(screen.getByLabelText("Agent name"), { target: { value: "Mac Agent" } });
  expect(screen.getByLabelText("Install command preview").textContent).toContain("--name mac-agent --token <token>");
  fireEvent.click(screen.getByRole("button", { name: "Register and copy" }));

  await screen.findByRole("status");
  const token = /--token ([0-9a-f]{64})/.exec(copied)?.[1];
  expect(copied).toMatch(/^curl -fsSL https:\/\/flow\.example\/api\/agent\/v1\/install\.sh \| sh -s -- --url https:\/\/flow\.example --name mac-agent --token [0-9a-f]{64} --allow-commands$/);
  // The server received only the hash of the copied token.
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(token)));
  const hash = Array.from(digest, (byte) => byte.toString(16).padStart(2, "0")).join("");
  expect(registration).toMatchObject({ name: "mac-agent", tokenHash: hash });
  expect(screen.getByLabelText("Install command").textContent).toBe(copied);
});
