import { test, expect, type APIRequestContext } from "@playwright/test";
import { randomUUID } from "node:crypto";

const inbox = process.env.BRIGHTFLOW_TEST_INBOX;

async function link(request: APIRequestContext, to: string, previous = "") {
  for (let i = 0; i < 50; i++) {
    const text = await (
      await request.get(`${inbox}/last?to=${encodeURIComponent(to)}`)
    ).text();
    if (text && text !== previous) return text;
    await new Promise((r) => setTimeout(r, 200));
  }
  throw new Error("no email for " + to);
}

test("sign up by email, confirm, reset the password and delete the account", async ({
  page,
  request,
}) => {
  test.skip(!inbox, "Run with the Go browser test (fake SMTP inbox)");
  const email = `user-${randomUUID().slice(0, 8)}@example.test`;
  const password = randomUUID();
  await page.goto("/");
  await expect(
    page.getByRole("heading", { name: "Sign in to BrightFlow" }),
  ).toBeVisible();
  // SaaS: no instance setup, no self-hosted wording.
  await expect(page.getByText("Self-hosted instance")).toHaveCount(0);

  await page.getByRole("button", { name: "Create an account" }).click();
  await page.getByLabel("Your name").fill("Test User");
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("checkbox").check();
  await page.screenshot({
    path: test.info().outputPath("signup.png"),
    fullPage: true,
  });
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(
    page.getByRole("heading", { name: "Check your email" }),
  ).toBeVisible();

  // Signing in before confirming offers to resend the link.
  await page.getByRole("button", { name: "Back to sign in" }).click();
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("Confirm your email");

  const confirm = await link(request, email);
  await page.goto(confirm);
  await expect(page.getByRole("status")).toContainText("email is confirmed");
  await expect(
    page.getByRole("heading", { name: "Test User's workspace" }),
  ).toBeVisible();
  await expect(page.getByText("Administrator", { exact: true })).toBeVisible();

  // Password reset.
  await page.getByRole("button", { name: "Sign out" }).click();
  await page.getByRole("button", { name: "Forgot your password?" }).click();
  await page.getByLabel("Email address").fill(email);
  await page.getByRole("button", { name: "Send reset link" }).click();
  await expect(
    page.getByRole("heading", { name: "Check your email" }),
  ).toBeVisible();
  const reset = await link(request, email, confirm);
  await page.goto(reset);
  const next = randomUUID();
  await page.getByLabel("New password").fill(next);
  await page.getByRole("button", { name: "Set password" }).click();
  await expect(page.getByRole("status")).toContainText("password was changed");
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password", { exact: true }).fill(next);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Test User's workspace" }),
  ).toBeVisible();

  // Account settings and deletion.
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Account" })
    .click();
  await expect(page.getByRole("heading", { name: email })).toBeVisible();
  await page.getByRole("button", { name: "Delete account" }).click();
  await page.getByLabel("Enter your password to confirm").fill(next);
  await page.getByRole("button", { name: "Delete permanently" }).click();
  await expect(
    page.getByRole("heading", { name: "Sign in to BrightFlow" }),
  ).toBeVisible();
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password", { exact: true }).fill(next);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("incorrect");
});
