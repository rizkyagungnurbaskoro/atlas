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
  await expect(page.getByTestId("app-detail")).toContainText("running");
});

test("deploy client-side validation", async ({ page }) => {
  await login(page);
  await page.goto("/deploy");
  await page.getByLabel("Name").fill("Bad Name");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect(page.getByText("1-40 lowercase letters")).toBeVisible();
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

  await actions.getByRole("button", { name: "Restart" }).click();
  await expect(page.getByTestId("action-result")).toContainText("Readiness: not_ready (http_status)");

  await actions.getByRole("button", { name: "Stop" }).click();
  const confirm = page.getByTestId("confirm-panel");
  const go = confirm.getByRole("button", { name: "Stop" });
  await expect(go).toBeDisabled();
  await confirm.getByLabel("Confirm application name").fill("hell");
  await expect(go).toBeDisabled();
  await confirm.getByLabel("Confirm application name").fill("hello");
  await go.click();
  await expect(page.getByTestId("action-result")).toContainText("Stopped");
  await expect(page.getByTestId("app-detail")).toContainText("exited");

  await actions.getByRole("button", { name: "Delete" }).click();
  await page.getByTestId("confirm-panel").getByLabel("Confirm application name").fill("hello");
  await page.getByTestId("confirm-panel").getByRole("button", { name: "Delete" }).click();
  await expect(page).toHaveURL(/\/apps$/);
  await expect(page.getByTestId("apps-table")).not.toContainText(/^hello$/);
  await expect(page.getByTestId("apps-table").getByRole("link", { name: "hello", exact: true })).toHaveCount(0);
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
