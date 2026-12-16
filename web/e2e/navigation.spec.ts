import { expect, test } from "@playwright/test";

test("deep links, browser back/reload, skip link, and template error layout", async ({
  page,
}) => {
  const password = process.env.BRIGHTFLOW_TEST_ADMIN_PASSWORD;
  test.skip(!password, "Run with the PostgreSQL workflow fixture");

  await page.goto("/");
  await page.getByLabel("Email address").fill("admin@example.test");
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("navigation")).toBeVisible();

  // Item 7: Skip link focuses main content on first Tab after page load.
  await page.reload();
  await expect(page.getByRole("navigation")).toBeVisible();
  await page.keyboard.press("Tab");
  const skip = page.getByRole("link", { name: "Skip to main content" });
  await expect(skip).toBeFocused();
  await page.keyboard.press("Enter");
  await expect
    .poll(() => page.evaluate(() => document.activeElement?.id))
    .toBe("main-content");

  // Navigate to Workflows.
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Workflows" })
    .click();
  await expect(page).toHaveURL(/\/workflows$/);
  await page.getByRole("button", { name: "New workflow" }).click();

  // Item 8: Schedule template without a connection does not overlap label and error.
  await page.getByRole("radio", { name: "Schedule" }).click();
  await page
    .getByRole("radio", { name: /Daily unassigned issues email/ })
    .click();
  const fieldLabel = page.locator("label", { hasText: "Jira connection" });
  const errorBox = await fieldLabel.locator("small.error").boundingBox();
  const labelBox = await fieldLabel.boundingBox();
  expect(errorBox).not.toBeNull();
  expect(labelBox).not.toBeNull();
  // The error box sits below the label text rather than overlapping the top of the label.
  expect(errorBox!.y).toBeGreaterThan(labelBox!.y + 12);

  // Item 1: Creating a workflow updates the URL, survives reload, and supports goBack.
  await page.getByRole("radio", { name: "Manual run" }).click();
  await page.getByRole("radio", { name: /^Blank workflow/ }).click();
  await page.getByLabel("Workflow name").fill("Deep link test");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await expect(
    page.getByRole("heading", { name: "Deep link test" }),
  ).toBeVisible();
  await expect(page).toHaveURL(/\/workflows\/[0-9a-f-]{36}$/);

  await page.reload();
  await expect(
    page.getByRole("heading", { name: "Deep link test" }),
  ).toBeVisible();

  // Clean editor: goBack twice returns to /workflows then /.
  await page.goBack();
  await expect(page).toHaveURL(/\/workflows$/);
  await page.goBack();
  await expect(page).toHaveURL(/\/(#main-content)?$/);
  await expect(page.getByRole("navigation")).toBeVisible();

  // Dirty editor: goBack triggers Discard changes without leaving.
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page.getByRole("button", { name: /Deep link test/ }).click();
  await expect(page).toHaveURL(/\/workflows\/[0-9a-f-]{36}$/);
  await page.locator(".react-flow__node", { hasText: "start" }).click();
  await page.getByRole("button", { name: "Transform" }).click();
  await page.goBack();
  const discard = page.getByRole("button", { name: "Discard changes" });
  await expect(discard).toBeVisible();
  await discard.click();
  await expect(page).toHaveURL(/\/workflows$/);

  // Item 4: Rename workflow in editor and verify it appears with Off status in the list.
  await page.getByRole("button", { name: /Deep link test/ }).click();
  await expect(page).toHaveURL(/\/workflows\/[0-9a-f-]{36}$/);
  await page.getByRole("button", { name: "Rename workflow" }).click();
  const renameInput = page.getByRole("textbox", { name: "Rename workflow" });
  await renameInput.fill("Renamed deep link");
  await renameInput.press("Enter");
  await expect(
    page.getByRole("heading", { name: "Renamed deep link" }),
  ).toBeVisible();
  await page
    .locator(".editorTop")
    .getByRole("button", { name: "Workflows" })
    .click();
  await expect(page).toHaveURL(/\/workflows$/);
  await expect(
    page.getByRole("button", { name: /Renamed deep link/ }),
  ).toContainText("Off");

  // Item 5: Run once, open Executions, Run again, and verify 2 rows appear.
  await page.getByRole("button", { name: /Renamed deep link/ }).click();
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.getByTestId("execution-status")).toHaveText("Succeeded");
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Executions" })
    .click();
  await expect(page).toHaveURL(/\/executions$/);
  await page
    .locator("tbody tr", { hasText: "Renamed deep link" })
    .first()
    .click();
  await page.getByRole("button", { name: "Run again" }).click();
  await page
    .getByRole("dialog", { name: "Run again with the same input?" })
    .getByRole("button", { name: "Run again" })
    .click();
  await expect(
    page.locator("tbody tr", { hasText: "Renamed deep link" }),
  ).toHaveCount(2);
});
