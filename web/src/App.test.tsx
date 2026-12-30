import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { App } from "./App";
import { agentName, installCommand, validInstallDir } from "./Agents";
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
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
    if (url.endsWith("agents/signers")) return Response.json({ items: [{ id: "s1", name: "Mac", owner: "", mine: true, credentialId: "Y3JlZA", publicKey: "PUBKEY", createdAt: "2026-12-06T00:00:00Z" }] });
    return Response.json({
      mode: "managed", checksums: true,
      items: [{ name: "runner-01", online: true, lastSeen: "2026-12-04T03:00:00Z", platform: "linux", architecture: "amd64", tasks: ["version-check"], labels: [], enrolling: false }],
      downloads: [{ platform: "darwin", architecture: "arm64" }],
    });
  }));
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), { target: { value: "en" } });
  fireEvent.click(await screen.findByRole("button", { name: /^Agents$/ }));
  fireEvent.click(await screen.findByRole("tab", { name: /Machine agents/ }));
  await screen.findByText("runner-01");
  await screen.findByText("Online");
  // The install command is visible before registration, with placeholders.
  expect(screen.getByLabelText("Install command preview").textContent)
    .toContain("install.sh | sudo sh -s -- --url http://localhost:3000 --name <name> --code <code> --allow-commands --signer PUBKEY");
  fireEvent.change(screen.getByLabelText("Agent name"), { target: { value: "build-01" } });
  fireEvent.click(screen.getByRole("radio", { name: /Windows/ }));
  expect(screen.getByLabelText("Install command preview").textContent)
    .toContain("install.ps1))) -Url http://localhost:3000 -Name build-01 -Code <code> -AllowCommands -Signer PUBKEY");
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
  const bytes = (text: string) => new TextEncoder().encode(text).buffer;
  const get = vi.fn(async () => ({
    rawId: bytes("cred"),
    response: { authenticatorData: bytes("auth"), clientDataJSON: bytes("{}"), signature: bytes("sig") },
  }));
  Object.defineProperty(navigator, "credentials", { value: { get }, configurable: true });
  const runs: unknown[] = [];
  const fetch = vi.fn(async (url: string, init?: RequestInit) => {
    if (url.endsWith("auth/me")) {
      return Response.json({ role: "Administrator", workspace: "Demo", workspaceId: "demo" });
    }
    if (url.endsWith("account/workspaces")) return Response.json({ items: [] });
    if (url.endsWith("agents/signers")) return Response.json({ items: [{ id: "s1", name: "Mac", owner: "", mine: true, credentialId: "Y3JlZA", publicKey: "PUBKEY", createdAt: "2026-12-06T00:00:00Z" }] });
    if (url.endsWith("agents/build-01/runs/2/cancel")) {
      expect(init?.method).toBe("POST");
      Object.assign(runs[0] as object, { state: "cancelled", finishedAt: "2026-12-04T03:00:09Z" });
      return new Response(null, { status: 204 });
    }
    if (url.endsWith("agents/build-01/runs")) {
      if (init?.method === "POST") {
        // The command travels inside the passkey-signed payload.
        const { approval } = JSON.parse(String(init.body));
        const payload = JSON.parse(approval.payload);
        expect(payload).toMatchObject({ v: 1, type: "run", steps: [{ agent: "build-01", command: "uname -a" }] });
        expect(approval.signature).toBe("c2ln");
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
  fireEvent.click(await screen.findByRole("tab", { name: /Machine agents/ }));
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

test("password sign-in finishes with the six-digit code sent by email", async () => {
  let signedIn = false;
  const posts: { url: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, init?: RequestInit) => {
    if (init?.method === "POST") posts.push({ url, body: JSON.parse(String(init.body)) });
    if (url.endsWith("auth/me")) {
      return signedIn
        ? Response.json({ role: "Administrator", workspace: "Demo", workspaceId: "demo" })
        : Response.json({ error: "sign_in_required" }, { status: 401 });
    }
    if (url.endsWith("auth/options")) return Response.json({ signup: true, email: true, google: false, passwordReset: true, termsUrl: "", privacyUrl: "", termsVersion: "1", privacyVersion: "1" });
    if (url.endsWith("auth/login")) return Response.json({ verification: "email", challenge: "ch-1" }, { status: 202 });
    if (url.endsWith("auth/login/code")) {
      const { code } = JSON.parse(String(init?.body));
      if (code !== "123456") return Response.json({ error: "login_code_invalid" }, { status: 401 });
      signedIn = true;
      return new Response(null, { status: 204 });
    }
    return Response.json({ items: [] });
  }));
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), { target: { value: "en" } });
  await screen.findByRole("heading", { name: "Sign in to BrightFlow" });
  fireEvent.change(await screen.findByLabelText("Email address"), { target: { value: "a@example.test" } });
  fireEvent.change(screen.getByLabelText("Password"), { target: { value: "secret" } });
  fireEvent.click(screen.getByRole("button", { name: "Sign in" }));
  await screen.findByRole("heading", { name: "Check your email" });
  const input = screen.getByLabelText("Verification code");
  expect(input.getAttribute("autocomplete")).toBe("one-time-code");
  fireEvent.change(input, { target: { value: "12-34-50" } });
  fireEvent.click(screen.getByRole("button", { name: "Verify and sign in" }));
  await screen.findByText(/code is not correct/);
  fireEvent.change(input, { target: { value: "123456" } });
  fireEvent.click(screen.getByRole("button", { name: "Verify and sign in" }));
  await vi.waitFor(() => expect(signedIn).toBe(true));
  expect(posts.filter((p) => p.url.endsWith("auth/login/code")).map((p) => p.body)).toEqual([
    { challenge: "ch-1", code: "123450" },
    { challenge: "ch-1", code: "123456" },
  ]);
});
test("a signed-in account accepts changed policies before using BrightFlow", async () => {
  let pending = true;
  const posted: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string, init?: RequestInit) => {
      if (url.endsWith("auth/me"))
        return Promise.resolve(
          new Response(
            JSON.stringify({
              email: "ada@example.test",
              workspace: "Ada",
              workspaceId: "00000000-0000-4000-8000-000000000001",
              timezone: "UTC",
              role: "Administrator",
              policiesPending: pending,
            }),
          ),
        );
      if (url.endsWith("auth/options"))
        return Promise.resolve(
          new Response(
            JSON.stringify({
              signup: true,
              email: true,
              google: false,
              passwordReset: true,
              termsUrl: "https://example.test/terms",
              privacyUrl: "https://example.test/privacy",
              termsVersion: "2026-12",
              privacyVersion: "2026-11",
            }),
          ),
        );
      if (url.endsWith("account/policies")) {
        posted.push(JSON.parse(String(init?.body)));
        pending = false;
        return Promise.resolve(new Response(null, { status: 204 }));
      }
      if (url.endsWith("account/workspaces"))
        return Promise.resolve(new Response(JSON.stringify({ items: [] })));
      return Promise.resolve(
        new Response(
          JSON.stringify({ error: "policies_acceptance_required" }),
          { status: 403 },
        ),
      );
    }),
  );
  render(<App />);
  await screen.findByRole("heading", { name: "Our policies have changed" });
  // Navigation stays hidden until the policies are accepted.
  expect(screen.queryByRole("navigation")).toBeNull();
  fireEvent.change(screen.getByLabelText("Language"), {
    target: { value: "ko" },
  });
  await screen.findByRole("heading", { name: "약관이 변경되었습니다" });
  const agree = await screen.findByRole("button", {
    name: "동의하고 계속하기",
  });
  expect(agree).toHaveProperty("disabled", true);
  fireEvent.click(screen.getByRole("checkbox"));
  fireEvent.click(agree);
  await screen.findByRole("heading", { name: "Ada" });
  expect(posted).toEqual([
    { termsVersion: "2026-12", privacyVersion: "2026-11" },
  ]);
});

