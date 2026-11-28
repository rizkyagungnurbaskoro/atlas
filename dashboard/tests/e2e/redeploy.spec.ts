import { expect, test, type Page } from "@playwright/test";
import { controller, expectNoViolations, login } from "./helpers";

// D3: redeploy, automatic and manual rollback (docs/design/design-system.md,
// "D3 patterns"). The fake controller picks the redeploy scenario from
// the image name and seeds hello + hello_previous (an incomplete redeploy).

test.beforeEach(async ({ request }) => {
  await request.get(controller("/__mode?down=0&reset=1"));
});

async function openRedeploy(page: Page, name = "worker") {
  await page.goto(`/apps/${name}/redeploy`);
  await expect(page.getByTestId("redeploy-form")).toBeVisible();
}

async function fillRedeploy(page: Page, image: string) {
  await page.getByLabel("Image").fill(image);
  await page.getByLabel("Host port").fill("8282");
  await page.getByLabel("Container port").fill("80");
  await page.getByLabel("Memory (MiB)").fill("256");
  await page.getByLabel("CPUs").fill("0.5");
}

async function redeploy(page: Page, image: string, name = "worker") {
  await openRedeploy(page, name);
  await fillRedeploy(page, image);
  await page.getByRole("button", { name: `Redeploy ${name}`, exact: true }).click();
}

const lastStream = async (page: Page) =>
  (await (await page.request.get(controller("/__last-stream"))).json()) as { name: string; completed: boolean; closedEarly: boolean };

test("app detail offers Redeploy (not for a previous version); the form fixes the name and prefills the image", async ({ page }) => {
  await login(page);
  await page.goto("/apps/hello_previous");
  await expect(page.getByTestId("app-actions")).toBeVisible();
  await expect(page.getByTestId("redeploy-link")).toHaveCount(0);

  await page.goto("/apps/worker");
  await page.getByTestId("redeploy-link").click();
  await expect(page).toHaveURL(/\/apps\/worker\/redeploy$/);
  await expect(page).toHaveTitle(/^Redeploy worker · Atlas$/);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Redeploy worker");
  const name = page.getByLabel("Name", { exact: true });
  await expect(name).toHaveValue("worker");
  await expect(name).toHaveAttribute("readonly", "");
  await expect(page.getByLabel("Image")).toHaveValue("busybox:1.37");
  await expect(page.getByTestId("redeploy-note")).toContainText("Atlas does not store ports, limits, volumes, environment values or the readiness check. Enter them again; the image is prefilled.");

  // Ports and limits are not prefilled: an empty submit lists them.
  await page.getByRole("button", { name: "Redeploy worker", exact: true }).click();
  const summary = page.getByTestId("error-summary");
  await expect(summary).toBeFocused();
  await expect(summary).toContainText("to redeploy");
  await expect(summary).toContainText("Host port");

  // A previous version has no redeploy page.
  await page.goto("/apps/hello_previous/redeploy");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Not found");
  await expect(page.getByTestId("redeploy-form")).toHaveCount(0);
});

test("success: Redeployed worker with readiness and proxy; env values are never kept", async ({ page }) => {
  await login(page);
  await openRedeploy(page);
  await fillRedeploy(page, "nginx:1.31-alpine");
  await page.getByRole("button", { name: "Add variable" }).click();
  await page.getByLabel("Variable 1 name").fill("TOKEN");
  await page.getByLabel("Variable 1 value").fill("s3cr3t-value");
  await page.getByRole("button", { name: "Redeploy worker", exact: true }).click();

  const outcome = page.getByTestId("redeploy-outcome");
  await expect(outcome).toHaveAttribute("data-outcome", "success");
  await expect(outcome).toBeFocused();
  await expect(outcome).toContainText("Redeployed worker");
  await expect(page.getByTestId("outcome-readiness")).toHaveAttribute("data-status", "success");
  await expect(page.getByTestId("outcome-proxy")).toHaveText("routes synced");
  await expect(page.getByTestId("previous-kept")).toHaveCount(0);
  await expect(page.getByTestId("stream-live")).toContainText("Redeployed worker");
  await expect(page.getByTestId("stream-events").locator('[data-stage="redeploy"]')).toHaveAttribute("data-state", "done");
  await expect(page.getByTestId("stream-events").locator('[data-stage="rollback"]')).toHaveCount(0);

  await expect(page.getByLabel("Variable 1 value")).toHaveValue("");
  expect(await page.content()).not.toContain("s3cr3t-value");
  expect(page.url()).not.toContain("s3cr3t");
  const stored = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }));
  expect(stored).not.toContain("s3cr3t");

  // A resubmit without retyping the value is refused, never sent as "".
  const bodies: string[] = [];
  page.on("request", (r) => {
    if (r.url().endsWith("/api/redeploy/stream")) bodies.push(r.postData() ?? "");
  });
  await page.getByRole("button", { name: "Redeploy worker", exact: true }).click();
  await expect(page.getByText("Enter the value again or remove the variable", { exact: true })).toBeVisible();
  expect(bodies).toEqual([]);

  await outcome.getByRole("link", { name: "Open worker" }).click();
  await expect(page.getByTestId("app-detail")).toContainText("nginx:1.31-alpine");
});

