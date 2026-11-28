import {
  test,
  expect,
  type APIRequestContext,
  type Page,
} from "@playwright/test";
import { randomUUID } from "node:crypto";

const inbox = process.env.BRIGHTFLOW_TEST_INBOX;

async function link(request: APIRequestContext, to: string) {
  for (let i = 0; i < 50; i++) {
    const text = await (
      await request.get(`${inbox}/last?to=${encodeURIComponent(to)}`)
    ).text();
    if (text) return text;
    await new Promise((r) => setTimeout(r, 200));
  }
  throw new Error("no email for " + to);
}

async function signUp(
  page: Page,
  name: string,
  email: string,
  password: string,
) {
  await page.getByRole("button", { name: "Create an account" }).click();
  await page.getByLabel("Your name").fill(name);
  await page.getByLabel("Email address").fill(email);
  await page.getByLabel("Password", { exact: true }).fill(password);
  await page.getByRole("checkbox").check();
  await page.getByRole("button", { name: "Create account" }).click();
  await expect(
    page.getByRole("heading", { name: "Check your email" }),
  ).toBeVisible();
}

test("invite a member who signs up from the link and joins the workspace", async ({
  page,
  browser,
  request,
}) => {
  test.skip(!inbox, "Run with the Go browser test (fake SMTP inbox)");
  const owner = `owner-${randomUUID().slice(0, 8)}@example.test`;
  const guest = `guest-${randomUUID().slice(0, 8)}@example.test`;
  const password = randomUUID();
  await page.goto("/");
  await signUp(page, "Olivia", owner, password);
  await page.goto(await link(request, owner));
  await expect(
    page.getByRole("heading", { name: "Olivia's workspace" }),
  ).toBeVisible();

  const nav = page.getByRole("navigation");
  await nav.getByRole("button", { name: "Members" }).click();
  const form = page.locator("form").filter({ hasText: "Invite a member" });
  await form.getByLabel("Email address").fill(guest);
  await form.getByRole("combobox").selectOption("Viewer");
  await page.getByRole("button", { name: "Invite", exact: true }).click();
  const shown = page.getByTestId("invite-link");
  await expect(shown).toContainText("Invitation sent to " + guest);
  const invitation = (await shown.locator("code").textContent())!;
  expect(await link(request, guest)).toBe(invitation);
  await expect(page.getByTestId("invitations")).toContainText(guest);
  await page.screenshot({ path: test.info().outputPath("members.png"), fullPage: true });

  // The guest opens the link signed out, signs up with the invited address and lands in the workspace.
  const context = await browser.newContext();
  const guestPage = await context.newPage();
  await guestPage.goto(invitation);
  await expect(guestPage.getByTestId("invitation")).toContainText(
    "invited you to Olivia's workspace as Viewer",
  );
  await signUp(guestPage, "Gabriel", guest, password);
  await guestPage.goto(await link(request, guest));
  await expect(
    guestPage.getByRole("heading", { name: "Olivia's workspace" }),
  ).toBeVisible();
  await expect(guestPage.getByText("Viewer", { exact: true })).toBeVisible();
  await guestPage.screenshot({
    path: test.info().outputPath("joined.png"),
    fullPage: true,
  });
  await context.close();

  await page.reload();
  await nav.getByRole("button", { name: "Members" }).click();
  await expect(page.getByTestId("members")).toContainText(guest);
  await expect(page.getByText("No open invitations.")).toBeVisible();
});
