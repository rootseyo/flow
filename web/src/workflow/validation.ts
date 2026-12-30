import type { TFunction } from "i18next";

// The server reports a value of a step that is empty or absent as, for example:
//   node "x": jsonschema validation failed with '…#/$defs/expressionConfig'
//   - at '/expression': minLength: got 0, want 1
const failed = /^node "([^"]+)": jsonschema validation failed with [^\n]*\n([^]*)$/;
const empty = /^\s*- at '\/([^'/]+)': minLength: got 0, want \d+$/m;
const absent = /^\s*- at '': missing propert(?:y|ies) '([^']+)'/m;

/** Explains a step without a required value; null for every other validation error. */
export function emptyFieldMessage(
  detail: string,
  typeOf: (node: string) => string | undefined,
  t: TFunction,
): string | null {
  const [, node, problems] = detail.match(failed) ?? [];
  if (!node) return null;
  const name = (problems.match(empty) ?? problems.match(absent))?.[1];
  if (!name) return null;
  const scope = typeOf(node)?.replace(/\./g, "_");
  return t("validation_empty_field", {
    node,
    field: t([`field_${scope}_${name}`, `field_${name}`], {
      defaultValue: name,
    }),
  });
}
