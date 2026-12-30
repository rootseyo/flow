import { afterEach, expect, test, vi } from "vitest";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import i18n from "../locale";
import { ActivationPanel } from "./Activation";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const t = i18n.getFixedT("en");
const base = {
  workflowId: "w1",
  version: 1,
  kind: "webhook",
  webhookHint: "AbCd",
  startsAt: "2026-12-15T00:00:00Z",
  activatedAt: "2026-12-15T00:00:00Z",
};

test("webhook URL is shown once and can be replaced", async () => {
  const calls: { url: string; method: string }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      const method = init?.method ?? "GET";
      calls.push({ url, method });
      if (method === "GET")
        return new Response(null, { status: 204 });
      if (url.endsWith("/webhook-token"))
        return Response.json({
          ...base,
          webhookPath: "/api/hooks/NEW",
          webhookHint: "xNEW",
        });
      return Response.json({ ...base, webhookPath: "/api/hooks/FIRSTAbCd" });
    }),
  );
  render(
    <ActivationPanel
      workflowId="w1"
      version={1}
      latest={1}
      canActivate
      t={t}
      lang="en"
    />,
  );
  fireEvent.click(
    await screen.findByRole("button", { name: /Activate version 1/ }),
  );
  const box = await screen.findByTestId("webhook-url");
  expect(
    within(box).getByText(window.location.origin + "/api/hooks/FIRSTAbCd"),
  ).toBeTruthy();
  expect(screen.getByTestId("activation-state").textContent).toContain("…AbCd");

  fireEvent.click(screen.getByRole("button", { name: "Create new URL" }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(
    within(dialog).getByRole("button", { name: "Create new URL" }),
  );
  await screen.findByText(window.location.origin + "/api/hooks/NEW");
  expect(calls.at(-1)).toEqual({
    url: "/api/v1/workflows/w1/activation/webhook-token",
    method: "POST",
  });
});

test("a stored webhook activation shows no URL", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () =>
      Response.json({ ...base, lastReceivedAt: "2026-12-15T01:00:00Z" }),
    ),
  );
  render(
    <ActivationPanel
      workflowId="w1"
      version={1}
      latest={1}
      canActivate
      t={t}
      lang="en"
    />,
  );
  await screen.findByText(/webhook URL ending in …AbCd/);
  expect(screen.queryByTestId("webhook-url")).toBeNull();
  expect(screen.getByTestId("activation-state").textContent).not.toContain(
    "none yet",
  );
});

test("an inactive workflow answers without a body and can be activated once", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === "PUT"
        ? Response.json(base)
        : new Response(null, { status: 204 }),
    ),
  );
  render(
    <ActivationPanel
      workflowId="w1"
      version={1}
      latest={1}
      canActivate
      t={t}
      lang="en"
    />,
  );
  await screen.findByText(/Not active\./);
  expect(screen.queryByRole("alert")).toBeNull();
  const activate = screen.getByRole("button", { name: /Activate version 1/ });
  fireEvent.click(activate);
  await screen.findByText(/webhook URL ending in/);
  expect(activate).toHaveProperty("disabled", true);
});
