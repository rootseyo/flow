import { readFile } from "node:fs/promises";
import { expect, test, type Page } from "@playwright/test";

const password = process.env.BRIGHTFLOW_TEST_APPROVAL_PASSWORD;
const shots = process.env.BRIGHTFLOW_TEST_SCREENSHOTS;

async function signIn(page: Page, email: string, path: string) {
  await page.goto(path);
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
}

test("build an approval flow and decide it on a phone", async ({ page, browser }) => {
  test.skip(!password, "Run with the PostgreSQL approval fixture");
  await signIn(page, "admin@example.test", "/workflows");
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("radio", { name: "Manual run" }).click();
  await page.getByRole("radio", { name: /^Blank workflow/ }).click();
  await page.getByLabel("Workflow name").fill("Browser approval");
  await page.getByRole("button", { name: "Create workflow" }).click();
  const node = (id: string) =>
    page.locator(".react-flow__node", { hasText: new RegExp(`^.*${id}`) });
  await node("start").click();

  await page.getByRole("button", { name: "Approval", exact: true }).click();
  await expect(page.getByLabel("Step ID")).toHaveValue("approval1");
  await page.getByLabel("Title").fill("Deploy {{ input.app }}");
  await page.getByLabel("Details for the approver").fill("Version {{ input.version }}");
  await expect(page.getByRole("group", { name: /Members/ })).toHaveCount(0);
  await page.getByLabel("Approvers").selectOption("members");
  await page.getByRole("checkbox", { name: /lead@example.test/ }).check();

  // New steps after an approval start on its approved, then its rejected branch.
  await page.getByRole("button", { name: "Transform" }).click();
  await page.getByLabel(/CEL expression/).fill("'deployed'");
  await node("approval1").click();
  await expect(page.locator(".edgeList")).toContainText("(approved)");
  await page.getByRole("button", { name: "Stop with failure" }).click();
  await node("approval1").click();
  await expect(page.locator(".edgeList")).toContainText("(rejected)");
  if (shots) await page.screenshot({ path: `${shots}/editor.png`, fullPage: true });
  await page.getByRole("button", { name: "Publish" }).click();
  await expect(page.getByRole("status")).toHaveText("Published version 2.");
  await page.getByLabel("Input JSON").fill('{"app": "warehouse", "version": "1.4"}');
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.getByTestId("execution-status")).toHaveText("Waiting for approval");

  const phone = await browser.newContext({
    viewport: { width: 375, height: 812 },
    hasTouch: true,
    isMobile: true,
    baseURL: process.env.BRIGHTFLOW_TEST_URL,
  });
  const mobile = await phone.newPage();
  // The email links straight to the page, and the menu reaches it without the email.
  await signIn(mobile, "lead@example.test", "/approvals");
  await expect(mobile.getByRole("heading", { name: "Approvals", exact: true })).toBeVisible();
  await mobile.getByRole("navigation").getByRole("button", { name: "Overview" }).tap();
  await mobile.getByRole("navigation").getByRole("button", { name: "Approvals" }).tap();
  await expect(mobile.getByRole("heading", { name: "Deploy warehouse" })).toBeVisible();
  await expect(mobile.getByText("Version 1.4")).toBeVisible();
  const approve = mobile.getByRole("button", { name: "Approve", exact: true });
  const box = (await approve.boundingBox())!;
  expect(box.height).toBeGreaterThanOrEqual(44);
  // Nothing makes the page scroll sideways.
  expect(
    await mobile.evaluate(() => document.documentElement.scrollWidth - window.innerWidth),
  ).toBeLessThanOrEqual(0);
  if (shots) await mobile.screenshot({ path: `${shots}/phone.png`, fullPage: true });
  await approve.tap();
  await mobile.getByRole("dialog").getByRole("button", { name: "Approve" }).tap();
  await expect(mobile.getByRole("status")).toContainText("Approved.");
  await expect(mobile.getByTestId("report-export")).toHaveCount(0);
  await phone.close();

  // The desktop follows the run to its end without a reload.
  await expect(page.getByTestId("execution-status")).toHaveText("Succeeded");
  await expect(page.locator(".nodeResults li.succeeded", { hasText: "approval1" })).toContainText("approved");

  // The administrator takes the decision out as a report; the approver cannot.
  await page.getByRole("navigation").getByRole("button", { name: "Approvals" }).click();
  const waiting = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download CSV" }).click();
  const file = await waiting;
  expect(file.suggestedFilename()).toMatch(/^brightflow-report-.*\.csv$/);
  const csv = await readFile(await file.path(), "utf8");
  expect(csv.startsWith("\ufeffRun started,")).toBe(true);
  expect(csv).toContain("Deploy warehouse,Version 1.4,");
  if (shots) await page.screenshot({ path: `${shots}/report.png`, fullPage: true });
});
