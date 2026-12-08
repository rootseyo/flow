import { expect, test } from "vitest";
import {
  instantiate,
  startsFor,
  templatesFor,
  type Template,
} from "./NewWorkflow";

const tpl = (
  id: string,
  start: Template["start"],
  apps: Template["apps"],
): Template => ({
  id,
  start,
  apps,
  definition: {
    schemaVersion: 1,
    nodes: [
      {
        id: "mail",
        type: "gmail.sendEmail",
        config: {
          connectionId: "$gmail",
          to: "''",
          subject: "'@@subject_key@@'",
          body: "input.body",
        },
      },
    ],
    edges: [],
  },
  layout: { nodes: {} },
});

test("templates fill connection IDs and escape localized text for CEL", () => {
  const definition = instantiate(
    tpl("t", "manual", ["gmail"]),
    { gmail: "6cf75a2c-00c3-4f2c-a627-2514fcb6cfa3" },
    () => `it's "quoted" \\ text`,
  );
  const config = definition.nodes[0].config as Record<string, string>;
  expect(config.connectionId).toBe("6cf75a2c-00c3-4f2c-a627-2514fcb6cfa3");
  expect(config.subject).toBe(`'it\\'s "quoted" \\\\ text'`);
});

test("a starting point offers templates that use its app, its own trigger first", () => {
  const all = [
    tpl("digest", "schedule", ["jira", "gmail"]),
    tpl("urgent", "jira", ["jira"]),
    tpl("page", "manual", ["confluence"]),
  ];
  expect(templatesFor("jira_dc", all).map((t) => t.id)).toEqual([
    "urgent",
    "digest",
  ]);
  expect(templatesFor("gmail", all).map((t) => t.id)).toEqual(["digest"]);
  expect(templatesFor("manual", all).map((t) => t.id)).toEqual(["page"]);
});

test("Jira Data Center is a starting point only with an existing Data Center connection", () => {
  const ids = (c: Parameters<typeof startsFor>[0]) =>
    startsFor(c).map((s) => s.id);
  expect(ids([])).not.toContain("jira_dc");
  expect(
    ids([
      {
        id: "a",
        name: "Cloud",
        connector: "jira",
        authType: "oauth_client_credentials",
        status: "CONNECTED",
      },
    ]),
  ).not.toContain("jira_dc");
  expect(
    ids([
      {
        id: "b",
        name: "DC",
        connector: "jira",
        authType: "oauth_authorization_code",
        status: "CONNECTED",
      },
    ]),
  ).toContain("jira_dc");
});
