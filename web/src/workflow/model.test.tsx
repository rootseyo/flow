import { afterEach, expect, test, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import {
  connectionProblem,
  fromDefinition,
  renameNode,
  setOnError,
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

test("labels a shared field name per node type", () => {
  const root: JSONSchema = {
    $defs: {
      http_requestConfig: {
        type: "object",
        required: ["method", "url"],
        properties: {
          method: { type: "string", enum: ["GET", "POST"], default: "GET" },
          url: { type: "string" },
          query: { type: "string" },
          bodyType: { type: "string", enum: ["json", "text"] },
          failOnHttpError: { type: "boolean", default: true },
        },
      },
      jira_searchIssuesConfig: {
        type: "object",
        properties: { query: { type: "string" } },
      },
    },
  };
  expect(defaults(root, "#/$defs/http_requestConfig")).toEqual({
    method: "GET",
    url: "",
    failOnHttpError: true,
  });
  const props = {
    root,
    value: {},
    onChange: vi.fn(),
    disabled: false,
    prefix: "n",
  };
  const { unmount } = render(
    <SchemaForm
      {...props}
      pointer="#/$defs/http_requestConfig"
      t={i18n.getFixedT("ko")}
    />,
  );
  expect(screen.getByLabelText(/쿼리 매개변수/)).toBeTruthy();
  expect(screen.getByLabelText(/오류 상태면 실패/)).toBeTruthy();
  expect(screen.getByRole("option", { name: "텍스트" })).toBeTruthy();
  unmount();
  render(
    <SchemaForm
      {...props}
      pointer="#/$defs/jira_searchIssuesConfig"
      t={i18n.getFixedT("en")}
    />,
  );
  expect(screen.getByLabelText(/JQL query/)).toBeTruthy();
});

test("onError and error edges round-trip and are guarded", () => {
  const definition = {
    schemaVersion: 1 as const,
    nodes: [
      { id: "start", type: "core.trigger", config: {} },
      {
        id: "call",
        type: "http.request",
        config: { url: "'https://example.com'" },
        onError: "continue" as const,
      },
      { id: "ok", type: "core.transform", config: { expression: "1" } },
      { id: "oops", type: "core.transform", config: { expression: "2" } },
    ],
    edges: [
      { from: "start", to: "call" },
      { from: "call", to: "ok" },
      { from: "call", to: "oops", when: "error" as const },
    ],
  };
  const { nodes, edges } = fromDefinition(definition, undefined);
  expect(nodes.find((n) => n.id === "call")?.data.onError).toBe("continue");
  expect(nodes.find((n) => n.id === "ok")?.data.onError).toBeUndefined();
  expect(toDefinition(nodes, edges)).toEqual(definition);

  // An error edge needs a source that continues on error.
  expect(connectionProblem(nodes, edges, "ok", "oops", "error")).toBe(
    "edge_error_branch",
  );
  expect(connectionProblem(nodes, edges, "call", "ok", "error")).toBe("");

  // Renaming keeps the error branch.
  const renamed = renameNode(nodes, edges, "call", "fetch")!;
  expect(
    renamed.edges.some(
      (e) => e.source === "fetch" && e.sourceHandle === "error",
    ),
  ).toBe(true);

  // Stopping on error again drops the policy and the step's error edges.
  const stopped = setOnError(nodes, edges, "call", "stop");
  const back = toDefinition(stopped.nodes, stopped.edges);
  expect(back.nodes.find((n) => n.id === "call")).not.toHaveProperty("onError");
  expect(back.edges).toEqual([
    { from: "start", to: "call" },
    { from: "call", to: "ok" },
  ]);
});