test("members page translates roles in Korean while sending English API values", async () => {
  const puts: { url: string; body: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (url.endsWith("auth/me")) {
        return Response.json({
          userId: "u1",
          role: "Administrator",
          workspace: "Demo",
          workspaceId: "demo",
        });
      }
      if (url.endsWith("account/workspaces")) {
        return Response.json({ items: [] });
      }
      if (url.endsWith("members/m2") && init?.method === "PUT") {
        puts.push({ url, body: JSON.parse(String(init.body)) });
        return new Response(null, { status: 204 });
      }
      if (url.endsWith("members")) {
        return Response.json({
          items: [
            {
              id: "m1",
              userId: "u1",
              name: "Ada",
              email: "ada@example.test",
              role: "Administrator",
              joinedAt: "2026-12-01T00:00:00Z",
            },
            {
              id: "m2",
              userId: "u2",
              name: "Bob",
              email: "bob@example.test",
              role: "Viewer",
              joinedAt: "2026-12-02T00:00:00Z",
            },
          ],
        });
      }
      if (url.endsWith("invitations")) {
        return Response.json({ items: [] });
      }
      return Response.json({ items: [] });
    }),
  );
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), {
    target: { value: "ko" },
  });
  fireEvent.click(await screen.findByRole("button", { name: /^구성원$/ }));
  const select = await screen.findByLabelText("Bob의 역할");
  expect(screen.getAllByRole("option", { name: "편집자" }).length).toBeGreaterThan(0);
  fireEvent.change(select, { target: { value: "Editor" } });
  await vi.waitFor(() => expect(puts).toHaveLength(1));
  expect(puts[0].body).toEqual({ role: "Editor" });
});

