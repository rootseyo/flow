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
  render(<ExecutionDetail execution={baseExecution} t={t} onRerun={onRerun} />);

  fireEvent.click(screen.getByRole("button", { name: "Run again" }));
  await screen.findByRole("dialog", { name: "Run again with the same input?" });
  fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
  expect(onRerun).not.toHaveBeenCalled();

  fireEvent.click(screen.getByRole("button", { name: "Run again" }));
  const dialog = await screen.findByRole("dialog", {
    name: "Run again with the same input?",
  });
  const confirmBtn = dialog.querySelector(
    "button.primary",
  ) as HTMLButtonElement;
  fireEvent.click(confirmBtn);
  await vi.waitFor(() => expect(onRerun).toHaveBeenCalledWith(baseExecution));
});

test("ExecutionDetail shows multi-line output fields as downloadable logs", () => {
  const t = i18n.getFixedT("en");
  const created: Blob[] = [];
  const createObjectURL = vi.fn((blob: Blob) => {
    created.push(blob);
    return "blob:log";
  });
  vi.stubGlobal("URL", { ...URL, createObjectURL, revokeObjectURL: vi.fn() });
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, "click")
    .mockImplementation(() => {});
  render(
    <ExecutionDetail
      execution={{
        ...baseExecution,
        nodes: [
          {
            nodeId: "result",
            position: 1,
            finishedAt: "2026-12-08T00:00:01Z",
            status: "succeeded",
            output: {
              job: "jira-sim",
              exitCode: 1,
              log: "Starting jira-sim\nError: authentication required\n",
            },
          },
        ],
      }}
      t={t}
    />,
  );
  // The log reads as text, not as an escaped JSON string.
  expect(screen.getByText(/Error: authentication required/).tagName).toBe(
    "PRE",
  );
  expect(screen.getByText(/2 lines/)).toBeTruthy();
  expect(screen.getByText(/"jira-sim"/).textContent).not.toContain("\\n");
  fireEvent.click(
    screen.getByRole("button", { name: "Download log as a file" }),
  );
  expect(click).toHaveBeenCalled();
  expect(created[0].type).toBe("text/plain");
  click.mockRestore();
  vi.unstubAllGlobals();
});

test("ExecutionDetail copies the input, a step's output and its log", async () => {
  const t = i18n.getFixedT("en");
  const writeText = vi.fn<(text: string) => Promise<void>>(async () => {});
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const { container } = render(
    <ExecutionDetail
      execution={{
        ...baseExecution,
        nodes: [
          {
            nodeId: "build",
            position: 1,
            finishedAt: "2026-12-08T00:00:01Z",
            status: "succeeded",
            output: { exitCode: 0, log: "one\ntwo\n" },
          },
        ],
      }}
      t={t}
    />,
  );
  const copy = async (name: string) => {
    fireEvent.click(screen.getByLabelText(name));
    await vi.waitFor(() => expect(writeText).toHaveBeenCalled());
    const text = writeText.mock.calls[0][0];
    writeText.mockClear();
    return text;
  };
  expect(JSON.parse(await copy("Copy Input"))).toEqual(baseExecution.input);
  await screen.findByText("Copied");
  // Copying does not open the collapsed input.
  expect(
    container.querySelector<HTMLDetailsElement>(".executionInput")!.open,
  ).toBe(false);
  expect(JSON.parse(await copy("Copy build output"))).toEqual({ exitCode: 0 });
  expect(await copy("Copy build log")).toBe("one\ntwo\n");

  // Plain HTTP offers no clipboard.
  vi.stubGlobal("navigator", {});
  fireEvent.click(screen.getByLabelText("Copy build log"));
  await screen.findByText(/Could not copy/);
  vi.unstubAllGlobals();
});