test("success with the previous version kept links to it", async ({ page }) => {
  await login(page);
  await redeploy(page, "kept:latest");
  const outcome = page.getByTestId("redeploy-outcome");
  await expect(outcome).toHaveAttribute("data-outcome", "success");
  const kept = page.getByTestId("previous-kept");
  await expect(kept.locator('[data-status="warning"]')).toHaveText("previous version kept");
  await kept.getByRole("link", { name: "Open worker_previous" }).click();
  await expect(page).toHaveURL(/\/apps\/worker_previous$/);
  await expect(page.getByTestId("previous-banner")).toBeVisible();
});

test("an error before the current version was touched: nothing changed", async ({ page }) => {
  await login(page);
  await redeploy(page, "missing:latest");
  const outcome = page.getByTestId("redeploy-outcome");
  await expect(outcome).toHaveAttribute("data-outcome", "nothing-changed");
  await expect(outcome).toBeFocused();
  await expect(outcome.getByRole("alert")).toContainText("Redeploy failed; nothing changed.");
  await expect(outcome).toContainText("Docker image not found in registry");
});

test("a refusal before the stream (previous version exists) changed nothing and takes focus", async ({ page }) => {
  await login(page);
  await redeploy(page, "nginx:1.31-alpine", "hello");
  const outcome = page.getByTestId("redeploy-outcome");
  await expect(outcome).toHaveAttribute("data-outcome", "nothing-changed");
  await expect(outcome).toBeFocused();
  await expect(outcome).toContainText("Application has a previous version from an incomplete redeploy; roll it back or delete it first");
  await expect(outcome).toContainText("Open hello to roll back or delete the previous version first.");
  await expect(page.getByTestId("stream-events")).toHaveCount(0);
});

test("503 before the stream: the controller is shutting down", async ({ page }) => {
  await login(page);
  await redeploy(page, "shutdown:latest");
  const outcome = page.getByTestId("redeploy-outcome");
  await expect(outcome).toHaveAttribute("data-outcome", "shutting-down");
  await expect(outcome).toBeFocused();
  const error = outcome.getByTestId("controller-error");
  await expect(error).toHaveAttribute("role", "alert");
  await expect(error).toContainText("Controller is shutting down; retry after it restarts");
  await expect(error).toContainText("Nothing changed.");
});

test("rollback restored: a warning with readiness, the rollback stage done", async ({ page }) => {
  await login(page);
  await redeploy(page, "unready:latest");
  const outcome = page.getByTestId("redeploy-outcome");
  await expect(outcome).toHaveAttribute("data-outcome", "restored");
  await expect(outcome).toBeFocused();
  await expect(outcome).toContainText("Redeploy failed; the previous version was restored");
  await expect(outcome).not.toHaveAttribute("role", "alert");
  await expect(page.getByTestId("outcome-readiness")).toHaveText("ready");
  await expect(page.getByTestId("outcome-proxy")).toHaveText("routes unchanged");
  await expect(page.getByTestId("stream-events").locator('[data-stage="rollback"]')).toHaveAttribute("data-state", "done");
  await expect(page.getByTestId("stream-live")).toContainText("previous version of worker was restored");
});

test("rollback failed: the outcome takes focus and offers Roll back in place", async ({ page }) => {
  await login(page);
  await redeploy(page, "broken:latest");
  const outcome = page.getByTestId("redeploy-outcome");
  await expect(outcome).toHaveAttribute("data-outcome", "rollback-failed");
  await expect(outcome).toBeFocused();
  await expect(outcome.getByRole("alert")).toContainText("The previous version was not restored");
  await expect(outcome).toContainText("run: atlas apps rollback worker --yes");
  await expect(page.getByTestId("stream-events").locator('[data-stage="rollback"]')).toHaveAttribute("data-state", "failed");

  const trigger = outcome.getByRole("button", { name: "Roll back worker" });
  await expect(trigger).toBeVisible();
  await trigger.click();
  const dialog = page.getByRole("dialog", { name: "Roll back worker?" });
  await dialog.getByLabel("Type worker to confirm").fill("worker");
  await dialog.getByRole("button", { name: "Roll back worker" }).click();
  const result = page.getByTestId("rollback-result");
  await expect(result).toHaveAttribute("data-outcome", "rolled_back");
  await expect(result.getByRole("status")).toContainText("Rolled back worker");
  await expect(result.getByTestId("rollback-readiness")).toHaveText("not ready · no response");
  await expect(result.getByTestId("rollback-proxy")).toHaveText("routes synced");
  await expect(outcome.getByRole("button", { name: "Roll back worker" })).toHaveCount(0);
});

