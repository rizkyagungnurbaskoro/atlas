import { expect, test, type Page } from "@playwright/test";
import { E2E } from "./env";

async function login(page: Page) {
  await page.goto("/login");
  await page.getByLabel("Password").fill(E2E.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
}

test.beforeEach(async ({ request }) => {
  await request.get(`http://127.0.0.1:${E2E.controllerPort}/__mode?down=0&reset=1`);
});

async function fillDeploy(page: Page, name: string, image: string) {
  await page.goto("/deploy");
  await page.getByLabel("Name").fill(name);
  await page.getByLabel("Image").fill(image);
  await page.getByLabel("Host port").fill("8181");
}

test("deploy streams live progress to success", async ({ page }) => {
  await login(page);
  await fillDeploy(page, "shop", "nginx:1.30-alpine");
  await page.getByRole("button", { name: "Add variable" }).click();
  await page.getByLabel("Variable 1 name").fill("SECRET_KEY");
  await page.getByLabel("Variable 1 value").fill("s3cr3t-value");
  await expect(page.getByLabel("Variable 1 value")).toHaveAttribute("type", "password");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();

  await expect(page.getByTestId("stream-success")).toContainText("Application deployed successfully");
  await expect(page.getByTestId("stream-events")).toContainText("Proxy routes synchronized");
  // The secret is cleared from the form once sent.
  await expect(page.getByLabel("Variable 1 value")).toHaveValue("");

  await page.getByRole("link", { name: "Open shop" }).click();
  await expect(page.getByTestId("app-state")).toHaveText("running");
});

test("deploy client-side validation", async ({ page }) => {
  await login(page);
  await page.goto("/deploy");
  await page.getByLabel("Name").fill("Bad Name");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  // Shown at the field and in the focused summary; nothing is sent.
  await expect(page.locator("#name-error")).toContainText("1-40 lowercase letters");
  await expect(page.getByTestId("error-summary")).toBeFocused();
  await expect(page.getByTestId("error-summary")).toContainText("Name: 1-40 lowercase letters");
  await expect(page.getByTestId("stream-progress")).toHaveCount(0);
});

test("deploy errors: rejected request, stream error, and unknown outcome", async ({ page }) => {
  await login(page);
  await fillDeploy(page, "hello", "nginx:1.30-alpine");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect(page.getByTestId("stream-error")).toContainText("Application operation in progress");

  await fillDeploy(page, "ghost", "missing:latest");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect(page.getByTestId("stream-error")).toContainText("Docker image not found in registry");

  await fillDeploy(page, "lost", "dropped:latest");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect(page.getByTestId("stream-unknown")).toBeVisible();
});

test("logs render as sanitized text", async ({ page }) => {
  const dialogs: string[] = [];
  page.on("dialog", (d) => {
    dialogs.push(d.message());
    void d.dismiss();
  });
  await login(page);
  await page.goto("/apps/hello");
  const logs = page.getByTestId("logs");
  await expect(logs).toContainText("listening on :80");
  await expect(logs).toContainText("<script>alert(1)</script>");
  expect(await logs.textContent()).not.toContain("\u001b");
  expect(dialogs).toEqual([]);
});

test("stop needs the typed name; restart reports readiness; delete a stopped app", async ({ page }) => {
  await login(page);
  await page.goto("/apps/hello");
  const actions = page.getByTestId("app-actions");

  // Restart: inline confirmation (a second click).
  await actions.getByRole("button", { name: "Restart", exact: true }).click();
  await page.getByTestId("confirm-inline").getByRole("button", { name: "Restart hello" }).click();
  await expect(page.getByTestId("action-result")).toContainText("Restarted hello");
  await expect(page.getByTestId("action-result")).toContainText("not ready: http_status");

  // Stop: typed name in a modal dialog.
  await actions.getByRole("button", { name: "Stop", exact: true }).click();
  const confirm = page.getByRole("dialog", { name: "Stop hello?" });
  const go = confirm.getByRole("button", { name: "Stop hello" });
  await expect(go).toBeDisabled();
  await confirm.getByLabel("Type hello to confirm").fill("hell");
  await expect(go).toBeDisabled();
  await confirm.getByLabel("Type hello to confirm").fill("hello");
  await go.click();
  await expect(page.getByRole("status").filter({ hasText: "Stopped hello" })).toBeVisible();
  await expect(page.getByTestId("app-state")).toHaveText("stopped");

  await actions.getByRole("button", { name: "Delete", exact: true }).click();
  const del = page.getByRole("dialog", { name: "Delete hello?" });
  await expect(del).toContainText("volumes are kept");
  await del.getByLabel("Type hello to confirm").fill("hello");
  await del.getByRole("button", { name: "Delete hello" }).click();
  await expect(page).toHaveURL(/\/apps\?deleted=hello$/);
  await expect(page.getByRole("status").filter({ hasText: "Deleted hello. Volumes were kept." })).toBeVisible();
  await expect(page.getByTestId("apps-table").getByRole("link", { name: "hello", exact: true })).toHaveCount(0);
});

test("a previous version offers no Start and warns that delete removes the rollback target", async ({ page }) => {
  await login(page);
  await page.goto("/apps/hello_previous");
  await expect(page.getByTestId("previous-banner")).toContainText("Previous version of hello, kept by an incomplete redeploy.");
  const actions = page.getByTestId("app-actions");
  await expect(actions.getByRole("button", { name: "Start" })).toHaveCount(0);
  await actions.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(page.getByRole("dialog", { name: "Delete hello_previous?" })).toContainText(
    "Delete the previous version of hello. You can no longer roll back to it. Volumes are kept.",
  );
  await page.keyboard.press("Escape");
  await expect(actions.getByRole("button", { name: "Delete", exact: true })).toBeFocused();

  // A stopped app that is not a previous version still offers Start.
  await page.goto("/apps/worker");
  await expect(page.getByTestId("app-actions").getByRole("button", { name: "Start" })).toBeVisible();
});

test("a lifecycle action with no answer reports an unknown outcome and refreshes", async ({ page }) => {
  await login(page);
  await page.goto("/apps/hello");
  await page.route("**/api/apps/hello/restart", (route) => route.abort("connectionreset"));
  await page.route("**/api/apps/hello/stop", (route) => route.fulfill({ status: 504, contentType: "application/json", body: JSON.stringify({ error: "controller timed out" }) }));
  const actions = page.getByTestId("app-actions");

  await actions.getByRole("button", { name: "Restart", exact: true }).click();
  await page.getByRole("button", { name: "Restart hello" }).click();
  const result = page.getByTestId("action-result");
  await expect(result).toHaveAttribute("data-outcome", "unknown");
  await expect(result).toContainText("The result of Restart is unknown. Current state:");
  await expect(result.locator('[data-status]').last()).toHaveText("running");
  await expect(result).not.toContainText(/failed|unreachable/i);

  await actions.getByRole("button", { name: "Stop", exact: true }).click();
  await page.getByLabel("Type hello to confirm").fill("hello");
  await page.keyboard.press("Enter");
  await expect(result).toContainText("The result of Stop is unknown.");
  await expect(result).not.toContainText(/failed/i);
});

test("state-changing API calls without the CSRF token are refused", async ({ page }) => {
  await login(page);
  const statuses = await page.evaluate(async () => {
    const stop = await fetch("/api/apps/hello/stop", { method: "POST" });
    const del = await fetch("/api/apps/worker", { method: "DELETE" });
    const deploy = await fetch("/api/deploy/stream", { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}" });
    return [stop.status, del.status, deploy.status];
  });
  expect(statuses).toEqual([403, 403, 403]);
});

const lastStream = async (page: Page) =>
  (await (await page.request.get(`http://127.0.0.1:${E2E.controllerPort}/__last-stream`)).json()) as {
    name: string;
    completed: boolean;
    closedEarly: boolean;
  };

test("progress arrives incrementally, and in-app navigation does not cancel the deploy", async ({ page }) => {
  await login(page);
  await fillDeploy(page, "slowapp", "slow:latest");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  // The first event is visible while the stream is still running.
  await expect(page.getByTestId("stream-events")).toContainText("Deployment accepted");
  await expect(page.getByTestId("stream-success")).toHaveCount(0);

  await page.getByRole("link", { name: "Applications" }).first().click();
  await expect(page).toHaveURL(/\/apps$/);
  await expect.poll(async () => (await lastStream(page)).completed, { timeout: 10_000 }).toBe(true);
  expect((await lastStream(page)).closedEarly).toBe(false);
  await page.reload();
  await expect(page.getByTestId("apps-table").getByRole("link", { name: "slowapp", exact: true })).toBeVisible();
});

test("closing the tab mid-stream closes the upstream request (the controller cancels)", async ({ context }) => {
  const page = await context.newPage();
  await login(page);
  await fillDeploy(page, "closeme", "slow:latest");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect(page.getByTestId("stream-events")).toContainText("Deployment accepted");
  const probe = await context.newPage();
  await page.close({ runBeforeUnload: false });
  await expect.poll(async () => (await lastStream(probe)).closedEarly, { timeout: 10_000 }).toBe(true);
  expect((await lastStream(probe)).name).toBe("closeme");
});

test("the close-tab warning survives an in-app navigation while a deploy runs", async ({ page }) => {
  await login(page);
  await fillDeploy(page, "guarded", "slow:latest");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect(page.getByTestId("stream-events")).toContainText("Deployment accepted");
  await page.getByRole("link", { name: "Applications" }).first().click();
  await expect(page).toHaveURL(/\/apps$/);
  const dialog = page.waitForEvent("dialog");
  await page.close({ runBeforeUnload: true });
  const d = await dialog;
  expect(d.type()).toBe("beforeunload");
  await d.accept();
});

test("an expired session during deploy goes to sign-in without a stuck run or prompt", async ({ page, context }) => {
  const dialogs: string[] = [];
  page.on("dialog", (d) => {
    dialogs.push(d.type());
    void d.dismiss();
  });
  await login(page);
  await fillDeploy(page, "expired", "nginx:1.30-alpine");
  await context.clearCookies();
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect(page).toHaveURL(/\/login\?/);
  expect(page.url()).toContain("next=%2Fdeploy");
  expect(dialogs).toEqual([]);
});
