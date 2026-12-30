import { expect, test } from "@playwright/test";

test("manage connections across services and see test results", async ({ page }) => {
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
    .getByRole("button", { name: "Connections", exact: true })
    .click();
  await page.getByRole("button", { name: "Add connection" }).click();
  // BrightFlow connects to Atlassian Cloud only: Jira Data Center is not offered.
  await expect(page.getByRole("radio", { name: /^Jira Cloud/ })).toBeVisible();
  await expect(
    page.getByRole("radio", { name: /^Jira Data Center/ }),
  ).toHaveCount(0);
  // Gmail needs BrightFlow's Google client, which this fixture does not configure.
  await expect(page.getByRole("radio", { name: /^Gmail/ })).toBeDisabled();
  await expect(page.getByLabel("Client secret")).toHaveCount(0);
  await expect(page.getByLabel("Connection name")).toHaveCount(0);
  await expect(page.getByLabel("Jira Cloud site")).toHaveCount(0);
  const legacyOrigin = new URL(page.url()).origin;
  // Observe the navigation without contacting a real Atlassian tenant.
  await page.route("https://auth.atlassian.com/authorize?**", (route) =>
    route.fulfill({ contentType: "text/plain", body: "Atlassian consent fixture" }),
  );
  await page.getByRole("button", { name: "Connect on Atlassian" }).click();
  await expect(page).toHaveURL(/^https:\/\/auth\.atlassian\.com\/authorize\?/);
  expect(new URL(page.url()).searchParams.get("audience")).toBe("api.atlassian.com");
  await page.goto(legacyOrigin);

  // Seed a legacy connection so the test also exercises existing connections.
  const legacy = await page.request.post("/api/v1/connections", {
    data: {
      name: "Browser Jira", authType: "api_token", site: "https://demo.atlassian.net",
      email: "jira@example.test", token: "invalid-fixture-token",
    },
  });
  expect(legacy.status()).toBe(201);
  await page.getByRole("navigation").getByRole("button", { name: "Connections", exact: true }).click();
  const jira = page.getByRole("region", { name: "Jira Cloud" });
  const jiraRow = jira.getByRole("button", { name: /Browser Jira/ });
  await jiraRow.click();
  await page.getByRole("button", { name: "Test connection" }).click();
  await expect(page.getByRole("alert")).toBeVisible();
  await expect(jiraRow).toContainText("Authentication failed");

  await page.getByLabel("API token", { exact: true }).fill(token!);
  await page.getByRole("button", { name: "Save connection" }).click();
  await expect(page.getByRole("status")).toHaveText("Connection saved.");
  await page.getByRole("button", { name: "Test connection" }).click();
  await expect(page.getByRole("status")).toHaveText(
    "Connected to Jira Cloud as Jira User.",
  );
  await expect(jiraRow).toContainText("Connected");
  await page.getByRole("button", { name: "Refresh projects" }).click();
  await expect(page.getByRole("cell", { name: "DEV", exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Add connection" }).click();
  await page.getByRole("radio", { name: /^Confluence Cloud/ }).click();
  await page.getByLabel("Connection name").fill("Browser Confluence");
  await page.getByLabel("Cloud ID").fill("4af75a2c-00c3-4f2c-a627-2514fcb6cfa1");
  await page.getByLabel("Client ID").fill("fixture-client-id");
  await page.getByLabel("Client secret").fill("fixture-client-secret");
  await page.getByRole("button", { name: "Save connection" }).click();
  await expect(page.getByRole("status")).toHaveText("Connection saved.");
  const confluence = page.getByRole("region", { name: "Confluence Cloud" });
  const confluenceRow = confluence.getByRole("button", { name: /Browser Confluence/ });
  await expect(confluenceRow).toContainText("Not tested");
  await expect(jiraRow).toContainText("Connected");
  await expect(page.getByRole("button", { name: "Refresh projects" })).toHaveCount(0);
  await jiraRow.click();
  await page.getByRole("button", { name: "Delete connection" }).click();
  await page.getByRole("button", { name: "Confirm deletion" }).click();
  await expect(page.getByRole("status")).toHaveText("Connection deleted.");
  await expect(confluenceRow).toBeVisible();
});
