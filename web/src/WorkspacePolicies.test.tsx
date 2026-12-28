import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { WorkspacePolicies } from "./WorkspacePolicies";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test("WorkspacePolicies saves the rule and points at active workflows", async () => {
  const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
    Response.json({ agentTasksAdminOnly: init?.method === "PUT" }),
  );
  vi.stubGlobal("fetch", fetchMock);
  render(<WorkspacePolicies lang="en" />);
  const box = (await screen.findByRole("checkbox", {
    name: /Only administrators publish workflows with agent tasks/,
  })) as HTMLInputElement;
  expect(box.checked).toBe(false);
  expect(screen.queryByRole("note")).toBeNull();

  fireEvent.click(box);
  await vi.waitFor(() => expect(box.checked).toBe(true));
  expect(screen.getByRole("note").textContent).toContain("already active");
  const [url, init] = fetchMock.mock.calls[1];
  expect(url).toBe("/api/v1/workspace/policies");
  expect(init?.method).toBe("PUT");
  expect(JSON.parse(String(init?.body))).toEqual({ agentTasksAdminOnly: true });
});

test("WorkspacePolicies keeps the old value when saving fails", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === "PUT"
        ? Response.json({ error: "permission_denied" }, { status: 403 })
        : Response.json({ agentTasksAdminOnly: true }),
    ),
  );
  render(<WorkspacePolicies lang="ko" />);
  const box = (await screen.findByRole("checkbox", {
    name: /관리자만 게시/,
  })) as HTMLInputElement;
  fireEvent.click(box);
  expect(await screen.findByRole("alert")).toBeTruthy();
  expect(box.checked).toBe(true);
});
