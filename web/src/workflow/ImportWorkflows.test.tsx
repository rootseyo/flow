import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import i18n from "../locale";
import { ImportWorkflows } from "./ImportWorkflows";
import { fileName, parseWorkflowFile, workflowFile } from "./workflowFile";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const t = i18n.getFixedT("en");
const definition = {
  schemaVersion: 1 as const,
  nodes: [{ id: "start", type: "core.trigger", config: {} }],
  edges: [],
};

test("workflow files round-trip and reject other shapes", () => {
  const text = workflowFile([
    { name: "One", definition, layout: { nodes: { start: { x: 1, y: 2 } } } },
  ]);
  expect(JSON.parse(text).format).toBe("brightflow.workflows");
  expect(parseWorkflowFile(text)).toEqual([
    { name: "One", definition, layout: { nodes: { start: { x: 1, y: 2 } } } },
  ]);
  // A single workflow object is accepted too.
  expect(
    parseWorkflowFile(JSON.stringify({ name: " Two ", definition })),
  ).toEqual([{ name: "Two", definition, layout: undefined }]);
  for (const [bad, code] of [
    ["not json", "workflow_file_invalid"],
    ["[]", "workflow_file_invalid"],
    [
      JSON.stringify({ format: "other", version: 1, workflows: [] }),
      "workflow_file_unsupported",
    ],
    [
      JSON.stringify({
        format: "brightflow.workflows",
        version: 2,
        workflows: [],
      }),
      "workflow_file_unsupported",
    ],
    [
      JSON.stringify({
        format: "brightflow.workflows",
        version: 1,
        workflows: [],
      }),
      "workflow_file_count",
    ],
    [
      workflowFile(
        Array.from({ length: 21 }, () => ({ name: "x", definition })),
      ),
      "workflow_file_count",
    ],
    [JSON.stringify({ name: "", definition }), "workflow_file_invalid"],
    [
      JSON.stringify({ name: "x".repeat(121), definition }),
      "workflow_file_invalid",
    ],
    [JSON.stringify({ name: "No definition" }), "workflow_file_invalid"],
  ]) {
    expect(() => parseWorkflowFile(bad), bad).toThrow(code);
  }
  expect(fileName("Blackswan 업데이트 / 07:00")).toBe(
    "Blackswan-업데이트-07-00.brightflow.json",
  );
  expect(fileName("///")).toBe("workflow.brightflow.json");
});

test("imports each workflow through the API and reports failures", async () => {
  const posted: { name: string }[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (_url: string, init?: RequestInit) => {
      const body = JSON.parse(String(init?.body));
      posted.push(body);
      if (body.name === "Broken") {
        return Response.json(
          { error: "invalid_workflow", detail: "unknown node type" },
          { status: 422 },
        );
      }
      return Response.json(
        { id: "w" + posted.length, name: body.name },
        { status: 201 },
      );
    }),
  );
  const imported = vi.fn();
  render(<ImportWorkflows t={t} disabled={false} imported={imported} />);
  const file = new File(
    [
      workflowFile([
        { name: "Good", definition },
        { name: "Broken", definition },
      ]),
    ],
    "flows.json",
    { type: "application/json" },
  );
  fireEvent.change(screen.getByTestId("import-file"), {
    target: { files: [file] },
  });
  expect((await screen.findByRole("status")).textContent).toContain(
    "Imported 1 of 2 workflows.",
  );
  expect(posted.map((p) => p.name)).toEqual(["Good", "Broken"]);
  expect(screen.getByText("unknown node type")).toBeTruthy();
  expect(imported).toHaveBeenCalledTimes(1);

  fireEvent.change(screen.getByTestId("import-file"), {
    target: { files: [new File(["{"], "bad.json")] },
  });
  expect((await screen.findByRole("alert")).textContent).toContain(
    "not a BrightFlow workflow file",
  );
  expect(posted).toHaveLength(2);
});
