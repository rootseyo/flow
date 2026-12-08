import { afterEach, expect, test, vi } from "vitest";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { Connections, creatableKinds, httpBody } from "./Connections";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

test("creates an HTTP connection without leaking fields of other schemes", async () => {
  const posted: unknown[] = [];
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string, init?: RequestInit) => {
      if (init?.method === "POST") {
        const body = JSON.parse(String(init.body));
        posted.push(body);
        return Promise.resolve(
          new Response(
            JSON.stringify({
              ...body,
              id: "6cf75a2c-00c3-4f2c-a627-2514fcb6cfa3",
              status: "DISCONNECTED",
              support: "supported",
              revision: 1,
              createdAt: "2026-12-08T00:00:00Z",
            }),
            { status: 201 },
          ),
        );
      }
      return Promise.resolve(
        new Response(
          JSON.stringify(
            url.endsWith("connectors")
              ? { items: [{ type: "http", available: true }] }
              : { items: [] },
          ),
        ),
      );
    }),
  );
  render(<Connections lang="en" back={() => {}} />);
  fireEvent.click(
    await screen.findByRole("button", { name: "Add connection" }),
  );
  fireEvent.click(await screen.findByRole("radio", { name: /HTTP API/ }));
  expect(screen.getByText(/Atlassian sites are not allowed/)).toBeTruthy();
  fireEvent.change(screen.getByLabelText("Connection name"), {
    target: { value: "Hooks" },
  });
  fireEvent.change(screen.getByLabelText("Base URL"), {
    target: { value: "https://api.example.com/v1" },
  });
  fireEvent.change(screen.getByLabelText("Authentication"), {
    target: { value: "http_header" },
  });
  expect(screen.queryByLabelText("User name")).toBeNull();
  fireEvent.change(screen.getByLabelText("Header name"), {
    target: { value: "X-API-Key" },
  });
  fireEvent.change(screen.getByLabelText("Token, password or header value"), {
    target: { value: "s3cret value" },
  });
  fireEvent.click(screen.getByRole("button", { name: "Save connection" }));
  await waitFor(() => expect(posted).toHaveLength(1));
  expect(posted[0]).toMatchObject({
    name: "Hooks",
    connector: "http",
    authType: "http_header",
    site: "https://api.example.com/v1",
    clientId: "X-API-Key",
    token: "s3cret value",
    email: "",
    cloudId: "",
    clientSecret: "",
  });
});

test("sends the user name only for Basic authentication", () => {
  const input = {
    name: "n",
    connector: "http" as const,
    authType: "http_bearer" as const,
    site: "https://api.example.com",
    email: "bot",
    clientId: "X-Key",
    cloudId: "x",
    clientSecret: "x",
    token: "t",
    eventMode: "polling" as const,
  };
  expect(httpBody(input)).toMatchObject({
    email: "",
    clientId: "",
    cloudId: "",
  });
  expect(httpBody({ ...input, authType: "http_basic" })).toMatchObject({
    email: "bot",
    clientId: "",
  });
});

test("offers Jira Data Center only when the server lists its auth method", () => {
  const cloudOnly = {
    items: [
      { type: "jira", authMethods: [{ type: "oauth_client_credentials" }] },
    ],
  };
  expect(creatableKinds(cloudOnly)).toEqual([
    "jira_cloud",
    "confluence",
    "gmail",
    "http",
  ]);
  expect(creatableKinds({ items: [] })).not.toContain("jira_dc");
  expect(
    creatableKinds({
      items: [
        {
          type: "jira",
          authMethods: [
            { type: "oauth_client_credentials" },
            { type: "oauth_authorization_code" },
          ],
        },
      ],
    }),
  ).toContain("jira_dc");
});

test("the add form has no Jira Data Center choice by default", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn((url: string) =>
      Promise.resolve(
        new Response(
          JSON.stringify(
            url.endsWith("connectors")
              ? {
                  items: [
                    {
                      type: "jira",
                      available: true,
                      authMethods: [{ type: "oauth_client_credentials" }],
                    },
                  ],
                }
              : { items: [] },
          ),
        ),
      ),
    ),
  );
  render(<Connections lang="en" back={() => {}} />);
  expect(
    await screen.findByRole("heading", { level: 1, name: "Connections" }),
  ).toBeTruthy();
  fireEvent.click(
    await screen.findByRole("button", { name: "Add connection" }),
  );
  expect(
    await screen.findByRole("radio", { name: /^Jira Cloud/ }),
  ).toBeTruthy();
  expect(screen.queryByRole("radio", { name: /^Jira Data Center/ })).toBeNull();
});
