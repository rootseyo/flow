import { expect, test } from "@playwright/test";

test("Overview checklist tracks workflow creation and first run", async ({
  page,
}) => {
  const password = process.env.BRIGHTFLOW_TEST_ADMIN_PASSWORD;
  test.skip(!password, "Run with the PostgreSQL workflow fixture");

  await page.goto("/");
  await page.getByLabel("Email address").fill("admin@example.test");
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Get started" }),
  ).toBeVisible();

  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("radio", { name: "Manual run" }).click();
  await page.getByRole("radio", { name: /^Blank workflow/ }).click();
  await page.getByLabel("Workflow name").fill("Checklist run");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await expect(
    page.getByRole("heading", { name: "Checklist run" }),
  ).toBeVisible();

  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.getByTestId("execution-status")).toHaveText("Succeeded");

  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Overview" })
    .click();
  await expect(
    page.locator("li.checklistItem", { hasText: "Create a workflow" }),
  ).toHaveClass(/done/);
  await expect(
    page.locator("li.checklistItem", { hasText: "Check the first run" }),
  ).toHaveClass(/done/);
});
