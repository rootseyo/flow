import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import i18n from "../locale";
import { RunLogs } from "./RunLogs";
import { Workflows } from "./Workflows";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const node = (nodeId: string, position: number, extra: object) => ({
  nodeId,
  position,
  status: "succeeded",
  finishedAt: "2026-12-16T01:00:01Z",
  ...extra,
});

test("RunLogs opens the latest run, shows agent output as a log and follows it", async () => {
  let polls = 0;
  const urls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      urls.push(url);
      if (url.endsWith("/workflows/w1/executions")) {
        return Response.json({
          items: [
            {
              id: "e2",
              workflowId: "w1",
              version: 2,
              status: polls > 0 ? "failed" : "running",
              createdAt: "2026-12-16T01:00:00Z",
              nodes: [],
            },
            {
              id: "e1",
              workflowId: "w1",
              version: 1,
              status: "succeeded",
              createdAt: "2026-12-15T01:00:00Z",
              nodes: [],
            },
          ],
        });
      }
      if (url.endsWith("/executions/e2")) {
        const done = polls++ > 0;
        return Response.json({
          id: "e2",
          workflowId: "w1",
          version: 2,
          status: done ? "failed" : "running",
          createdAt: "2026-12-16T01:00:00Z",
          nodes: done
            ? [
                node("daily", 0, { output: {} }),
                node("run", 1, {
                  status: "failed",
                  errorCode: "agent_task_failed",
                  output: {
                    exitCode: 1,
                    output: "Error: authentication required",
                  },
                }),
              ]
            : [node("daily", 0, { output: {} })],
        });
      }
      if (url.endsWith("/executions/e1")) {
        return Response.json({
          id: "e1",
          workflowId: "w1",
          version: 1,
          status: "succeeded",
          createdAt: "2026-12-15T01:00:00Z",
          nodes: [
            node("run", 1, {
              output: { exitCode: 0, output: "Started blackswan." },
            }),
          ],
        });
      }
      return Response.json({});
    }),
  );
  const onClose = vi.fn();
  render(
    <RunLogs
      workflow={{ id: "w1", name: "Pi · blackswan" }}
      t={i18n.getFixedT("en")}
      lang="en"
      onClose={onClose}
    />,
  );
  // The latest run is chosen and followed while it runs.
  expect(
    await screen.findByText(/following the run until it ends/),
  ).toBeTruthy();
  // Two seconds later it has failed; the agent's one-line output reads as a log.
  const log = await screen.findByText(
    "Error: authentication required",
    {},
    { timeout: 4000 },
  );
  expect(log.tagName).toBe("PRE");
  expect(screen.queryByText(/following the run/)).toBeNull();

  // An older run can be chosen from the list.
  const list = screen.getByRole("list", { name: "Recent runs" });
  fireEvent.click(list.querySelectorAll("button")[1]);
  expect((await screen.findByText("Started blackswan.")).tagName).toBe("PRE");
  expect(urls.filter((u) => u.endsWith("/executions/e1"))).toHaveLength(1);

  fireEvent.click(screen.getByRole("button", { name: "Close" }));
  expect(onClose).toHaveBeenCalled();
}, 10000);

test("RunLogs says when a workflow has not run", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({ items: [] })),
  );
  render(
    <RunLogs
      workflow={{ id: "w1", name: "New" }}
      t={i18n.getFixedT("en")}
      lang="en"
      onClose={() => {}}
    />,
  );
  expect(
    await screen.findByText("This workflow has not run yet."),
  ).toBeTruthy();
});

test("The dashboard opens the logs of a workflow, also for viewers", async () => {
  localStorage.removeItem("brightflow.workflows.view");
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url.includes("/executions")) return Response.json({ items: [] });
      return Response.json({
        items: [
          {
            id: "w1",
            name: "Nightly sync",
            latestVersion: 1,
            createdAt: "2026-12-01T00:00:00Z",
            runs24h: 0,
            failed24h: 0,
          },
        ],
      });
    }),
  );
  render(<Workflows lang="en" role="Viewer" back={() => {}} />);
  await screen.findByText("Nightly sync");
  fireEvent.click(
    screen.getByRole("button", {
      name: "View run logs",
      description: "Nightly sync",
    }),
  );
  expect(
    await screen.findByRole("heading", { name: "Nightly sync" }),
  ).toBeTruthy();
  expect(
    await screen.findByText("This workflow has not run yet."),
  ).toBeTruthy();
});
