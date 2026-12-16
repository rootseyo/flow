import { expect, test } from "@playwright/test";

test("configure, activate and observe a Jira polling trigger", async ({
  page,
}) => {
  const password = process.env.BRIGHTFLOW_TEST_ADMIN_PASSWORD;
  test.skip(!password, "Run with the PostgreSQL and mock Jira polling fixture");
  await page.goto("/");
  await page.getByLabel("Email address").fill("admin@example.test");
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();

  // Connections show OAuth status and the compliance notice.
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Connections", exact: true })
    .click();
  await page.getByRole("button", { name: /Jira OAuth/ }).click();
  await expect(page.getByText("pending Atlassian confirmation")).toBeVisible();
  await expect(page.locator("dd.status")).toHaveText("Connected");

  // Build a workflow with a Jira polling trigger.
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("radio", { name: "Manual run" }).click();
  await page.getByRole("radio", { name: /^Blank workflow/ }).click();
  await page.getByLabel("Workflow name").fill("Browser polling");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await page.locator(".react-flow__node", { hasText: "start" }).click();
  await page.getByLabel("Trigger type").selectOption("jira.trigger");
  await page
    .getByLabel(/^Connection/)
    .selectOption({ label: "Jira OAuth (Connected)" });
  await expect(
    page.getByRole("checkbox", { name: "Issue created" }),
  ).toBeChecked();
  await page.getByLabel(/JQL filter/).fill("project = DEV");
  await page.getByLabel(/Polling interval/).fill("30");
  await page.getByRole("button", { name: "Test JQL" }).click();
  await expect(page.locator(".preview")).toContainText(
    "About 7 matching issues",
  );
  await page.getByRole("button", { name: "Transform" }).click();
  await page.getByLabel(/CEL expression/).fill("{'key': input.resourceKey}");
  // A Jira action: comment on the issue that triggered the run.
  await page.getByRole("button", { name: "Add Jira comment" }).click();
  await page
    .getByLabel(/^Connection/)
    .selectOption({ label: "Jira OAuth (Connected)" });
  await expect(page.getByLabel(/^Issue/)).toHaveValue("input.resourceKey");
  await page
    .getByLabel(/Comment text/)
    .fill("'Seen by BrightFlow: ' + input.resourceKey");
  await page.getByRole("button", { name: "Publish" }).click();
  await expect(page.getByRole("status")).toHaveText("Published version 2.");

  await page.getByRole("button", { name: "Activate version 2" }).click();
  await expect(page.getByTestId("activation-state")).toContainText(
    "Active: version 2",
  );

  // Poll now from Event sources and wait for the new issue's event.
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Event sources" })
    .click();
  await expect(page.locator("tbody tr").first()).toContainText("project = DEV");
  await page.getByRole("button", { name: "Poll now" }).first().click();
  await expect(page.getByRole("status")).toHaveText("Poll scheduled.");
  await expect(async () => {
    await page.getByRole("button", { name: "Refresh" }).click();
    await expect(page.locator(".nodeResults")).toContainText(
      "DEV-20 · Issue created",
      { timeout: 1000 },
    );
  }).toPass({ timeout: 40000 });

  // The event started the workflow.
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page.getByRole("button", { name: /Browser polling/ }).click();
  await expect(async () => {
    await page.reload();
    await page
      .getByRole("navigation")
      .getByRole("button", { name: "Workflows" })
      .click();
    await page.getByRole("button", { name: /Browser polling/ }).click();
    await expect(
      page.getByRole("button", { name: /Version 2 · Succeeded/ }),
    ).toBeVisible({ timeout: 2000 });
  }).toPass({ timeout: 30000 });
});
