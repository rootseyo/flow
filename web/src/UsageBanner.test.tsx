import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { UsageBanner } from "./UsageBanner";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  sessionStorage.clear();
});

function stubUsage(used: number, limit: number) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({
        connections: 0,
        activeWorkflows: 0,
        monthlyExecutions: used,
        limits: {
          connections: 0,
          activeWorkflows: 3,
          monthlyExecutions: limit,
        },
      }),
    ),
  );
}

test("UsageBanner stays hidden below 80% and when limit is 0", async () => {
  stubUsage(79, 100);
  const { unmount } = render(<UsageBanner lang="en" workspaceId="ws-1" />);
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  unmount();

  stubUsage(500, 0);
  render(<UsageBanner lang="en" workspaceId="ws-1" />);
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("UsageBanner shows warning at 80%, alert at 100%, and re-appears on escalation after dismiss", async () => {
  stubUsage(80, 100);
  const { unmount } = render(<UsageBanner lang="en" workspaceId="ws-1" />);
  await screen.findByRole("status");
  fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
  expect(screen.queryByRole("status")).toBeNull();
  unmount();

  // Re-rendering at the same 80% level stays dismissed.
  render(<UsageBanner lang="en" workspaceId="ws-1" />);
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
  expect(screen.queryByRole("status")).toBeNull();
  cleanup();

  // Escalating to 100% shows the alert banner again.
  stubUsage(100, 100);
  render(<UsageBanner lang="en" workspaceId="ws-1" />);
  await screen.findByRole("alert");
});

test("UsageBanner opens the page that shows the usage", async () => {
  for (const [selfHosted, path] of [
    [false, "/usage"],
    [true, "/system"],
  ] as const) {
    stubUsage(80, 100);
    render(<UsageBanner lang="en" workspaceId="ws-1" selfHosted={selfHosted} />);
    fireEvent.click(await screen.findByRole("button", { name: "View usage" }));
    expect(window.location.pathname).toBe(path);
    cleanup();
  }
  window.history.replaceState(null, "", "/");
});
