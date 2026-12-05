import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { App } from "./App";
import { agentName, installCommand, validInstallDir } from "./Agents";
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
      items: [{ name: "runner-01", online: true, lastSeen: "2026-12-04T03:00:00Z", platform: "linux", architecture: "amd64", tasks: ["version-check"], labels: [], enrolling: false }],
      downloads: [{ platform: "darwin", architecture: "arm64" }],
    });
  }));
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), { target: { value: "en" } });
  fireEvent.click(await screen.findByRole("button", { name: /^Agents$/ }));
  await screen.findByText("runner-01");
  await screen.findByText("Online");
  // The install command is visible before registration, with placeholders.
  expect(screen.getByLabelText("Install command preview").textContent)
    .toContain("install.sh | sudo sh -s -- --url http://localhost:3000 --name <name> --code <code> --allow-commands");
  fireEvent.change(screen.getByLabelText("Agent name"), { target: { value: "build-01" } });
  fireEvent.click(screen.getByRole("radio", { name: /Windows/ }));
  expect(screen.getByLabelText("Install command preview").textContent)
    .toContain("install.ps1))) -Url http://localhost:3000 -Name build-01 -Code <code> -AllowCommands");
  fireEvent.click(screen.getByRole("radio", { name: /macOS/ }));
  fireEvent.click(screen.getByRole("radio", { name: /ARM64/ }));
  expect(screen.getByRole("link", { name: /Download x64|Download ARM64/ }).getAttribute("href"))
    .toBe("/api/v1/agents/downloads/brightflow-agent-darwin-arm64");
});

test("typed agent names are converted to the allowed format", () => {
  expect(agentName("Seans MacBook_Pro")).toBe("seans-macbook-pro");
  expect(agentName("01 Build.Server")).toBe("build-server");
  expect(agentName("빌드서버-01")).toBe("");
  expect(agentName("a".repeat(80))).toHaveLength(63);
});

test("install commands carry the host's consent to remote commands", () => {
  const token = "a".repeat(64);
  expect(installCommand("linux", "https://flow.example", "build-01", token, true)).toBe(
    `curl -fsSL https://flow.example/api/agent/v1/install.sh | sudo sh -s -- --url https://flow.example --name build-01 --code ${token} --allow-commands`,
  );
  expect(installCommand("darwin", "https://flow.example", "mac-01", token, false)).toBe(
    `curl -fsSL https://flow.example/api/agent/v1/install.sh | sh -s -- --url https://flow.example --name mac-01 --code ${token}`,
  );
  expect(installCommand("darwin", "https://flow.example", "mac-01", token, true, "~/work/agent")).toBe(
    `curl -fsSL https://flow.example/api/agent/v1/install.sh | sh -s -- --url https://flow.example --name mac-01 --code ${token} --allow-commands --dir ~/work/agent`,
  );
  expect(validInstallDir("~/work/agent") && validInstallDir("/opt/agent") && validInstallDir("")).toBe(true);
  expect(validInstallDir("work/agent") || validInstallDir("~/my agent") || validInstallDir("/tmp/$(id)")).toBe(false);
  expect(installCommand("windows", "https://flow.example", "win-01", token, true)).toBe(
    `& ([scriptblock]::Create((irm https://flow.example/api/agent/v1/install.ps1))) -Url https://flow.example -Name win-01 -Code ${token} -AllowCommands`,
  );
});

test("an administrator runs a command on an agent and sees its output", async () => {
  const runs: unknown[] = [];
  const fetch = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("auth/me")) {
      return Response.json({ role: "Administrator", workspace: "Demo", workspaceId: "demo" });
    }
    if (url.endsWith("account/workspaces")) return Response.json({ items: [] });
    if (url.endsWith("agents/build-01/runs/2/cancel")) {
      expect(init?.method).toBe("POST");
      Object.assign(runs[0] as object, { state: "cancelled", finishedAt: "2026-12-04T03:00:09Z" });
      return new Response(null, { status: 204 });
    }
    if (url.endsWith("agents/build-01/runs")) {
      if (init?.method === "POST") {
        expect(JSON.parse(String(init.body))).toEqual({ command: "uname -a" });
        if (runs.length === 0) runs.unshift({
          id: "1", command: "uname -a", workflow: false, requestedBy: "Sean", state: "succeeded", exitCode: 0,
          output: "Linux build-01\n", requestedAt: "2026-12-04T03:00:00Z",
          startedAt: "2026-12-04T03:00:01Z", finishedAt: "2026-12-04T03:00:02Z",
        });
        return Response.json({ id: "1" }, { status: 202 });
      }
      return Response.json({ items: runs });
    }
    if (url.endsWith("/runs")) return Response.json({ items: [] });
    return Response.json({
      mode: "managed", checksums: true, downloads: [],
      items: [
        { name: "build-01", online: true, commands: true, version: "1.0.0", lastSeen: "2026-12-04T03:00:00Z", platform: "linux", architecture: "amd64", tasks: ["version-check"], labels: [], enrolling: false },
        { name: "locked", online: true, commands: false, version: "1.0.0", lastSeen: "2026-12-04T03:00:00Z", platform: "windows", architecture: "amd64", tasks: ["version-check"], labels: [], enrolling: false },
      ],
    });
  });
  vi.stubGlobal("fetch", fetch);
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), { target: { value: "en" } });
  fireEvent.click(await screen.findByRole("button", { name: /^Agents$/ }));
  await screen.findByText("build-01");
  expect(screen.getByText("Commands not allowed")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Commands on locked" }));
  await screen.findByText(/does not allow remote commands/);
  expect(screen.getByLabelText("Command (PowerShell)")).toHaveProperty("disabled", true);

  fireEvent.click(screen.getByRole("button", { name: "Commands on build-01" }));
  fireEvent.change(await screen.findByLabelText("Command (sh)"), { target: { value: "uname -a" } });
  fireEvent.click(screen.getByRole("button", { name: "Run" }));
  await screen.findByText("Succeeded");
  expect(screen.getByText("Linux build-01")).toBeTruthy();
  expect(screen.getByText("By Sean")).toBeTruthy();

  // A long command shows its output while it runs and can be stopped.
  runs.unshift({
    id: "2", command: "sleep 600", workflow: false, requestedBy: "Sean", state: "running", exitCode: null,
    output: "partial output\n", requestedAt: "2026-12-04T03:00:05Z", startedAt: "2026-12-04T03:00:06Z", finishedAt: null,
  });
  fireEvent.change(screen.getByLabelText("Command (sh)"), { target: { value: "uname -a" } });
  fireEvent.click(screen.getByRole("button", { name: "Run" }));
  await screen.findByText("partial output");
  fireEvent.click(screen.getByRole("button", { name: "Stop sleep 600" }));
  await screen.findByText("Stopped");
  expect(screen.queryByRole("button", { name: "Stop sleep 600" })).toBeNull();
});
