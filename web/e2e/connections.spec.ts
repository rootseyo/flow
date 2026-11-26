import { expect, test } from "@playwright/test";

test("manage and verify a Jira connection", async ({ page }) => {
  const password = process.env.BRIGHTFLOW_TEST_ADMIN_PASSWORD;
  const token = process.env.BRIGHTFLOW_TEST_MOCK_TOKEN;
  test.skip(
    !password || !token,
    "Run with the PostgreSQL and Mock Jira fixture",
  );
  await page.goto("/");
  await page.getByLabel("Email address").fill("admin@example.test");
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Jira connections" })
    .click();
  await page.getByRole("button", { name: "Add connection" }).click();
  // Jira Data Center shows the redirect URL to register in its incoming link.
  await page.getByRole("radio", { name: /^Jira Data Center/ }).click();
  await expect(page.locator("code.copyable")).toContainText(
    "/api/connections/oauth/callback",
  );
  await expect(page.getByLabel("Jira Data Center URL")).toBeVisible();
  // Gmail needs BrightFlow's Google client, which this fixture does not configure.
  await expect(page.getByRole("radio", { name: /^Gmail/ })).toBeDisabled();
  await page.getByRole("radio", { name: /^Jira Cloud/ }).click();
  await page.getByLabel("Connection name").fill("Browser Jira");
  // OAuth is the default; API tokens are internal-use only and must be chosen explicitly.
  await page.getByLabel("Authentication").selectOption("api_token");
  await expect(page.getByText("Internal use only.")).toBeVisible();
  await page.getByLabel("Jira Cloud site").fill("https://demo.atlassian.net");
  await page.getByLabel("Email address").fill("jira@example.test");
  await page.getByLabel("API token", { exact: true }).fill(token!);
  await page.getByRole("button", { name: "Save connection" }).click();
  await expect(page.getByRole("status")).toHaveText("Connection saved.");
  await expect(page.getByLabel("API token", { exact: true })).toHaveValue("");
  await page.getByRole("button", { name: "Test connection" }).click();
  await expect(page.getByRole("status")).toHaveText(
    "Connected to Jira as Jira User.",
  );
  await page.getByRole("button", { name: "Refresh projects" }).click();
  await expect(page.getByText(/"key": "DEV"/)).toBeVisible();
  await page.getByRole("button", { name: "Delete connection" }).click();
  await page.getByRole("button", { name: "Confirm deletion" }).click();
  await expect(page.getByRole("status")).toHaveText("Connection deleted.");
});
