import { expect, test } from "@playwright/test";

// Runs from TestAIAgents with a mock Anthropic API behind the server.
test("add an AI agent, test it, read its answers and use it in a workflow step", async ({ page }) => {
  const email = process.env.BRIGHTFLOW_TEST_AI_EMAIL;
  const password = process.env.BRIGHTFLOW_TEST_AI_PASSWORD;
  const key = process.env.BRIGHTFLOW_TEST_AI_KEY;
  test.skip(!email || !password || !key, "Run with the AI agent fixture");

  await page.goto("/");
  await page.getByLabel("Email address").fill(email!);
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page.getByRole("navigation").getByRole("button", { name: "Agents" }).click();

  // AI agents are the first tab.
  await expect(page.getByRole("tab", { name: "AI agents" })).toHaveAttribute("aria-selected", "true");
  await page.getByRole("button", { name: "Add AI agent" }).click();
  await page.getByLabel("Name").fill("Browser AI");
  await expect(page.getByLabel("Model")).toHaveValue("claude-opus-5-5");
  await page.getByLabel("API key").fill(key!);
  await page.getByRole("button", { name: "Load models" }).click();
  await expect(page.getByText("2 models available to this key.")).toBeVisible();
  await page.getByLabel("Model").fill("claude-sonnet-5-5");
  await page.getByLabel("System prompt").fill("Answer briefly");
  await page.getByRole("button", { name: "Save" }).click();
  const card = page.locator(".aiList > li", { hasText: "Browser AI" });
  await expect(card).toBeVisible();
  await expect(card.locator("code").first()).toHaveText("claude-sonnet-5-5");
  // The key is never shown again.
  await expect(page.getByText(key!)).toHaveCount(0);

  await card.getByRole("button", { name: "Test" }).click();
  await card.getByLabel("Test prompt").fill("hello from the browser");
  await card.getByRole("button", { name: "Send" }).click();
  const result = card.getByRole("status");
  await expect(result).toContainText("hello from the browser");
  await expect(result).toContainText("12 in · 5 out tokens");
  await expect(card.locator(".aiHead").getByText("Working")).toBeVisible();

  await card.getByRole("button", { name: "Usage & answers" }).click();
  await card.locator(".aiCallRow").first().click();
  await expect(card.locator(".aiCallDetail pre").first()).toHaveText("hello from the browser");

  // Machine agents need the Premium plan in this fixture.
  await page.getByRole("tab", { name: /Machine agents/ }).click();
  await expect(page.getByText("Machine agents are a Premium feature")).toBeVisible();

  // A workflow step chooses the agent and takes a prompt with {{ }} expressions.
  await page.getByRole("navigation").getByRole("button", { name: "Workflows" }).click();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("radio", { name: "Manual run" }).click();
  await page.getByRole("radio", { name: /^Blank workflow/ }).click();
  await page.getByLabel("Workflow name").fill("AI step");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await expect(page.getByRole("heading", { name: "AI step" })).toBeVisible();
  await page.locator(".react-flow__node", { hasText: "start" }).click();
  await page.getByRole("button", { name: "Ask AI agent" }).click();
  await page.getByLabel("AI agent").selectOption({ label: "Browser AI (claude-sonnet-5-5)" });
  await page.getByRole("textbox", { name: "Prompt", exact: true }).fill("Summarize {{ input.key }}");
  await page.getByRole("button", { name: "Validate" }).click();
  await expect(page.getByRole("status")).toHaveText("The workflow is valid.");
});
