import { afterEach, expect, test, vi } from "vitest";
import { useState } from "react";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import i18n from "../locale";
import { fieldPaths, TestInput } from "./TestInput";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const t = i18n.getFixedT("en");

test("fieldPaths lists CEL paths of leaf values", () => {
  expect(
    fieldPaths({
      type: "jira.issue.updated",
      payload: {
        fields: { status: { name: "Done" }, labels: ["a", "b"], none: [] },
        headers: { "content-type": "application/json" },
        empty: {},
        long: "x".repeat(100),
      },
      count: 3,
      ok: null,
    }),
  ).toEqual([
    { path: "input.type", value: '"jira.issue.updated"' },
    { path: "input.payload.fields.status.name", value: '"Done"' },
    { path: "input.payload.fields.labels[0]", value: '"a"' },
    { path: "input.payload.fields.none", value: "[]" },
    {
      path: 'input.payload.headers["content-type"]',
      value: '"application/json"',
    },
    { path: "input.payload.empty", value: "{}" },
    { path: "input.payload.long", value: '"' + "x".repeat(76) + "…" },
    { path: "input.count", value: "3" },
    { path: "input.ok", value: "null" },
  ]);
  const wide = Object.fromEntries(
    Array.from({ length: 300 }, (_, i) => ["k" + i, i]),
  );
  expect(fieldPaths(wide)).toHaveLength(200);
});

function Harness() {
  const [input, setInput] = useState("{}");
  return (
    <>
      <TestInput
        base="workflows/w1"
        trigger="core.webhook"
        input={input}
        disabled={false}
        onLoad={setInput}
        t={t}
        lang="en"
      />
      <textarea aria-label="input" value={input} readOnly />
    </>
  );
}

test("loads the example and the latest event into the input", async () => {
  const urls: string[] = [];
  let latest = false;
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      urls.push(url);
      return Response.json({
        example: { type: "webhook.received", payload: { body: { n: 1 } } },
        ...(latest
          ? {
              latest: {
                executionId: "e1",
                createdAt: "2026-12-15T00:00:00Z",
                input: {
                  type: "webhook.received",
                  payload: { body: { n: 2 } },
                },
              },
            }
          : {}),
      });
    }),
  );
  render(<Harness />);
  const box = screen.getByLabelText("input") as HTMLTextAreaElement;

  fireEvent.click(screen.getByRole("button", { name: "Load latest event" }));
  await screen.findByText("No event has started this workflow yet.");
  expect(box.value).toBe("{}");

  fireEvent.click(screen.getByRole("button", { name: "Load example" }));
  await screen.findByText(/Loaded an example event/);
  expect(JSON.parse(box.value).payload.body.n).toBe(1);
  expect(urls[0]).toBe(
    "/api/v1/workflows/w1/sample-inputs?trigger=core.webhook",
  );
  expect(screen.getByText("2 fields you can use in expressions")).toBeTruthy();
  expect(screen.getByText("input.payload.body.n")).toBeTruthy();

  latest = true;
  fireEvent.click(screen.getByRole("button", { name: "Load latest event" }));
  await screen.findByText(/Loaded the input of the latest event-started run/);
  expect(JSON.parse(box.value).payload.body.n).toBe(2);
});