test("cancel needs the typed name; Esc keeps the redeploy running; confirming cancels it", async ({ page }) => {
  await login(page);
  await redeploy(page, "slow:latest");
  await expect(page.getByTestId("stream-events")).toContainText("Redeploying application: worker");

  const cancel = page.getByRole("button", { name: "Cancel redeploy" });
  await cancel.click();
  const dialog = page.getByRole("dialog", { name: "Cancel the redeploy of worker?" });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText("Atlas rolls back to it");
  await expect(dialog.getByRole("button", { name: "Cancel the redeploy of worker" })).toBeDisabled();
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();
  await expect(cancel).toBeFocused();
  expect((await lastStream(page)).closedEarly).toBe(false);

  await cancel.click();
  await dialog.getByLabel("Type worker to confirm").fill("worker");
  await page.keyboard.press("Enter");
  await expect.poll(async () => (await lastStream(page)).closedEarly, { timeout: 10_000 }).toBe(true);
  const outcome = page.getByTestId("redeploy-outcome");
  await expect(outcome).toHaveAttribute("data-outcome", "unknown");
  await expect(outcome).toContainText("You canceled the redeploy.");
  await expect(outcome).not.toContainText(/failed/i);
});

test("in-app navigation does not cancel a running redeploy", async ({ page }) => {
  await login(page);
  await redeploy(page, "slow:latest");
  await expect(page.getByTestId("stream-events")).toContainText("Redeploying application: worker");
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Applications" }).click();
  await expect(page).toHaveURL(/\/apps$/);
  await expect.poll(async () => (await lastStream(page)).completed, { timeout: 15_000 }).toBe(true);
  expect((await lastStream(page)).closedEarly).toBe(false);
});

test.describe("manual rollback", () => {
  test("keyboard flow identical to Stop; result with readiness and proxy; focus on the result", async ({ page }) => {
    await login(page);
    await page.goto("/apps/hello");
    let calls = 0;
    page.on("request", (r) => {
      if (r.method() === "POST" && r.url().endsWith("/api/apps/hello/rollback")) calls++;
    });
    const banner = page.getByTestId("rollback-banner");
    await expect(banner).toContainText("Incomplete redeploy.");
    const trigger = banner.getByRole("button", { name: "Roll back hello" });
    await trigger.focus();
    await page.keyboard.press("Enter");
    const dialog = page.getByRole("dialog", { name: "Roll back hello?" });
    await expect(dialog).toBeVisible();
    const input = dialog.getByLabel("Type hello to confirm");
    await expect(input).toBeFocused();
    await expect(input).toHaveAccessibleDescription(
      "Removes the current hello container if it is a newer Atlas version, then restores the previous version. Volumes are kept.",
    );
    await expect(dialog.getByRole("button", { name: "Roll back hello" })).toBeDisabled();
    await page.keyboard.type("hell");
    await page.keyboard.press("Enter");
    await expect(dialog).toBeVisible();

    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(trigger).toBeFocused();
    expect(calls).toBe(0);

    await page.keyboard.press("Enter");
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect(trigger).toBeFocused();
    expect(calls).toBe(0);

    await page.keyboard.press("Enter");
    await page.keyboard.type("hello");
    await page.keyboard.press("Enter");
    const status = page.getByRole("status").filter({ hasText: "Rolled back hello" });
    await expect(status).toBeVisible();
    expect(calls).toBe(1);
    await expect(page.getByTestId("rollback-readiness")).toHaveAttribute("data-status", "warning");
    await expect(page.getByTestId("rollback-proxy")).toHaveText("routes synced");
    // The refresh removes the banner (no previous version any more); the
    // result stays and holds focus.
    await expect(banner).toHaveCount(0);
    await expect(page.getByTestId("rollback-result")).toBeFocused();
    await expect(page.getByTestId("app-detail")).toContainText("nginx:1.29-alpine");
  });

  test("from the previous version's page and from the applications list", async ({ page }) => {
    await login(page);
    await page.goto("/apps/hello_previous");
    const banner = page.getByTestId("previous-banner");
    await banner.getByRole("button", { name: "Roll back hello" }).click();
    await page.getByLabel("Type hello to confirm").fill("hello");
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("rollback-result")).toContainText("Rolled back hello");
    await expect(banner).toHaveCount(0);

    await page.request.get(controller("/__mode?reset=1"));
    await page.goto("/apps");
    const notice = page.getByTestId("rollback-notices").getByTestId("rollback-banner");
    await expect(notice).toContainText("Incomplete redeploy of hello.");
    await notice.getByRole("button", { name: "Roll back hello" }).click();
    await page.getByLabel("Type hello to confirm").fill("hello");
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("rollback-result")).toContainText("Rolled back hello");
    await expect(page.getByTestId("apps-table").getByRole("link", { name: "hello_previous" })).toHaveCount(0);
    await expect(page.getByTestId("rollback-result")).toContainText("Rolled back hello");
  });

  test("404 is Nothing to roll back; 409 shows the message verbatim with the Docker CLI hint", async ({ page }) => {
    await login(page);
    await page.request.get(controller("/__mode?rollback=missing"));
    await page.goto("/apps/hello");
    const banner = page.getByTestId("rollback-banner");
    await banner.getByRole("button", { name: "Roll back hello" }).click();
    await page.getByLabel("Type hello to confirm").fill("hello");
    await page.keyboard.press("Enter");
    const result = page.getByTestId("rollback-result");
    await expect(result).toHaveAttribute("data-outcome", "nothing");
    await expect(result.getByRole("status")).toContainText("Nothing to roll back");
    await expect(result.locator('[role="alert"]')).toHaveCount(0);

    await page.request.get(controller("/__mode?rollback=conflict"));
    await banner.getByRole("button", { name: "Roll back hello" }).click();
    await page.getByLabel("Type hello to confirm").fill("hello");
    await page.keyboard.press("Enter");
    await expect(result).toHaveAttribute("data-outcome", "manual");
    const error = result.getByTestId("rollback-error");
    await expect(error).toHaveAttribute("role", "alert");
    await expect(error).toContainText("Both versions exist and the previous one is running; nothing changed; resolve it manually");
    await expect(error).toContainText("Resolve it on the host with the Docker CLI; Atlas changed nothing.");
  });
});

