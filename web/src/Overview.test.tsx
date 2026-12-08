import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Overview } from "./Overview";
import type { Identity } from "./api/client";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  localStorage.clear();
});

const admin: Identity = {
  email: "admin@example.test",
  role: "Administrator",
  workspace: "Acme",
  workspaceId: "ws-1",
  timezone: "UTC",
  policiesPending: false,
};

const viewer: Identity = {
  ...admin,
  role: "Viewer",
};

test("shows 0 of 4 done and Connect an app button when nothing is configured", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("workspace/usage")) {
        return Response.json({
          connections: 0,
          activeWorkflows: 0,
          monthlyExecutions: 0,
          limits: { connections: 0, activeWorkflows: 3, monthlyExecutions: 100 },
        });
      }
      return Response.json({ items: [] });
    }),
  );

  render(
    <Overview
      lang="en"
      identity={admin}
      notice=""
      error=""
      onSignOut={() => {}}
    />,
  );
  await screen.findByText("0 of 4 done");
  expect(
    screen.getByRole("button", { name: "Connect an app" }),
  ).toBeTruthy();
});

test("shows completion message when all required steps are done and persists hide", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("workspace/usage")) {
        return Response.json({
          connections: 1,
          activeWorkflows: 1,
          monthlyExecutions: 1,
          limits: { connections: 0, activeWorkflows: 3, monthlyExecutions: 100 },
        });
      }
      return Response.json({ items: [{ id: "1" }] });
    }),
  );

  const { unmount } = render(
    <Overview
      lang="en"
      identity={admin}
      notice=""
      error=""
      onSignOut={() => {}}
    />,
  );
  await screen.findByText("Setup is complete. Your workflows are running.");
  fireEvent.click(screen.getByRole("button", { name: "Hide" }));
  expect(
    screen.queryByText("Setup is complete. Your workflows are running."),
  ).toBeNull();
  unmount();

  render(
    <Overview
      lang="en"
      identity={admin}
      notice=""
      error=""
      onSignOut={() => {}}
    />,
  );
  expect(screen.queryByRole("heading", { name: "Get started" })).toBeNull();
  expect(
    screen.getByRole("button", { name: "Show setup guide" }),
  ).toBeTruthy();
});

test("Viewer does not see Create a workflow button or invite step", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("workspace/usage")) {
        return Response.json({
          connections: 0,
          activeWorkflows: 0,
          monthlyExecutions: 0,
          limits: { connections: 0, activeWorkflows: 3, monthlyExecutions: 100 },
        });
      }
      return Response.json({ items: [] });
    }),
  );

  render(
    <Overview
      lang="en"
      identity={viewer}
      notice=""
      error=""
      onSignOut={() => {}}
    />,
  );
  await screen.findByText("0 of 4 done");
  expect(
    screen.queryByRole("button", { name: "Create a workflow" }),
  ).toBeNull();
  expect(screen.queryByText("Invite a teammate (optional)")).toBeNull();
});

test("shows Could not check if workflows request fails while keeping other steps", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.endsWith("workspace/usage")) {
        return Response.json({
          connections: 1,
          activeWorkflows: 0,
          monthlyExecutions: 0,
          limits: { connections: 0, activeWorkflows: 3, monthlyExecutions: 100 },
        });
      }
      if (url.endsWith("workflows")) {
        return Response.json({ error: "failed" }, { status: 500 });
      }
      return Response.json({ items: [] });
    }),
  );

  render(
    <Overview
      lang="en"
      identity={admin}
      notice=""
      error=""
      onSignOut={() => {}}
    />,
  );
  await screen.findByText("Could not check");
  expect(screen.getByText("1 of 4 done")).toBeTruthy();
});
