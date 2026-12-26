import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import i18n from "../locale";
import { SchemaForm, type JSONSchema } from "./SchemaForm";

afterEach(cleanup);

const root: JSONSchema = {
  $defs: {
    core_approvalConfig: {
      type: "object",
      properties: {
        approvers: { type: "string", enum: ["administrators", "members"] },
        members: { type: "array", items: { type: "string" }, "x-options": "members", "x-when": { approvers: "members" } },
      },
    },
  },
};

test("approver members are chosen from the workspace and only when asked for", () => {
  const change = vi.fn();
  const form = (value: Record<string, unknown>) => (
    <SchemaForm
      root={root}
      pointer="#/$defs/core_approvalConfig"
      value={value}
      onChange={change}
      t={i18n.getFixedT("en")}
      disabled={false}
      prefix="x"
      options={{ members: [{ value: "u1", label: "Kim" }] }}
    />
  );
  const view = render(form({ approvers: "administrators" }));
  expect(screen.queryByRole("checkbox")).toBeNull();
  view.rerender(form({ approvers: "members", members: ["gone"] }));
  // A former member stays visible so that it can be removed.
  expect((screen.getByRole("checkbox", { name: "No longer a member" }) as HTMLInputElement).checked).toBe(true);
  fireEvent.click(screen.getByRole("checkbox", { name: "Kim" }));
  expect(change).toHaveBeenCalledWith({ approvers: "members", members: ["gone", "u1"] });
});
