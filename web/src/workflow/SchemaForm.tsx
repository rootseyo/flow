import type { TFunction } from "i18next";
import type { Config } from "./model";

export type JSONSchema = {
  $ref?: string;
  type?: string;
  enum?: unknown[];
  properties?: Record<string, JSONSchema>;
  "x-hidden"?: boolean;
  required?: string[];
  minimum?: number;
  maximum?: number;
  minLength?: number;
  maxLength?: number;
  default?: unknown;
  items?: JSONSchema;
  pattern?: string;
  /** Names a list of dynamic options supplied by the editor, e.g. "connections". */
  "x-options"?: string;
  /** Narrows "connections" options to one connector, e.g. "jira". */
  "x-connector"?: string;
  /** "template": plain text in which {{ expression }} parts are CEL. */
  "x-format"?: string;
  /** Shows the field only while another field has the given value. */
  "x-when"?: Record<string, unknown>;
  $defs?: Record<string, JSONSchema>;
};

export type Option = { value: string; label: string };

/** Resolves a local JSON pointer such as "#/$defs/forEachConfig". */
export function resolve(
  root: JSONSchema,
  schema: JSONSchema | string,
): JSONSchema {
  let current: JSONSchema =
    typeof schema === "string" ? { $ref: schema } : schema;
  for (let guard = 0; current.$ref && guard < 8; guard++) {
    const path = current.$ref.replace(/^#\//, "").split("/");
    let next: unknown = root;
    for (const part of path) {
      next = (next as Record<string, unknown> | undefined)?.[
        part.replace(/~1/g, "/").replace(/~0/g, "~")
      ];
    }
    current = (next as JSONSchema | undefined) ?? {};
  }
  return current;
}

/** Builds an initial configuration from schema defaults and required fields. */
export function defaults(root: JSONSchema, pointer: string): Config {
  const schema = resolve(root, pointer);
  const config: Config = {};
  for (const [name, raw] of Object.entries(schema.properties ?? {})) {
    const property = resolve(root, raw);
    if (property.default !== undefined) config[name] = property.default;
    else if (schema.required?.includes(name) && property.type === "string")
      config[name] = "";
    else if (schema.required?.includes(name) && property.type === "integer")
      config[name] = property.minimum ?? 0;
    else if (schema.required?.includes(name) && property.type === "array")
      config[name] = [];
  }
  return config;
}

export function SchemaForm({
  root,
  pointer,
  value,
  onChange,
  t,
  disabled,
  prefix,
  options = {},
}: {
  root: JSONSchema;
  pointer: string;
  value: Config;
  onChange: (value: Config) => void;
  t: TFunction;
  disabled: boolean;
  prefix: string;
  options?: Record<string, Option[]>;
}) {
  const schema = resolve(root, pointer);
  const properties = Object.entries(schema.properties ?? {});
  // Node types may label a shared field name differently: "field_<type>_<name>"
  // (e.g. field_http_request_query) wins over "field_<name>".
  const scope = (pointer.split("/").pop() ?? "").replace(/Config$/, "");
  if (properties.length === 0) return <p className="hint">{t("no_config")}</p>;
  const set = (name: string, next: unknown) => {
    const copy = { ...value };
    if (next === undefined) delete copy[name];
    else copy[name] = next;
    onChange(copy);
  };
  return (
    <>
      {properties.map(([name, raw]) => {
        const property = resolve(root, raw);
        // Values the editor manages itself, such as a command approval.
        if (property["x-hidden"]) return null;
        if (
          Object.entries(property["x-when"] ?? {}).some(
            ([other, wanted]) => value[other] !== wanted,
          )
        )
          return null;
        const id = `${prefix}-${name}`;
        const label = t([`field_${scope}_${name}`, `field_${name}`], {
          defaultValue: name,
        });
        const help = t([`field_${scope}_${name}_help`, `field_${name}_help`], {
          defaultValue: "",
        });
        const required = schema.required?.includes(name) ?? false;
        const current = value[name];
        let control;
        const items = property.items
          ? resolve(root, property.items)
          : undefined;
        const dynamic =
          property["x-options"] &&
          property["x-options"] +
            (property["x-connector"] ? ":" + property["x-connector"] : "");
        if (property.type === "array" && (items?.enum || dynamic)) {
          const selected = Array.isArray(current) ? current.map(String) : [];
          // A chosen value that is no longer offered stays visible, so it can be removed.
          const known = dynamic ? (options[dynamic] ?? []) : [];
          const choices: Option[] = items?.enum
            ? items.enum.map((option) => ({
                value: String(option),
                label: t("option_" + String(option).replace(/\./g, "_"), {
                  defaultValue: String(option),
                }),
              }))
            : [
                ...known,
                ...selected
                  .filter((v) => !known.some((o) => o.value === v))
                  .map((v) => ({ value: v, label: t("option_unavailable") })),
              ];
          return (
            <fieldset className="field checks" key={name} disabled={disabled}>
              <legend>
                {label}
                {required && <span aria-hidden="true"> *</span>}
              </legend>
              {choices.length === 0 && (
                <small className="hint">{t("no_options")}</small>
              )}
              {choices.map(({ value, label }) => {
                return (
                  <label key={value} className="checkOption">
                    <input
                      type="checkbox"
                      className="check"
                      checked={selected.includes(value)}
                      onChange={(e) =>
                        set(
                          name,
                          e.target.checked
                            ? [...selected, value]
                            : selected.filter((v) => v !== value),
                        )
                      }
                    />
                    {label}
                  </label>
                );
              })}
              {help && <small className="hint">{help}</small>}
            </fieldset>
          );
        }
        if (property.type === "array") {
          control = (
            <input
              id={id}
              disabled={disabled}
              value={Array.isArray(current) ? current.join(", ") : ""}
              onChange={(e) =>
                set(
                  name,
                  e.target.value
                    .split(",")
                    .map((v) => v.trim())
                    .filter(Boolean),
                )
              }
            />
          );
        } else if (dynamic) {
          const choices = options[dynamic] ?? [];
          control = (
            <select
              id={id}
              disabled={disabled}
              required={required}
              value={String(current ?? "")}
              onChange={(e) => set(name, e.target.value || undefined)}
            >
              <option value="">{t("choose_option")}</option>
              {choices.map((choice) => (
                <option key={choice.value} value={choice.value}>
                  {choice.label}
                </option>
              ))}
            </select>
          );
        } else if (property.enum) {
          control = (
            <select
              id={id}
              disabled={disabled}
              value={String(current ?? "")}
              onChange={(e) => set(name, e.target.value || undefined)}
            >
              {!required && <option value="" />}
              {property.enum.map((option) => (
                <option key={String(option)} value={String(option)}>
                  {t("option_" + String(option).replace(/\./g, "_"), {
                    defaultValue: String(option),
                  })}
                </option>
              ))}
            </select>
          );
        } else if (property.type === "integer" || property.type === "number") {
          control = (
            <input
              id={id}
              type="number"
              disabled={disabled}
              required={required}
              min={property.minimum}
              max={property.maximum}
              step={property.type === "integer" ? 1 : "any"}
              value={typeof current === "number" ? current : ""}
              onChange={(e) =>
                set(
                  name,
                  e.target.value === "" ? undefined : Number(e.target.value),
                )
              }
            />
          );
        } else if (property.type === "boolean") {
          control = (
            <input
              id={id}
              type="checkbox"
              className="check"
              disabled={disabled}
              checked={current === true}
              onChange={(e) => set(name, e.target.checked)}
            />
          );
        } else if (property["x-format"] === "template") {
          // Long text such as an AI prompt, with {{ expression }} placeholders.
          control = (
            <textarea
              id={id}
              className="template"
              rows={name === "prompt" ? 6 : 3}
              disabled={disabled}
              required={required}
              maxLength={property.maxLength}
              value={typeof current === "string" ? current : ""}
              onChange={(e) =>
                set(
                  name,
                  e.target.value === "" && !required
                    ? undefined
                    : e.target.value,
                )
              }
            />
          );
        } else {
          // Strings, including CEL expressions, use a code-friendly text area.
          control = (
            <textarea
              id={id}
              className="code"
              rows={(property.maxLength ?? 0) > 200 ? 3 : 1}
              spellCheck={false}
              disabled={disabled}
              required={required}
              maxLength={property.maxLength}
              value={typeof current === "string" ? current : ""}
              // A cleared optional field is absent rather than an empty string.
              onChange={(e) =>
                set(
                  name,
                  e.target.value === "" && !required
                    ? undefined
                    : e.target.value,
                )
              }
            />
          );
        }
        return (
          <div className="field" key={name}>
            <label htmlFor={id}>
              {label}
              {required && <span aria-hidden="true"> *</span>}
            </label>
            {control}
            {help && <small className="hint">{help}</small>}
          </div>
        );
      })}
    </>
  );
}
