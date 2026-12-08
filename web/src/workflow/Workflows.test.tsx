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
  expect(screen.getByText("Off")).toBeTruthy();
  expect(screen.getAllByText("Never run")).toHaveLength(2);

  vi.useFakeTimers();
  const input = screen.getByRole("searchbox", { name: "Search workflows" });
  fireEvent.change(input, { target: { value: "missing" } });
  await vi.advanceTimersByTimeAsync(350);
  vi.useRealTimers();

  await screen.findByText("No workflows match “missing”.");
  expect(urls.some((u) => u.includes("workflows?q=missing"))).toBe(true);
});
