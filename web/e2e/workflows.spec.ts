import { expect, test } from "@playwright/test";

test("build, validate, publish and run a workflow visually", async ({
  page,
}) => {
  const password = process.env.BRIGHTFLOW_TEST_ADMIN_PASSWORD;
  test.skip(!password, "Run with the PostgreSQL workflow fixture");
  const policyErrors: string[] = [];
  page.on("console", (message) => {
    if (
      message.type() === "error" &&
      /Content Security Policy/i.test(message.text())
    )
      policyErrors.push(message.text());
  });

  await page.goto("/");
  await page.getByLabel("Email address").fill("admin@example.test");
  await page.getByLabel("Password", { exact: true }).fill(password!);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await page
    .getByRole("navigation")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("radio", { name: "Manual run" }).click();
  await page.getByRole("radio", { name: /^Blank workflow/ }).click();
  await page.getByLabel("Workflow name").fill("Browser routing");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await expect(
    page.getByRole("heading", { name: "Browser routing" }),
  ).toBeVisible();

  const node = (id: string) =>
    page.locator(".react-flow__node", { hasText: new RegExp(`^.*${id}`) });
  await expect(node("start")).toBeVisible();

  // The mouse wheel over the canvas neither zooms nor pans the diagram
  // (a trackpad pinch, sent as Ctrl+wheel, still zooms).
  const viewport = page.locator(".react-flow__viewport");
  const before = await viewport.getAttribute("style");
  await page.locator(".react-flow").hover();
  await page.mouse.wheel(0, 400);
  await page.mouse.wheel(0, -400);
  await page.waitForTimeout(150);
  expect(await viewport.getAttribute("style")).toBe(before);

  // Build: trigger -> condition -> (true) transform1, (false) transform2.
  await node("start").click();
  await page.getByRole("button", { name: "Condition" }).click();
  await expect(page.getByLabel("Step ID")).toHaveValue("condition1");

  // An empty expression is reported by validation with the server's detail.
  await page.getByRole("button", { name: "Validate" }).click();
  await expect(page.getByRole("alert")).toContainText(
    "The workflow is not valid.",
  );
  await expect(page.getByRole("alert")).toContainText("condition1");

  await page.getByLabel(/CEL expression/).fill("input.priority == 'High'");
  await page.getByRole("button", { name: "Transform" }).click();
  await page.getByLabel("Step ID").fill("escalate");
  await page.getByLabel("Step ID").press("Enter");
  await page.getByLabel(/CEL expression/).fill("{'queue': 'oncall'}");

  await node("condition1").click();
  await page.getByRole("button", { name: "Transform" }).click();
  await page.getByLabel("Step ID").fill("backlog");
  await page.getByLabel("Step ID").press("Enter");
  await page.getByLabel(/CEL expression/).fill("{'queue': 'triage'}");
  await expect(page.locator(".react-flow__edge")).toHaveCount(3);

  await node("condition1").click();
  await expect(page.locator(".edgeList")).toContainText("escalate (true)");
  await expect(page.locator(".edgeList")).toContainText("backlog (false)");

  // A step that continues on error gets an error branch; stopping again removes it.
  await node("escalate").click();
  await page.getByLabel("If this step fails").selectOption("continue");
  await expect(node("escalate").locator(".errorHandle")).toHaveCount(1);
  await page.getByLabel("Connect to").selectOption("backlog");
  await page.getByLabel("Branch").selectOption("error");
  await page.getByRole("button", { name: "Add connection" }).click();
  await expect(page.locator(".edgeList")).toContainText("backlog (error)");
  await expect(page.locator(".react-flow__edge")).toHaveCount(4);
  await page.getByLabel("If this step fails").selectOption("stop");
  await expect(page.locator(".react-flow__edge")).toHaveCount(3);
  await expect(node("escalate").locator(".errorHandle")).toHaveCount(0);

  // Rearrange on the canvas; the layout is saved with the draft.
  await page.getByRole("button", { name: "Save draft" }).click();
  await expect(page.getByRole("status")).toHaveText("Draft saved.");
  await expect(page.getByRole("note")).toHaveText(
    "Draft revision 1, based on version 1",
  );
  // More node types make the palette longer; bring the node into view before dragging.
  await node("backlog").scrollIntoViewIfNeeded();
  const box = (await node("backlog").boundingBox())!;
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2 + 90, {
    steps: 8,
  });
  await page.mouse.up();
  await expect(page.getByRole("note")).toHaveText("Unsaved changes");

  await page.getByRole("button", { name: "Save draft" }).click();
  await expect(page.getByRole("status")).toHaveText("Draft saved.");
  await expect(page.getByRole("note")).toHaveText(
    "Draft revision 2, based on version 1",
  );
  await page.getByRole("button", { name: "Validate" }).click();
  await expect(page.getByRole("status")).toHaveText("The workflow is valid.");
  await page.getByRole("button", { name: "Publish" }).click();
  await expect(page.getByRole("status")).toHaveText("Published version 2.");

  // Run version 2 and follow it live.
  await expect(page.getByLabel("Version", { exact: true })).toHaveValue("2");
  await page.getByLabel("Input JSON").fill('{"priority": "High"}');
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.getByTestId("execution-status")).toHaveText("Succeeded");
  const results = page.locator(".nodeResults");
  await expect(results.locator("li.skipped")).toContainText("backlog");
  await expect(
    results.locator("li.succeeded", { hasText: "escalate" }),
  ).toContainText('"queue": "oncall"');
  await expect(node("backlog").locator(".step")).toHaveClass(/skipped/);
  await expect(node("escalate").locator(".step")).toHaveClass(/succeeded/);

  // The published version carries the dragged layout and reopening restores it.
  const layout = await page.evaluate(async () => {
    const list = await (await fetch("/api/v1/workflows")).json();
    const id = list.items.find(
      (w: { name: string }) => w.name === "Browser routing",
    ).id;
    return (await (await fetch(`/api/v1/workflows/${id}/versions/2`)).json())
      .layout.nodes;
  });
  // Placement puts backlog 120 below escalate; the drag adds more.
  expect(layout.backlog.y - layout.escalate.y).toBeGreaterThan(150);
  await page
    .locator(".editorTop")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page.getByRole("button", { name: /Browser routing/ }).click();
  await expect(page.getByRole("note")).toHaveText(
    "Matches published version 2",
  );
  const escalate = (await node("escalate").boundingBox())!;
  const backlog = (await node("backlog").boundingBox())!;
  expect(backlog.y - escalate.y).toBeGreaterThan(escalate.height);
  await expect(
    page.getByRole("button", { name: /Version 2 · Succeeded/ }),
  ).toBeVisible();

  // The workspace execution history lists the run and opens its step results.
  const nav = page.getByRole("navigation");
  await nav.getByRole("button", { name: "Executions" }).click();
  await expect(page.getByRole("heading", { name: "Executions" })).toBeVisible();
  await page.getByLabel("Status").selectOption("succeeded");
  const row = page.locator("tr", { hasText: "Browser routing" }).first();
  await expect(row).toContainText("Manual run");
  await row.getByRole("button", { name: "Browser routing" }).click();
  await expect(page.getByTestId("execution-status")).toHaveText("Succeeded");
  await expect(
    page.locator(".nodeResults li.succeeded", { hasText: "escalate" }),
  ).toBeVisible();
  // Other runs in this database failed; Browser routing has none.
  await page
    .getByRole("combobox", { name: "Workflows" })
    .selectOption({ label: "Browser routing" });
  await page.getByLabel("Status").selectOption("failed");
  await expect(page.getByText("No executions yet.")).toBeVisible();
  await page.getByLabel("Status").selectOption("");
  await expect(page.locator("tbody tr")).not.toHaveCount(0);
  await expect(page.locator("tbody")).not.toContainText("Incident routing");

  // System health shows the running worker and the database.
  await nav.getByRole("button", { name: "System health" }).click();
  await expect(page.getByTestId("check-database")).toContainText("Healthy");
  await expect(page.getByTestId("check-queue")).toContainText(
    /Workers online\s*Yes/,
  );
  // Workspace usage counts this month's executions; the test server sets no limits.
  await expect(page.getByTestId("workspace-usage")).toContainText(
    /Executions this month\s*[1-9]\d* \(no limit\)/,
  );
  await nav.getByRole("button", { name: "Workflows" }).click();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("radio", { name: "Manual run" }).click();
  await page.getByRole("radio", { name: /^Run an agent task/ }).click();
  await page.getByLabel("Agent name").fill("build-host");
  await page.getByLabel("Task name").fill("check");
  await page.getByLabel("Workflow name").fill("Agent task flow");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await expect(
    page.getByRole("heading", { name: "Agent task flow" }),
  ).toBeVisible();
  await expect(page.locator(".react-flow__edge")).toHaveCount(1);
  await node("runTask").click();
  await expect(page.getByLabel("Agent name")).toHaveValue("build-host");
  await expect(page.getByLabel("Task name")).toHaveValue("check");
  await page
    .locator(".editorTop")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("radio", { name: "Schedule", exact: true }).click();
  await page.getByRole("radio", { name: /^Run an agent task/ }).click();
  await page.getByLabel("Agent name").fill("build-host");
  await page.getByLabel("Task name").fill("check");
  await page.getByLabel("Workflow name").fill("Scheduled agent task");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await expect(
    page.getByRole("heading", { name: "Scheduled agent task" }),
  ).toBeVisible();
  await expect(page.locator(".react-flow__edge")).toHaveCount(1);
  await node("schedule").click();
  await expect(page.getByLabel("Trigger type")).toHaveValue("core.schedule");
  await expect(
    node("schedule").locator(".react-flow__handle.target"),
  ).toHaveCount(0);
  await page.getByRole("button", { name: "Validate" }).click();
  await expect(page.getByRole("status")).toHaveText("The workflow is valid.");

  // A workflow can start from a webhook (ADR 0026).
  await page
    .locator(".editorTop")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.getByRole("radio", { name: "Webhook", exact: true }).click();
  await page.getByRole("radio", { name: /^Blank workflow/ }).click();
  await page.getByLabel("Workflow name").fill("Inbound webhook");
  await page.getByRole("button", { name: "Create workflow" }).click();
  await expect(
    page.getByRole("heading", { name: "Inbound webhook" }),
  ).toBeVisible();
  await node("webhook").click();
  await expect(page.getByLabel("Trigger type")).toHaveValue("core.webhook");
  await expect(
    node("webhook").locator(".react-flow__handle.target"),
  ).toHaveCount(0);
  await page.getByRole("button", { name: "Validate" }).click();
  await expect(page.getByRole("status")).toHaveText("The workflow is valid.");

  // Test inputs: no event yet, then the trigger's example and its fields.
  await page.getByRole("button", { name: "Load latest event" }).click();
  await expect(
    page.getByText("No event has started this workflow yet."),
  ).toBeVisible();
  await page.getByRole("button", { name: "Load example" }).click();
  await expect(page.getByText(/Loaded an example event/)).toBeVisible();
  await expect(page.getByLabel("Input JSON")).toHaveValue(
    /"webhook\.received"/,
  );
  await page.getByText(/fields you can use in expressions/).click();
  await expect(page.getByText("input.payload.body.build.branch")).toBeVisible();
  await page.getByRole("button", { name: "Run", exact: true }).click();
  await expect(page.locator("section[aria-live=polite]")).toContainText(
    "Succeeded",
  );

  // Import a workflow file in the list, then export it from the editor.
  await page
    .locator(".editorTop")
    .getByRole("button", { name: "Workflows" })
    .click();
  const imported = {
    format: "brightflow.workflows",
    version: 1,
    workflows: [
      {
        name: "Imported nightly",
        definition: {
          schemaVersion: 1,
          nodes: [
            {
              id: "nightly",
              type: "core.schedule",
              config: { cron: "0 7 * * *", timeZone: "Asia/Seoul" },
            },
            {
              id: "shape",
              type: "core.transform",
              config: { expression: "{'ok': true}" },
            },
          ],
          edges: [{ from: "nightly", to: "shape" }],
        },
        layout: { nodes: { nightly: { x: 0, y: 0 }, shape: { x: 260, y: 0 } } },
      },
    ],
  };
  await page.getByTestId("import-file").setInputFiles({
    name: "flows.json",
    mimeType: "application/json",
    buffer: Buffer.from(JSON.stringify(imported)),
  });
  // The search box has a status of its own.
  await expect(
    page.getByRole("status").filter({ hasText: "Imported" }),
  ).toContainText("Imported 1 of 1 workflows.");
  await page.getByRole("button", { name: /Imported nightly/ }).click();
  await expect(
    page.getByRole("heading", { name: "Imported nightly" }),
  ).toBeVisible();
  await expect(page.locator(".react-flow__edge")).toHaveCount(1);
  const downloading = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export" }).click();
  const file = await downloading;
  expect(file.suggestedFilename()).toBe("Imported-nightly.brightflow.json");
  const exported = JSON.parse(
    await (
      await import("node:fs/promises")
    ).readFile(await file.path(), "utf8"),
  );
  expect(exported.workflows[0].name).toBe("Imported nightly");
  expect(exported.workflows[0].definition).toEqual(
    imported.workflows[0].definition,
  );
  expect(exported.workflows[0].layout.nodes.shape).toEqual({ x: 260, y: 0 });

  // The dashboard opens the run logs of a workflow that ran.
  await page
    .locator(".editorTop")
    .getByRole("button", { name: "Workflows" })
    .click();
  await page
    .getByRole("button", {
      name: "View run logs",
      description: "Inbound webhook",
    })
    .click();
  const panel = page.getByRole("dialog", { name: "Inbound webhook" });
  await expect(panel.getByRole("list", { name: "Recent runs" })).toBeVisible();
  await expect(panel.locator(".nodeResults li").first()).toBeVisible();
  await expect(panel).toContainText("Succeeded");
  await page.keyboard.press("Escape");
  await expect(panel).toBeHidden();
  expect(policyErrors).toEqual([]);
});
