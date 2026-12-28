import { expect, test, type Page } from "@playwright/test";

const password = process.env.BRIGHTFLOW_TEST_POLICY_PASSWORD;

async function signIn(page: Page, email: string, path: string) {
  await page.goto(path);
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
}

test("an administrator reserves agent tasks and an editor is told why", async ({ page, browser }) => {
  test.skip(!password, "Run with the PostgreSQL policy fixture");
  await signIn(page, "admin@example.test", "/members");
  const rule = page.getByRole("checkbox", { name: /Only administrators publish workflows with agent tasks/ });
  await expect(rule).not.toBeChecked();
  // The box follows the stored setting, so it changes after the answer.
  await rule.click();
  await expect(rule).toBeChecked();
  await expect(page.getByTestId("workspace-policies").getByRole("note")).toBeVisible();
  await page.reload();
  await expect(rule).toBeChecked();

  const other = await browser.newContext({ baseURL: process.env.BRIGHTFLOW_TEST_URL });
  const editor = await other.newPage();
  await signIn(editor, "editor@example.test", `/workflows/${process.env.BRIGHTFLOW_TEST_POLICY_WORKFLOW}`);
  await editor.getByRole("button", { name: "Publish" }).click();
  await expect(editor.getByRole("alert")).toContainText("lets only administrators publish workflows with agent tasks");
  await other.close();
});
