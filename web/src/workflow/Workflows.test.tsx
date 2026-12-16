import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Workflows } from "./Workflows";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

test("Workflows shows status badges, Never run, and debounces search queries", async () => {
  const urls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      urls.push(url);
      if (url.includes("q=missing")) {
        return Response.json({ items: [] });
      }
      if (url.includes("q=ping")) {
        return Response.json({
          items: [
            {
              id: "w1",
              name: "Morning ping",
              latestVersion: 2,
              createdAt: "2026-12-01T00:00:00Z",
              active: true,
              activeVersion: 2,
              triggerKind: "schedule",
            },
          ],
        });
      }
      return Response.json({
        items: [
          {
            id: "w1",
            name: "Morning ping",
            latestVersion: 2,
            createdAt: "2026-12-01T00:00:00Z",
            active: true,
            activeVersion: 2,
            triggerKind: "schedule",
          },
          {
            id: "w2",
            name: "Draft flow",
            latestVersion: 1,
            createdAt: "2026-12-02T00:00:00Z",
            active: false,
          },
        ],
      });
    }),
  );

  render(<Workflows lang="en" role="Editor" back={() => {}} />);
  await screen.findByText("Active · v2");
  expect(screen.getByText("Off", { selector: ".pill" })).toBeTruthy();
  expect(screen.getAllByText("Never run")).toHaveLength(2);

  vi.useFakeTimers();
  const input = screen.getByRole("searchbox", { name: "Search workflows" });
  fireEvent.change(input, { target: { value: "missing" } });
  await vi.advanceTimersByTimeAsync(350);
  vi.useRealTimers();

  await screen.findByText("No workflows match “missing”.");
  expect(urls.some((u) => u.includes("workflows?q=missing"))).toBe(true);
});

test("Workflow tiles show outcome borders, schedule, failures, filters and delete", async () => {
  const now = new Date();
  const later = new Date(now);
  later.setHours(23, 59, 0, 0);
  const nextWeek = new Date(now.getTime() + 7 * 86400_000);
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      calls.push((init?.method ?? "GET") + " " + url);
      if (init?.method === "DELETE") return new Response(null, { status: 204 });
      return Response.json({
        items: [
          {
            id: "w1",
            name: "Healthy",
            latestVersion: 1,
            createdAt: "2026-12-01T00:00:00Z",
            active: true,
            activeVersion: 1,
            triggerKind: "schedule",
            nextRunAt: later.toISOString(),
            lastExecution: {
              id: "e1",
              status: "succeeded",
              createdAt: new Date(now.getTime() - 3600_000).toISOString(),
            },
            runs24h: 3,
            failed24h: 0,
          },
          {
            id: "w2",
            name: "Broken",
            latestVersion: 1,
            createdAt: "2026-12-01T00:00:00Z",
            active: true,
            activeVersion: 1,
            triggerKind: "schedule",
            nextRunAt: nextWeek.toISOString(),
            lastExecution: {
              id: "e2",
              status: "failed",
              createdAt: new Date(now.getTime() - 600_000).toISOString(),
            },
            runs24h: 2,
            failed24h: 1,
          },
          {
            id: "w3",
            name: "Fresh",
            latestVersion: 1,
            createdAt: "2026-12-01T00:00:00Z",
            active: false,
            startType: "core.schedule",
            schedule: { cron: "0 10 * * 1-5", timeZone: "Asia/Seoul" },
            runs24h: 0,
            failed24h: 0,
          },
        ],
      });
    }),
  );

  render(<Workflows lang="en" role="Editor" back={() => {}} />);
  await screen.findByText("Healthy");
  const tiles = screen.getAllByTestId("workflow-tile");
  expect(tiles.map((tile) => tile.getAttribute("data-state"))).toEqual([
    "succeeded",
    "failed",
    "never",
  ]);
  expect(tiles[0].textContent).toContain("Next run today at");
  expect(tiles[0].textContent).toContain("3 runs in 24h");
  expect(tiles[1].textContent).toContain("1 failed");
  expect(tiles[1].textContent).not.toContain("today");
  expect(tiles[2].textContent).toContain("Never run");
  expect(tiles[2].textContent).toContain("Off");
  // An inactive scheduled workflow still shows its schedule.
  expect(tiles[2].textContent).toContain("Schedule");
  expect(tiles[2].textContent).toContain("Weekdays 10:00");
  expect(tiles[2].textContent).not.toContain("Manual runs");
  expect(tiles[2].querySelector(".tileNext")).toBeNull();

  // Summary: 3 workflows, 2 active, 1 with failures, 1 runs later today.
  const stats = Array.from(document.querySelectorAll(".dashboardStat")).map(
    (s) => s.textContent,
  );
  expect(stats).toEqual([
    "3Workflows",
    "2Active",
    "1With failures (24h)",
    "1Run later today",
  ]);

  fireEvent.click(screen.getByRole("radio", { name: "Failures" }));
  expect(screen.getAllByTestId("workflow-tile")).toHaveLength(1);
  expect(screen.getByText("Broken")).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: "Today" }));
  expect(screen.getAllByTestId("workflow-tile")).toHaveLength(1);
  expect(screen.getByText("Healthy")).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: "Off" }));
  expect(screen.getByText("Fresh")).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: "All" }));

  // Delete asks first; cancelling keeps the tile.
  const deleteButtons = screen.getAllByRole("button", {
    name: "Delete workflow",
  });
  fireEvent.click(deleteButtons[1]);
  fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
  expect(calls.some((c) => c.startsWith("DELETE"))).toBe(false);
  fireEvent.click(deleteButtons[1]);
  const confirm = (
    await screen.findAllByRole("button", { name: "Delete workflow" })
  ).find((b) => b.className.includes("destructive"))!;
  fireEvent.click(confirm);
  await vi.waitFor(() =>
    expect(screen.getAllByTestId("workflow-tile")).toHaveLength(2),
  );
  expect(calls).toContain("DELETE /api/v1/workflows/w2");
  expect(screen.queryByText("Broken")).toBeNull();
});

test("Viewers see no delete or new-workflow controls", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({
        items: [
          {
            id: "w1",
            name: "Read only",
            latestVersion: 1,
            createdAt: "2026-12-01T00:00:00Z",
            runs24h: 0,
            failed24h: 0,
          },
        ],
      }),
    ),
  );
  render(<Workflows lang="en" role="Viewer" back={() => {}} />);
  await screen.findByText("Read only");
  expect(screen.queryByRole("button", { name: "Delete workflow" })).toBeNull();
  expect(screen.queryByRole("button", { name: "New workflow" })).toBeNull();
});
