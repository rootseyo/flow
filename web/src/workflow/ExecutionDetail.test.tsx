import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import i18n from "../locale";
import { ExecutionDetail } from "./ExecutionDetail";
import type { Execution } from "./model";

afterEach(() => {
  cleanup();
});

const baseExecution: Execution = {
  id: "ex-1",
  workflowId: "wf-1",
  version: 2,
  status: "failed",
  input: { issue: "DEV-12", count: 3 },
  createdAt: "2026-12-08T00:00:00Z",
  nodes: [],
};

test("ExecutionDetail hides Run again without onRerun or while running", () => {
  const t = i18n.getFixedT("en");
  const { rerender } = render(
    <ExecutionDetail execution={baseExecution} t={t} />,
  );
  expect(screen.queryByRole("button", { name: "Run again" })).toBeNull();
  expect(screen.getByText("Input")).toBeTruthy();
  expect(screen.getByText(/"DEV-12"/)).toBeTruthy();

  rerender(
    <ExecutionDetail
      execution={{ ...baseExecution, status: "running" }}
      t={t}
      onRerun={async () => {}}
    />,
  );
  expect(screen.queryByRole("button", { name: "Run again" })).toBeNull();
});

test("ExecutionDetail confirms before calling onRerun", async () => {
  const t = i18n.getFixedT("en");
  const onRerun = vi.fn(async () => {});
  render(
    <ExecutionDetail execution={baseExecution} t={t} onRerun={onRerun} />,
  );

  fireEvent.click(screen.getByRole("button", { name: "Run again" }));
  await screen.findByRole("dialog", { name: "Run again with the same input?" });
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(onRerun).not.toHaveBeenCalled();

  fireEvent.click(screen.getByRole("button", { name: "Run again" }));
  const dialog = await screen.findByRole("dialog", {
    name: "Run again with the same input?",
  });
  const confirmBtn = dialog.querySelector("button.primary") as HTMLButtonElement;
  fireEvent.click(confirmBtn);
  await vi.waitFor(() => expect(onRerun).toHaveBeenCalledWith(baseExecution));
});
