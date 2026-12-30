import { afterEach, expect, test, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { Usage } from "./Usage";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test("Usage renders quota progress, warning CTA, and unlimited metrics", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({
        connections: 18,
        activeWorkflows: 4,
        monthlyExecutions: 1200,
        limits: {
          connections: 20,
          activeWorkflows: 0,
          monthlyExecutions: 10000,
        },
      }),
    ),
  );
  render(<Usage lang="en" back={() => undefined} />);
  await screen.findByTestId("workspace-usage");
  expect(screen.getByText("18 of 20")).toBeTruthy();
  expect(screen.getByText("90%")).toBeTruthy();
  expect(screen.getByText("4 (no limit)")).toBeTruthy();
  expect(screen.getByText("1200 of 10000")).toBeTruthy();
  expect(screen.getByText(/approaching a workspace limit/i)).toBeTruthy();
});
