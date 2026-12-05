import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { App } from "./App";
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});
test("signed-out visitors see sign-in with sign-up options, in Korean too", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) =>
      Promise.resolve(
        url.endsWith("auth/me")
          ? new Response(JSON.stringify({ error: "sign_in_required" }), {
              status: 401,
            })
          : new Response(
              JSON.stringify({
                signup: true,
                email: true,
                google: true,
                passwordReset: true,
                termsUrl: "https://example.test/terms",
                privacyUrl: "https://example.test/privacy",
                termsVersion: "1",
                privacyVersion: "1",
              }),
            ),
      ),
    ),
  );
  render(<App />);
  await screen.findByRole("heading", { name: "Sign in to BrightFlow" });
  await screen.findByRole("button", { name: "Continue with Google" });
  fireEvent.click(screen.getByRole("button", { name: "Create an account" }));
  await screen.findByRole("heading", {
    name: "Create your BrightFlow account",
  });
  fireEvent.change(screen.getByLabelText("Language"), {
    target: { value: "ko" },
  });
  await screen.findByRole("heading", { name: "BrightFlow 계정 만들기" });
});
test("without email delivery, sign-up offers only Google after consent", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) =>
      Promise.resolve(
        url.endsWith("auth/me")
          ? new Response(JSON.stringify({ error: "sign_in_required" }), {
              status: 401,
            })
          : new Response(
              JSON.stringify({
                signup: true,
                email: false,
                google: true,
                passwordReset: false,
                termsUrl: "https://example.test/terms",
                privacyUrl: "https://example.test/privacy",
                termsVersion: "1",
                privacyVersion: "1",
              }),
            ),
      ),
    ),
  );
  render(<App />);
  fireEvent.click(
    await screen.findByRole("button", { name: "Create an account" }),
  );
  await screen.findByRole("heading", {
    name: "Create your BrightFlow account",
  });
  expect(screen.queryByLabelText("Email")).toBeNull();
  const google = screen.getByRole("button", { name: "Continue with Google" });
  expect(google).toHaveProperty("disabled", true);
  fireEvent.click(screen.getByRole("checkbox"));
  expect(google).toHaveProperty("disabled", false);
});
test("an unreachable server offers retry", async () => {
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("offline")));
  render(<App />);
  await screen.findByRole("button", { name: /Try again|다시 시도/ });
});

test("Agents navigation shows workspace presence and the selected native installer", async () => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url.endsWith("auth/me")) {
      return Response.json({ role: "Administrator", workspace: "Demo", workspaceId: "demo" });
    }
    if (url.endsWith("account/workspaces")) return Response.json({ items: [] });
    return Response.json({
      mode: "managed", checksums: true,
      items: [{ name: "runner-01", online: true, lastSeen: "2026-12-04T03:00:00Z", platform: "linux", architecture: "amd64", tasks: ["version-check"] }],
      downloads: [{ platform: "darwin", architecture: "arm64" }],
    });
  }));
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), { target: { value: "en" } });
  fireEvent.click(await screen.findByRole("button", { name: /^Agents$/ }));
  await screen.findByText("runner-01");
  await screen.findByText("Online");
  fireEvent.change(screen.getByLabelText("Operating system"), { target: { value: "darwin" } });
  fireEvent.change(screen.getByLabelText("Processor"), { target: { value: "arm64" } });
  expect(screen.getByRole("link", { name: /Download x64|Download ARM64/ }).getAttribute("href"))
    .toBe("/api/v1/agents/downloads/brightflow-agent-darwin-arm64");
});
