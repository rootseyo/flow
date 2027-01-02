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

test("A refused deletion keeps the tile and says who may delete it", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === "DELETE"
        ? Response.json(
            { error: "administrator_required_to_delete" },
            { status: 403 },
          )
        : Response.json({
            items: [
              {
                id: "w1",
                name: "Deploy",
                latestVersion: 1,
                createdAt: "2026-12-01T00:00:00Z",
                runs24h: 0,
                failed24h: 0,
              },
            ],
          }),
    ),
  );
  render(<Workflows lang="en" role="Editor" back={() => {}} />);
  await screen.findByText("Deploy");
  fireEvent.click(screen.getByRole("button", { name: "Delete workflow" }));
  fireEvent.click(
    (await screen.findAllByRole("button", { name: "Delete workflow" })).find(
      (b) => b.className.includes("destructive"),
    )!,
  );
  expect((await screen.findByRole("alert")).textContent).toContain(
    "only an administrator can delete it",
  );
  expect(screen.getAllByTestId("workflow-tile")).toHaveLength(1);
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
            name: "Nightly sync",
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
  await screen.findByText("Nightly sync");
  // Needs-attention order: failures first, then healthy, then never run.
  const tiles = screen.getAllByTestId("workflow-tile");
  expect(tiles.map((tile) => tile.getAttribute("data-state"))).toEqual([
    "failed",
    "succeeded",
    "never",
  ]);
  expect(tiles[0].textContent).toContain("Failed");
  expect(tiles[0].textContent).toContain("1 failed");
  expect(tiles[0].textContent).not.toContain("Today");
  expect(tiles[1].textContent).toContain("Healthy");
  expect(tiles[1].textContent).toContain("Today");
  expect(tiles[1].textContent).toContain("3 runs in 24h");
  expect(tiles[2].textContent).toContain("Not run yet");
  expect(tiles[2].textContent).toContain("Never run");
  expect(tiles[2].textContent).toContain("Off");
  // An inactive scheduled workflow still shows its schedule.
  expect(tiles[2].textContent).toContain("Schedule");
  expect(tiles[2].textContent).toContain("Weekdays 10:00");
  expect(tiles[2].textContent).not.toContain("Manual runs");
  expect(tiles[2].textContent).toContain("No runs");

  // Summary: 3 workflows (2 active), none running, 1 with failures,
  // 4 of 5 runs succeeded, 1 runs later today.
  const stats = Array.from(document.querySelectorAll(".dashboardStat")).map(
    (s) => s.textContent,
  );
  expect(stats).toEqual([
    "Workflows32 active",
    "Running now0",
    "With failures (24h)1",
    "Success rate (24h)80%5 runs",
    "Run later today1",
  ]);
  expect(screen.getByRole("radio", { name: /^Failures/ }).textContent).toBe(
    "Failures1",
  );

  fireEvent.click(screen.getByRole("radio", { name: /^Failures/ }));
  expect(screen.getAllByTestId("workflow-tile")).toHaveLength(1);
  expect(screen.getByText("Broken")).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: /^Today/ }));
  expect(screen.getAllByTestId("workflow-tile")).toHaveLength(1);
  expect(screen.getByText("Nightly sync")).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: /^Off/ }));
  expect(screen.getByText("Fresh")).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: /^All/ }));

  // Delete asks first; cancelling keeps the tile.
  const deleteButtons = screen.getAllByRole("button", {
    name: "Delete workflow",
  });
  fireEvent.click(deleteButtons[0]);
  fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
  expect(calls.some((c) => c.startsWith("DELETE"))).toBe(false);
  fireEvent.click(deleteButtons[0]);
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
  expect(screen.queryByRole("button", { name: "Run" })).toBeNull();
});

test("Running workflows hum, sort and switch to a remembered table view", async () => {
  localStorage.removeItem("brightflow.workflows.view");
  const now = Date.now();
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({
        items: [
          {
            id: "a",
            name: "Alpha",
            latestVersion: 1,
            createdAt: "2026-12-01T00:00:00Z",
            lastExecution: {
              id: "e1",
              status: "succeeded",
              createdAt: new Date(now - 7200_000).toISOString(),
            },
            runs24h: 1,
            failed24h: 0,
          },
          {
            id: "b",
            name: "Beta",
            latestVersion: 1,
            createdAt: "2026-12-01T00:00:00Z",
            lastExecution: {
              id: "e2",
              status: "running",
              createdAt: new Date(now - 60_000).toISOString(),
            },
            runs24h: 1,
            failed24h: 0,
          },
        ],
      }),
    ),
  );
  render(<Workflows lang="en" role="Editor" back={() => {}} />);
  await screen.findByText("Alpha");
  let tiles = screen.getAllByTestId("workflow-tile");
  // Running sorts before healthy and carries the humming class.
  expect(tiles.map((tile) => tile.className)).toEqual([
    "workflowTile running",
    "workflowTile succeeded",
  ]);
  expect(tiles[0].getAttribute("aria-busy")).toBe("true");
  expect(document.querySelector(".dashboardStat.live")?.textContent).toBe(
    "Running now1",
  );

  fireEvent.change(screen.getByRole("combobox", { name: "Sort" }), {
    target: { value: "name" },
  });
  tiles = screen.getAllByTestId("workflow-tile");
  expect(tiles.map((tile) => tile.getAttribute("data-state"))).toEqual([
    "succeeded",
    "running",
  ]);

  fireEvent.click(screen.getByRole("radio", { name: "Table" }));
  expect(screen.queryAllByTestId("workflow-tile")).toHaveLength(0);
  const rows = screen.getAllByTestId("workflow-row");
  expect(rows.map((row) => row.getAttribute("data-state"))).toEqual([
    "succeeded",
    "running",
  ]);
  expect(rows[1].textContent).toContain("Running");
  expect(localStorage.getItem("brightflow.workflows.view")).toBe("table");
  cleanup();

  // The choice is remembered on the next visit.
  render(<Workflows lang="en" role="Editor" back={() => {}} />);
  expect(await screen.findAllByTestId("workflow-row")).toHaveLength(2);
  localStorage.removeItem("brightflow.workflows.view");
});

