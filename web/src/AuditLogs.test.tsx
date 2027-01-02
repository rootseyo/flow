import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { AuditLogs } from "./AuditLogs";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test("AuditLogs loads entries, filters by prefix and paginates", async () => {
  const calls: string[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      calls.push(url);
      if (url.includes("cursor=c2")) {
        return Response.json({
          items: [
            {
              id: "2",
              action: "workflow.deleted",
              actor: "user",
              createdAt: "2027-01-01T00:00:00Z",
              detail: { name: "Old flow" },
            },
          ],
          next: "",
        });
      }
      if (url.includes("action=agent.")) {
        return Response.json({
          items: [
            {
              id: "3",
              action: "agent.registered",
              actor: "operator",
              createdAt: "2027-01-02T01:00:00Z",
            },
          ],
          next: "",
        });
      }
      return Response.json({
        items: [
          {
            id: "1",
            action: "workflow.published",
            actor: "user",
            actorName: "Kim",
            actorEmail: "kim@example.test",
            resourceId: "123e4567-e89b-12d3-a456-426614174000",
            createdAt: "2027-01-02T00:00:00Z",
          },
        ],
        next: "c2",
      });
    }),
  );

  render(<AuditLogs lang="en" />);
  await screen.findByText("workflow.published");
  expect(screen.getByText("Kim (kim@example.test)")).toBeTruthy();
  expect(screen.getByText("123e4567")).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Load more" }));
  await screen.findByText("workflow.deleted");
  expect(screen.getByText("Deleted account")).toBeTruthy();
  expect(screen.getByText("name: Old flow")).toBeTruthy();

  fireEvent.change(screen.getByLabelText("Filter by action prefix"), {
    target: { value: "agent." },
  });
  await screen.findByText("agent.registered");
  expect(screen.getByText("BrightNetworks operator")).toBeTruthy();
  expect(calls.some((u) => u.includes("action=agent."))).toBe(true);
});
