import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { Executions } from "./Executions";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

const summary = {
  id: "ex-1",
  workflowId: "wf-1",
  workflowName: "Sync Jira",
  version: 1,
  status: "failed",
  trigger: { kind: "manual" },
  createdAt: "2026-12-08T00:00:00Z",
};

const detail = {
  id: "ex-1",
  workflowId: "wf-1",
  version: 1,
  status: "failed",
  input: { priority: "High" },
  createdAt: "2026-12-08T00:00:00Z",
  nodes: [],
};

test("Operator can rerun an execution with the same input, Viewer cannot", async () => {
  const posts: { url: string; body: unknown }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        posts.push({ url, body: JSON.parse(String(init.body)) });
        return Response.json({ ...detail, id: "ex-2", status: "queued" }, { status: 202 });
      }
      if (url.endsWith("workflows")) return Response.json({ items: [] });
      if (url.endsWith("executions/ex-1")) return Response.json(detail);
      if (url.endsWith("executions/ex-2")) return Response.json({ ...detail, id: "ex-2", status: "queued" });
      return Response.json({ items: [summary] });
    }),
  );

  const { unmount } = render(
    <Executions lang="en" back={() => {}} role="Viewer" />,
  );
  fireEvent.click(await screen.findByRole("button", { name: "Sync Jira" }));
  await screen.findByTestId("execution-status");
  expect(screen.queryByRole("button", { name: "Run again" })).toBeNull();
  unmount();

  render(<Executions lang="en" back={() => {}} role="Operator" />);
  fireEvent.click(await screen.findByRole("button", { name: "Sync Jira" }));
  const rerunBtn = await screen.findByRole("button", { name: "Run again" });
  fireEvent.click(rerunBtn);
  const dialog = await screen.findByRole("dialog", {
    name: "Run again with the same input?",
  });
  fireEvent.click(dialog.querySelector("button.primary") as HTMLButtonElement);
  await vi.waitFor(() => expect(posts).toHaveLength(1));
  expect(posts[0].url).toContain("workflows/wf-1/versions/1/executions");
  expect(posts[0].body).toEqual({ input: { priority: "High" } });
});
