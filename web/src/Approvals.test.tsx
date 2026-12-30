import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { Approvals } from "./Approvals";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const base = {
  executionId: "11111111-1111-1111-1111-111111111111",
  nodeId: "ask",
  workflowId: "22222222-2222-2222-2222-222222222222",
  workflowName: "Deploy",
  message: "Line one\n<b>two</b>",
  trigger: { kind: "manual" },
  requestedBy: "Kim",
  createdAt: "2026-12-26T01:00:00Z",
  expiresAt: "2026-12-29T01:00:00Z",
};

function server(answer: () => Response) {
  let open = [
    { ...base, id: "a", title: "Deploy billing", canDecide: true },
    { ...base, id: "b", title: "Someone else's", canDecide: false },
  ];
  const mock = vi.fn(async (_url: string, init?: RequestInit) => {
    if (init?.method === "POST") {
      const response = answer();
      if (response.ok) open = open.filter((item) => item.id !== "a");
      return response;
    }
    return Response.json({
      open,
      recent: [
        { ...base, id: "c", title: "Old", decision: "rejected", comment: "No", decidedAt: base.createdAt },
      ],
    });
  });
  vi.stubGlobal("fetch", mock);
  return mock;
}
const posts = (mock: ReturnType<typeof server>) =>
  mock.mock.calls.filter(([, init]) => init?.method === "POST");

test("rejecting needs a reason and approving a confirmation", async () => {
  const mock = server(() => new Response(null, { status: 204 }));
  render(<Approvals lang="en" back={() => undefined} />);
  await screen.findByRole("heading", { name: "Deploy billing" });
  // Only a request the caller can decide has buttons; text is never markup.
  expect(screen.getAllByRole("button", { name: "Approve" })).toHaveLength(1);
  expect(screen.getAllByText(/<b>two<\/b>/)).toHaveLength(2);
  expect(screen.getByText(/Deleted account/)).toBeTruthy();

  fireEvent.click(screen.getByRole("button", { name: "Reject" }));
  expect((await screen.findByRole("alert")).textContent).toBe("Enter a reason to reject.");
  expect(posts(mock)).toHaveLength(0);

  fireEvent.change(screen.getByLabelText(/Comment/), { target: { value: " Looks good " } });
  fireEvent.click(screen.getByRole("button", { name: "Approve" }));
  const dialog = await screen.findByRole("dialog");
  expect(posts(mock)).toHaveLength(0);
  fireEvent.click(within(dialog).getByRole("button", { name: "Approve" }));
  expect((await screen.findByRole("status")).textContent).toContain("Approved.");
  const [url, init] = posts(mock)[0];
  expect(url).toBe("/api/v1/approvals/a/decision");
  expect(JSON.parse(String(init?.body))).toEqual({ decision: "approved", comment: "Looks good" });
  await screen.findByText("Nothing is waiting for your decision.");
});

test("a requester who deleted their account is named as such", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({
    open: [{ ...base, requestedBy: undefined, id: "a", title: "Deploy billing", canDecide: true }], recent: [],
  })));
  render(<Approvals lang="en" back={() => undefined} />);
  await screen.findByRole("heading", { name: "Deploy billing" });
  expect(screen.getByText(/Deleted account/)).toBeTruthy();
});

test("a request someone else decided first is explained", async () => {
  server(() => Response.json({ error: "approval_closed" }, { status: 409 }));
  render(<Approvals lang="ko" back={() => undefined} />);
  fireEvent.change(await screen.findByLabelText(/의견/), { target: { value: "안 됨" } });
  fireEvent.click(screen.getByRole("button", { name: "반려" }));
  expect((await screen.findByRole("alert")).textContent).toBe("이미 결정됐거나 기한이 지난 요청입니다.");
});

test("tabs, decision filter, search, and execution link work on approvals history", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({
        open: [{ ...base, id: "open-1", title: "Waiting deploy", canDecide: true }],
        recent: [
          {
            ...base,
            id: "d-1",
            title: "Billing rollout",
            workflowName: "Billing Flow",
            decision: "approved",
            comment: "Ship it",
            decidedBy: "Lee",
            decidedAt: base.createdAt,
          },
          {
            ...base,
            id: "d-2",
            title: "Risky hotfix",
            workflowName: "Hotfix Flow",
            decision: "rejected",
            comment: "Hold",
            decidedBy: "Park",
            decidedAt: base.createdAt,
          },
        ],
      }),
    ),
  );
  render(<Approvals lang="en" back={() => undefined} />);
  await screen.findByRole("tab", { name: "Decided (2)" });

  fireEvent.click(screen.getByRole("tab", { name: "Decided (2)" }));
  expect(screen.queryByRole("heading", { name: "Waiting deploy" })).toBeNull();
  expect(screen.getByRole("button", { name: "Billing Flow" })).toBeTruthy();

  fireEvent.click(screen.getByRole("radio", { name: /rejected/i }));
  expect(screen.queryByText("Billing rollout")).toBeNull();
  expect(screen.getByText(/Risky hotfix/)).toBeTruthy();

  fireEvent.click(screen.getByRole("radio", { name: "All" }));
  fireEvent.change(screen.getByLabelText("Search approvals"), {
    target: { value: "ship" },
  });
  expect(screen.getByText(/Billing rollout/)).toBeTruthy();
  expect(screen.queryByText(/Risky hotfix/)).toBeNull();
});