test.describe("lifecycle results", () => {
  test("every result shows the proxy sync; start and restart also readiness", async ({ page }) => {
    await login(page);
    await page.goto("/apps/worker");
    await page.getByTestId("app-actions").getByRole("button", { name: "Start", exact: true }).click();
    const result = page.getByTestId("action-result");
    await expect(result).toContainText("Started worker");
    await expect(result.getByTestId("result-readiness")).toHaveText("not ready · HTTP error");
    await expect(result.getByTestId("result-proxy")).toHaveText("routes synced");

    await page.getByTestId("app-actions").getByRole("button", { name: "Stop", exact: true }).click();
    await page.getByLabel("Type worker to confirm").fill("worker");
    await page.keyboard.press("Enter");
    await expect(result).toContainText("Stopped worker");
    await expect(result.getByTestId("result-proxy")).toHaveText("routes synced");
  });
});

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`axe, ${colorScheme}`, () => {
    test.beforeEach(async ({ page }) => {
      await page.emulateMedia({ colorScheme });
    });

    test("redeploy page, outcomes and rollback dialog", async ({ page }) => {
      await login(page);
      await openRedeploy(page);
      await expectNoViolations(page, "redeploy (empty)");

      await fillRedeploy(page, "unready:latest");
      await page.getByRole("button", { name: "Redeploy worker", exact: true }).click();
      await expect(page.getByTestId("redeploy-outcome")).toHaveAttribute("data-outcome", "restored");
      await expectNoViolations(page, "redeploy (rollback restored)");

      await page.request.get(controller("/__mode?reset=1"));
      await redeploy(page, "broken:latest");
      await expect(page.getByTestId("redeploy-outcome")).toHaveAttribute("data-outcome", "rollback-failed");
      await expectNoViolations(page, "redeploy (rollback failed)");
      await page.getByTestId("redeploy-outcome").getByRole("button", { name: "Roll back worker" }).click();
      await expect(page.getByRole("dialog", { name: "Roll back worker?" })).toBeVisible();
      await expectNoViolations(page, "rollback dialog");
      await page.keyboard.press("Escape");

      await page.request.get(controller("/__mode?reset=1"));
      await page.goto("/apps/hello");
      await expect(page.getByTestId("rollback-banner")).toBeVisible();
      await expectNoViolations(page, "app detail with rollback banner");
      await page.goto("/apps");
      await expect(page.getByTestId("rollback-notices")).toBeVisible();
      await expectNoViolations(page, "apps with rollback notice");
    });
  });
}