test("members remove uses ConfirmDialog and only deletes on confirm", async () => {
  const deletes: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (url.endsWith("auth/me")) {
        return Response.json({
          userId: "u1",
          email: "ada@example.test",
          role: "Administrator",
          workspace: "Demo",
          workspaceId: "demo",
        });
      }
      if (url.endsWith("account/workspaces")) {
        return Response.json({ items: [] });
      }
      if (url.includes("members/") && init?.method === "DELETE") {
        deletes.push(url);
        return new Response(null, { status: 204 });
      }
      if (url.endsWith("members")) {
        return Response.json({
          items: [
            {
              id: "m1",
              userId: "u1",
              name: "Ada",
              email: "ada@example.test",
              role: "Administrator",
              joinedAt: "2026-12-01T00:00:00Z",
            },
            {
              id: "m2",
              userId: "u2",
              name: "Bob",
              email: "bob@example.test",
              role: "Viewer",
              joinedAt: "2026-12-02T00:00:00Z",
            },
          ],
        });
      }
      return Response.json({ items: [] });
    }),
  );
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), {
    target: { value: "en" },
  });
  fireEvent.click(await screen.findByRole("button", { name: /^Members$/ }));
  const removeButton = await screen.findByRole("button", { name: "Remove" });
  fireEvent.click(removeButton);
  await screen.findByRole("dialog", { name: "Remove member?" });
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(deletes).toHaveLength(0);

  fireEvent.click(removeButton);
  const dialog = await screen.findByRole("dialog", { name: "Remove member?" });
  const confirmBtn = dialog.querySelector("button.destructive") as HTMLButtonElement;
  fireEvent.click(confirmBtn);
  await vi.waitFor(() => expect(deletes).toHaveLength(1));
});

test("deep link URL opens Executions and sidebar click updates location.pathname", async () => {
  window.history.pushState(null, "", "/executions");
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("auth/me")) {
        return Response.json({
          userId: "u1",
          role: "Administrator",
          workspace: "Demo",
          workspaceId: "demo",
        });
      }
      return Response.json({ items: [] });
    }),
  );
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), {
    target: { value: "en" },
  });
  await screen.findByRole("heading", { name: "Executions" });
  expect(document.title).toContain("Executions");
  fireEvent.click(screen.getAllByRole("button", { name: /^Overview$/ })[0]);
  await screen.findByRole("heading", { name: "Demo" });
  expect(window.location.pathname).toBe("/");
});

test("hides System health menu on hosted servers and falls back from /system", async () => {
  window.history.pushState(null, "", "/system");
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("auth/me")) {
        return Response.json({
          userId: "u1",
          role: "Administrator",
          workspace: "Demo",
          workspaceId: "demo",
          selfHosted: false,
        });
      }
      return Response.json({ items: [] });
    }),
  );
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), {
    target: { value: "en" },
  });
  await screen.findByRole("heading", { name: "Demo" });
  expect(
    screen.queryByRole("button", { name: /^System health$/ }),
  ).toBeNull();
});

test("shows System health menu on self-hosted servers", async () => {
  window.history.pushState(null, "", "/");
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("auth/me")) {
        return Response.json({
          userId: "u1",
          role: "Administrator",
          workspace: "Demo",
          workspaceId: "demo",
          selfHosted: true,
        });
      }
      return Response.json({ items: [] });
    }),
  );
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), {
    target: { value: "en" },
  });
  await screen.findByRole("button", { name: /^System health$/ });
});

test("SaaS mode shows Usage & limits and mobile menu toggle opens and closes on Escape", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("auth/me")) {
        return Response.json({
          userId: "u1",
          role: "Administrator",
          workspace: "Demo",
          workspaceId: "demo",
          selfHosted: false,
        });
      }
      if (url.endsWith("workspace/usage")) {
        return Response.json({
          connections: 1,
          activeWorkflows: 1,
          monthlyExecutions: 10,
          limits: {
            connections: 20,
            activeWorkflows: 20,
            monthlyExecutions: 10000,
          },
        });
      }
      return Response.json({ items: [] });
    }),
  );
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), {
    target: { value: "en" },
  });
  await screen.findByRole("button", { name: /^Usage & limits$/ });
  expect(screen.queryByRole("button", { name: /^System health$/ })).toBeNull();

  const toggle = screen.getByRole("button", { name: "Menu" });
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
  fireEvent.click(toggle);
  expect(toggle.getAttribute("aria-expanded")).toBe("true");
  fireEvent.keyDown(window, { key: "Escape" });
  expect(toggle.getAttribute("aria-expanded")).toBe("false");
});

test("an expired session returns to sign-in and keeps the page", async () => {
  let expired = false;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("auth/options"))
        return Response.json({ signup: false, email: true, google: false, passwordReset: false });
      if (expired)
        return Response.json({ error: "sign_in_required" }, { status: 401 });
      if (url.endsWith("auth/me"))
        return Response.json({ role: "Administrator", workspace: "Demo", workspaceId: "demo" });
      return Response.json({ items: [], open: [], recent: [] });
    }),
  );
  render(<App />);
  fireEvent.change(screen.getByLabelText(/Language|언어/), { target: { value: "en" } });
  await screen.findByRole("button", { name: /^Approvals$/ });
  expired = true;
  fireEvent.click(screen.getByRole("button", { name: /^Approvals$/ }));
  await screen.findByRole("heading", { name: "Sign in to BrightFlow" });
  await screen.findByText("Your session expired. Please sign in again.");
  expect(window.location.pathname).toBe("/approvals");
  window.history.replaceState(null, "", "/");
});