test("Run asks first, starts the active version and shows the run at once", async () => {
  localStorage.removeItem("brightflow.workflows.view");
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        calls.push("POST " + url + " " + String(init.body));
        return Response.json(
          { id: "ex-9", status: "queued", createdAt: new Date().toISOString() },
          { status: 202 },
        );
      }
      return Response.json({
        items: [
          {
            id: "w1",
            name: "Nightly sync",
            latestVersion: 3,
            activeVersion: 2,
            active: true,
            triggerKind: "schedule",
            createdAt: "2026-12-01T00:00:00Z",
            runs24h: 0,
            failed24h: 0,
          },
          {
            id: "w2",
            name: "Draft only",
            latestVersion: 0,
            createdAt: "2026-12-01T00:00:00Z",
            runs24h: 0,
            failed24h: 0,
          },
        ],
      });
    }),
  );
  render(<Workflows lang="en" role="Operator" back={() => {}} />);
  await screen.findByText("Nightly sync");
  // Operators may run but not delete; an unpublished workflow cannot run.
  expect(screen.queryByRole("button", { name: "Delete workflow" })).toBeNull();
  const draft = screen.getAllByRole("button", {
    name: "Run",
    description: "Draft only",
  })[0] as HTMLButtonElement;
  expect(draft.disabled).toBe(true);

  const runIt = screen.getByRole("button", {
    name: "Run",
    description: "Nightly sync",
  });
  fireEvent.click(runIt);
  fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
  expect(calls).toHaveLength(0);

  fireEvent.click(runIt);
  expect(await screen.findByText(/Version 2 runs once/)).toBeTruthy();
  const confirm = screen
    .getAllByRole("button", { name: "Run" })
    .find((b) => b.className.includes("primary"))!;
  fireEvent.click(confirm);
  await vi.waitFor(() =>
    expect(calls).toEqual([
      'POST /api/v1/workflows/w1/versions/2/executions {"input":{}}',
    ]),
  );
  await screen.findByText(/Started “Nightly sync”/);
  const tile = screen.getAllByTestId("workflow-tile")[0];
  expect(tile.getAttribute("data-state")).toBe("running");
  // A running workflow cannot be started twice from the dashboard.
  expect(
    (
      screen.getByRole("button", {
        name: "Run",
        description: "Nightly sync",
      }) as HTMLButtonElement
    ).disabled,
  ).toBe(true);
});

test("A search says it is running and drops the slower answer to older text", async () => {
  localStorage.removeItem("brightflow.workflows.view");
  const item = (id: string, name: string) => ({
    id,
    name,
    latestVersion: 1,
    createdAt: "2026-12-01T00:00:00Z",
  });
  const answers: Record<string, (r: Response) => void> = {};
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) => {
      const q = new URL(url, "http://localhost").searchParams.get("q");
      if (!q)
        return Promise.resolve(Response.json({ items: [item("w1", "First")] }));
      return new Promise<Response>((resolve) => (answers[q] = resolve));
    }),
  );
  render(<Workflows lang="en" role="Editor" back={() => {}} />);
  await screen.findByText("First");
  const input = screen.getByRole("searchbox", { name: "Search workflows" });
  const busy = () => document.querySelector(".staleResults") !== null;
  expect(busy()).toBe(false);

  // Said at once, before the request is even sent.
  fireEvent.change(input, { target: { value: "a" } });
  expect(busy()).toBe(true);
  expect(screen.getByText("Searching…")).toBeTruthy();
  await vi.waitFor(() => expect(answers.a).toBeTruthy());
  fireEvent.change(input, { target: { value: "ab" } });
  await vi.waitFor(() => expect(answers.ab).toBeTruthy());

  answers.ab(Response.json({ items: [item("w2", "Newer")] }));
  await screen.findByText("Newer");
  await screen.findByText("1 workflow found");
  expect(busy()).toBe(false);
  answers.a(Response.json({ items: [item("w3", "Older")] }));
  await new Promise((resolve) => setTimeout(resolve, 50));
  expect(screen.queryByText("Older")).toBeNull();
  expect(screen.getByText("Newer")).toBeTruthy();

  // A failed search stops waiting and says so.
  fireEvent.change(input, { target: { value: "abc" } });
  await vi.waitFor(() => expect(answers.abc).toBeTruthy());
  answers.abc(Response.json({ error: "failed" }, { status: 500 }));
  await screen.findByRole("alert");
  await vi.waitFor(() => expect(busy()).toBe(false));

  // A slower failure for an older query does not replace newer results with an error.
  fireEvent.change(input, { target: { value: "old" } });
  await vi.waitFor(() => expect(answers.old).toBeTruthy());
  fireEvent.change(input, { target: { value: "new" } });
  await vi.waitFor(() => expect(answers.new).toBeTruthy());
  answers.new(Response.json({ items: [item("w4", "Latest")] }));
  await screen.findByText("Latest");
  expect(screen.queryByRole("alert")).toBeNull();
  answers.old(Response.json({ error: "failed" }, { status: 500 }));
  await new Promise((resolve) => setTimeout(resolve, 50));
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.getByText("Latest")).toBeTruthy();
});
