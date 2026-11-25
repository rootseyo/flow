import { test, expect } from "@playwright/test";
import { randomUUID } from "node:crypto";
test("create an administrator, sign in and return to the workspace", async ({
  page,
}) => {
  const password = randomUUID();
  await page.goto("/");
  await expect(
    page.getByRole("heading", { name: "Create your administrator account" }),
  ).toBeVisible();
  await page.screenshot({
    path: test.info().outputPath("setup.png"),
    fullPage: true,
  });
  await page.getByLabel("Email address").fill("test@example.com");
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Continue" }).click();
  await page.getByLabel("Workspace name").fill("Operations");
  await page.getByRole("button", { name: "Continue" }).click();
  await page.getByRole("button", { name: "Create workspace" }).click();
  await expect(
    page.getByRole("heading", { name: "Sign in to BrightFlow" }),
  ).toBeVisible();
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Operations" })).toBeVisible();
  await page.reload();
  await expect(page.getByText("Administrator", { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(
    page.getByRole("heading", { name: "Sign in to BrightFlow" }),
  ).toBeVisible();
});
