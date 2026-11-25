import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import {
  connectionProblem,
  fromDefinition,
  renameNode,
  toDefinition,
  toLayout,
  uniqueId,
  type Definition,
} from "./model";
import { SchemaForm, defaults, type JSONSchema } from "./SchemaForm";
import i18n from "../locale";

afterEach(cleanup);

const definition: Definition = {
  schemaVersion: 1,
  nodes: [
    { id: "start", type: "core.trigger", config: {} },
    { id: "check", type: "core.condition", config: { expression: "true" } },
    { id: "yes", type: "core.transform", config: { expression: "1" } },
    { id: "no", type: "core.transform", config: { expression: "2" } },
  ],
  edges: [
    { from: "start", to: "check" },
    { from: "check", to: "yes", when: "true" },
    { from: "check", to: "no", when: "false" },
  ],
};

test("round-trips a definition and layout through the canvas model", () => {
  const graph = fromDefinition(definition, {
    nodes: { start: { x: 10, y: 20 } },
  });
  expect(graph.nodes[0].position).toEqual({ x: 10, y: 20 });
  // Missing positions are laid out by depth.
  expect(graph.nodes[1].position.x).toBeGreaterThan(0);
  expect(graph.nodes[2].position.x).toBe(graph.nodes[3].position.x);
  expect(graph.nodes[0].deletable).toBe(false);
  expect(toDefinition(graph.nodes, graph.edges)).toEqual(definition);
  expect(toLayout(graph.nodes).nodes?.start).toEqual({ x: 10, y: 20 });
});

test("tolerates malformed drafts", () => {
  const graph = fromDefinition({ nodes: "x", edges: [{ from: 1 }] }, undefined);
  expect(graph.nodes).toEqual([]);
  expect(graph.edges).toEqual([]);
});

test("rejects invalid connections", () => {
  const { nodes, edges } = fromDefinition(definition, undefined);
  expect(connectionProblem(nodes, edges, "yes", "yes")).toBe("edge_self");
  expect(connectionProblem(nodes, edges, "yes", "start")).toBe("edge_trigger");
  expect(connectionProblem(nodes, edges, "check", "yes", "true")).toBe(
    "edge_duplicate",
  );
  expect(connectionProblem(nodes, edges, "check", "yes", "false")).toBe("");
  expect(connectionProblem(nodes, edges, "yes", "ghost")).toBe("edge_unknown");
});

test("renames nodes and rewires edges", () => {
  const { nodes, edges } = fromDefinition(definition, undefined);
  expect(renameNode(nodes, edges, "check", "no")).toBeNull();
  expect(renameNode(nodes, edges, "check", "1bad")).toBeNull();
  const renamed = renameNode(nodes, edges, "check", "isUrgent")!;
  const result = toDefinition(renamed.nodes, renamed.edges);
  expect(result.edges).toEqual([
    { from: "start", to: "isUrgent" },
    { from: "isUrgent", to: "yes", when: "true" },
    { from: "isUrgent", to: "no", when: "false" },
  ]);
  expect(uniqueId(nodes, "core.transform")).toBe("transform1");
});

const schema: JSONSchema = {
  $defs: {
    expression: { type: "string", minLength: 1, maxLength: 2048 },
    loop: {
      type: "object",
      required: ["items", "maxItems"],
      properties: {
        items: { $ref: "#/$defs/expression" },
        maxItems: { type: "integer", minimum: 1, maximum: 50, default: 10 },
      },
    },
  },
};

test("renders a form from the node configuration schema", () => {
  expect(defaults(schema, "#/$defs/loop")).toEqual({ items: "", maxItems: 10 });
  const change = vi.fn();
  render(
    <SchemaForm
      root={schema}
      pointer="#/$defs/loop"
      value={{ items: "", maxItems: 10 }}
      onChange={change}
      t={i18n.getFixedT("en")}
      disabled={false}
      prefix="n"
    />,
  );
  fireEvent.change(screen.getByLabelText(/Items expression/), {
    target: { value: "input.labels" },
  });
  expect(change).toHaveBeenLastCalledWith({
    items: "input.labels",
    maxItems: 10,
  });
  const maximum = screen.getByLabelText(/Maximum items/);
  expect(maximum).toHaveProperty("max", "50");
  fireEvent.change(maximum, { target: { value: "" } });
  expect(change).toHaveBeenLastCalledWith({ items: "" });
});
