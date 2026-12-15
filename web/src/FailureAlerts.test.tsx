import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { FailureAlerts } from "./FailureAlerts";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test("FailureAlerts shows the setting and saves a change", async () => {
  const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
    init?.method === "PUT"
      ? Response.json({ failureEmail: false, emailAvailable: true })
      : Response.json({
          failureEmail: true,
          emailAvailable: true,
          lastSentAt: "2026-12-15T01:00:00Z",
        }),
  );
  vi.stubGlobal("fetch", fetchMock);
  render(<FailureAlerts lang="en" />);
  const box = (await screen.findByRole("checkbox", {
    name: /Email administrators when a run fails/,
  })) as HTMLInputElement;
  expect(box.checked).toBe(true);
  expect(screen.getByText(/Last alert sent/)).toBeTruthy();
  expect(screen.queryByRole("note")).toBeNull();

  fireEvent.click(box);
  await vi.waitFor(() => expect(box.checked).toBe(false));
  const [url, init] = fetchMock.mock.calls[1];
  expect(url).toBe("/api/v1/workspace/notifications");
  expect(init?.method).toBe("PUT");
  expect(JSON.parse(String(init?.body))).toEqual({ failureEmail: false });
});

test("FailureAlerts warns when the server cannot send email", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({ failureEmail: true, emailAvailable: false }),
    ),
  );
  render(<FailureAlerts lang="ko" />);
  expect((await screen.findByRole("note")).textContent).toContain(
    "이메일을 보낼 수 없어",
  );
});
