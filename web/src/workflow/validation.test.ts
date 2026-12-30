import { expect, test } from "vitest";
import i18n from "../locale";
import { emptyFieldMessage } from "./validation";

const t = i18n.getFixedT("en");
const type = (node: string) =>
  ({ x: "core.transform", up: "jira.updateIssue" })[node];
// As the server sends it: the reasons follow on their own lines.
const detail = (node: string, reason: string) =>
  `node "${node}": jsonschema validation failed with 'https://brightflow.brightnetworks.kr/schemas/workflow-v1.json#/$defs/expressionConfig'\n- at ${reason}`;

test("an empty or missing value names the step and the field label", () => {
  const text = 'Step "x": enter a value for "CEL expression".';
  expect(
    emptyFieldMessage(detail("x", "'/expression': minLength: got 0, want 1"), type, t),
  ).toBe(text);
  expect(
    emptyFieldMessage(detail("x", "'': missing property 'expression'"), type, t),
  ).toBe(text);
  expect(
    emptyFieldMessage(detail("up", "'/fields': minLength: got 0, want 1"), type, t),
  ).toContain('"Fields to update (CEL map)"');
});

test("other validation errors keep their own text", () => {
  for (const other of [
    'node "x": expression: undeclared reference',
    detail("x", "'/maxItems': maximum: got 51, want 50"),
    "duplicate node ID \"x\"",
  ])
    expect(emptyFieldMessage(other, type, t)).toBeNull();
});
