import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { E2E } from "./env";

// WCAG 2.2 AA checks (docs/design/design-system.md, "Accessibility
// rules" and "Acceptance criteria per pattern").

const TAGS = ["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"];
const controller = (path: string) => `http://127.0.0.1:${E2E.controllerPort}${path}`;

async function login(page: Page) {
  await page.goto("/login");
  await page.getByLabel("Password").fill(E2E.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
}

async function expectNoViolations(page: Page, what: string) {
  // Next.js streams page metadata; scan once the title has arrived.
  await expect(page).toHaveTitle(/ · Atlas$/);
  const { violations } = await new AxeBuilder({ page }).withTags(TAGS).analyze();
  const summary = violations.map((v) => `${v.id}: ${v.help} (${v.nodes.map((n) => n.target.join(" ")).join(", ")})`);
  expect(summary, `axe violations on ${what}`).toEqual([]);
}

test.beforeEach(async ({ request }) => {
  await request.get(controller("/__mode?down=0&reset=1"));
});

for (const colorScheme of ["light", "dark"] as const) {
  test.describe(`axe, ${colorScheme}`, () => {
    test.beforeEach(async ({ page }) => {
      await page.emulateMedia({ colorScheme });
    });

    test("login", async ({ page }) => {
      await page.goto("/login");
      await expectNoViolations(page, "login");
      await page.getByLabel("Password").fill("wrong-password-1");
      await page.getByRole("button", { name: "Sign in" }).click();
      await expect(page.getByRole("alert").filter({ hasText: "Incorrect password." })).toBeVisible();
      await expectNoViolations(page, "login with error");
      await page.goto("/login?reason=expired&next=%2Fapps");
      await expect(page.getByTestId("session-expired")).toBeVisible();
      await expectNoViolations(page, "login after expiry");
    });

    test("overview, apps, app detail and deploy", async ({ page }) => {
      await login(page);
      await expect(page.getByTestId("proxy-card")).toBeVisible();
      await expectNoViolations(page, "overview");

      await page.goto("/apps");
      await expect(page.getByTestId("apps-table")).toBeVisible();
      await expectNoViolations(page, "apps");

      await page.goto("/apps/hello");
      await expect(page.getByTestId("logs")).toContainText("listening on :80");
      await expectNoViolations(page, "app detail");

      await page.getByTestId("app-actions").getByRole("button", { name: "Stop", exact: true }).click();
      await expect(page.getByRole("dialog", { name: "Stop hello?" })).toBeVisible();
      await expectNoViolations(page, "stop dialog");
      await page.keyboard.press("Escape");

      await page.goto("/apps/hello_previous");
      await expect(page.getByTestId("previous-banner")).toBeVisible();
      await expectNoViolations(page, "previous version detail");

      await page.goto("/deploy");
      await expect(page.getByTestId("deploy-form")).toBeVisible();
      await expectNoViolations(page, "deploy (empty)");

      await page.getByRole("button", { name: "Add variable" }).click();
      await page.getByRole("button", { name: "Add volume" }).click();
      await page.getByLabel("Variable 1 name").fill("1BAD");
      await page.getByLabel("Volume 1 name").fill("data");
      await page.getByRole("button", { name: "Deploy", exact: true }).click();
      await expect(page.getByTestId("error-summary")).toBeFocused();
      await expectNoViolations(page, "deploy (with errors)");

      await page.goto("/apps");
      await request(page, "/__mode?down=1");
      await page.reload();
      await expect(page.getByTestId("controller-error")).toBeVisible();
      await expectNoViolations(page, "apps (controller error)");
    });

    test("deploy progress and outcome", async ({ page }) => {
      await login(page);
      await page.goto("/deploy");
      await page.getByLabel("Name").fill("shop");
      await page.getByLabel("Image").fill("nginx:1.30-alpine");
      await page.getByLabel("Host port").fill("8181");
      await page.getByRole("button", { name: "Deploy", exact: true }).click();
      await expect(page.getByTestId("stream-success")).toBeVisible();
      await expectNoViolations(page, "deploy success");
    });
  });
}

async function request(page: Page, path: string) {
  await page.request.get(controller(path));
}

test.describe("keyboard", () => {
  test("skip link, navigation state and page titles", async ({ page }) => {
    await login(page);
    await page.goto("/apps");
    await expect(page).toHaveTitle(/^Applications · Atlas$/);
    await page.keyboard.press("Tab");
    const skip = page.getByRole("link", { name: "Skip to content" });
    await expect(skip).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page.locator("main#main")).toBeFocused();

    const nav = page.getByRole("navigation", { name: "Main" });
    await expect(nav.getByRole("link", { name: "Applications" })).toHaveAttribute("aria-current", "page");
    await expect(nav.getByRole("link", { name: "Overview" })).not.toHaveAttribute("aria-current", "page");

    // Tab from the skip link reaches the brand, then the nav links in order.
    await skip.focus();
    await page.keyboard.press("Tab");
    await page.keyboard.press("Tab");
    await expect(nav.getByRole("link", { name: "Overview" })).toBeFocused();
    await page.keyboard.press("Tab");
    await page.keyboard.press("Tab");
    await expect(nav.getByRole("link", { name: "Deploy" })).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(page).toHaveTitle(/^Deploy · Atlas$/);
    await expect(nav.getByRole("link", { name: "Deploy" })).toHaveAttribute("aria-current", "page");

    await page.goto("/apps/hello");
    await expect(page).toHaveTitle(/^hello · Atlas$/);
    await page.goto("/");
    await expect(page).toHaveTitle(/^Overview · Atlas$/);
  });

  test("typed confirmation: open, cancel with Esc, confirm with Enter; focus returns", async ({ page }) => {
    await login(page);
    await page.goto("/apps/hello");
    let stopCalls = 0;
    page.on("request", (r) => {
      if (r.method() === "POST" && r.url().endsWith("/api/apps/hello/stop")) stopCalls++;
    });
    const stop = page.getByTestId("app-actions").getByRole("button", { name: "Stop", exact: true });
    await stop.focus();
    await page.keyboard.press("Enter");
    const dialog = page.getByRole("dialog", { name: "Stop hello?" });
    await expect(dialog).toBeVisible();
    const input = dialog.getByLabel("Type hello to confirm");
    await expect(input).toBeFocused();
    await expect(input).toHaveAccessibleDescription(/Stop hello\. It stops serving traffic/);
    await expect(dialog.getByRole("button", { name: "Stop hello" })).toBeDisabled();
    // Enter does nothing until the name matches.
    await page.keyboard.type("hell");
    await page.keyboard.press("Enter");
    await expect(dialog).toBeVisible();

    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
    await expect(stop).toBeFocused();
    expect(stopCalls).toBe(0);

    // Cancel button also returns focus.
    await page.keyboard.press("Enter");
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: "Cancel" }).click();
    await expect(stop).toBeFocused();
    expect(stopCalls).toBe(0);

    await page.keyboard.press("Enter");
    await page.keyboard.type("hello");
    await page.keyboard.press("Enter");
    const status = page.getByRole("status").filter({ hasText: "Stopped hello" });
    await expect(status).toBeVisible();
    expect(stopCalls).toBe(1);
    // Stop is gone once the app is stopped, so focus moved to the result.
    await expect(page.getByTestId("action-result")).toBeFocused();
  });

  test("inline confirmation: Restart needs two activations; Esc returns focus", async ({ page }) => {
    await login(page);
    await page.goto("/apps/hello");
    const restart = page.getByTestId("app-actions").getByRole("button", { name: "Restart", exact: true });
    await restart.focus();
    await page.keyboard.press("Enter");
    await expect(restart).toHaveAttribute("aria-expanded", "true");
    const confirm = page.getByRole("button", { name: "Restart hello" });
    await expect(confirm).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(confirm).toBeHidden();
    await expect(restart).toBeFocused();

    await page.keyboard.press("Enter");
    await page.keyboard.press("Enter");
    await expect(page.getByRole("status").filter({ hasText: "Restarted hello" })).toBeVisible();
  });

  test("deploy error summary takes focus and links to the fields", async ({ page }) => {
    await login(page);
    await page.goto("/deploy");
    await page.getByLabel("Name").focus();
    await page.getByLabel("Name").press("Enter");
    const summary = page.getByTestId("error-summary");
    await expect(summary).toBeFocused();
    await expect(summary).toHaveAttribute("role", "alert");
    const name = page.getByLabel("Name");
    await expect(name).toHaveAttribute("aria-invalid", "true");
    await expect(name).toHaveAttribute("aria-describedby", /name-error/);
    await page.keyboard.press("Tab");
    await expect(summary.getByRole("link").first()).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(name).toBeFocused();
  });

  test("a controller 400 marks its field, keeps the form, and never re-shows env values", async ({ page }) => {
    await login(page);
    await page.goto("/deploy");
    await page.route("**/api/deploy/stream", (route) =>
      route.fulfill({ status: 400, contentType: "application/json", body: JSON.stringify({ error: "host port must be between 1 and 65535" }) }),
    );
    await page.getByLabel("Name").fill("shop");
    await page.getByLabel("Image").fill("nginx:1.30-alpine");
    await page.getByLabel("Host port").fill("8181");
    await page.getByRole("button", { name: "Add variable" }).click();
    await page.getByLabel("Variable 1 name").fill("TOKEN");
    await page.getByLabel("Variable 1 value").fill("s3cr3t-value");
    await page.getByRole("button", { name: "Deploy", exact: true }).click();

    const summary = page.getByTestId("error-summary");
    await expect(summary).toBeFocused();
    await expect(summary).toContainText("Host port: host port must be between 1 and 65535");
    await expect(summary).toContainText("Environment values were cleared; enter them again.");
    await expect(page.getByLabel("Host port")).toHaveAttribute("aria-invalid", "true");
    await expect(page.locator("#host_port-error")).toHaveText("host port must be between 1 and 65535");
    // Non-secret values stay; the secret does not come back.
    await expect(page.getByLabel("Name", { exact: true })).toHaveValue("shop");
    await expect(page.getByLabel("Variable 1 name")).toHaveValue("TOKEN");
    await expect(page.getByLabel("Variable 1 value")).toHaveValue("");
    expect(await page.content()).not.toContain("s3cr3t-value");
    expect(page.url()).not.toContain("s3cr3t");
    const stored = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }));
    expect(stored).not.toContain("s3cr3t");
  });
});

test.describe("feedback", () => {
  test("stream timeline announces stages and emphasizes a not-ready result", async ({ page }) => {
    await login(page);
    await page.goto("/deploy");
    const lines = [
      { type: "progress", stage: "deployment", message: "Deployment accepted" },
      { type: "progress", stage: "image", message: "Checking image: nginx" },
      { type: "progress", stage: "container", message: "Container started: shop" },
      { type: "progress", stage: "readiness", message: "Application not ready: HTTP status 404" },
      { type: "progress", stage: "proxy", message: "Proxy sync failed; it will be retried automatically" },
      { type: "success", stage: "deployment", message: "Application deployed successfully", container_id: "f".repeat(64), readiness: "not_ready", readiness_reason: "http_status" },
    ];
    await page.route("**/api/deploy/stream", (route) =>
      route.fulfill({ status: 200, contentType: "application/x-ndjson", body: lines.map((l) => JSON.stringify(l)).join("\n") + "\n" }),
    );
    await page.getByLabel("Name").fill("shop");
    await page.getByLabel("Image").fill("nginx");
    await page.getByLabel("Host port").fill("8181");
    await page.getByRole("button", { name: "Deploy", exact: true }).click();

    await expect(page.getByTestId("stream-success")).toBeFocused();
    await expect(page.getByTestId("outcome-readiness")).toHaveAttribute("data-status", "warning");
    await expect(page.getByTestId("outcome-readiness")).toHaveText("not ready: http_status");
    await expect(page.getByTestId("outcome-proxy")).toHaveAttribute("data-status", "destructive");
    await expect(page.getByTestId("stream-success")).toContainText("Check the logs.");
    // Success is not an alert; the stream has one polite live region.
    await expect(page.getByTestId("stream-success")).not.toHaveAttribute("role", "alert");
    await expect(page.getByTestId("stream-live")).toHaveAttribute("aria-live", "polite");
    await expect(page.getByTestId("stream-live")).toContainText("Succeeded");
    await expect(page.getByTestId("stream-events").locator('[data-stage="volume"]')).toHaveAttribute("data-state", "skipped");
    await expect(page.getByTestId("stream-events").locator('[data-stage="proxy"]')).toHaveAttribute("data-state", "done");
  });

  test("a stream without a final event is an unknown outcome with a way on", async ({ page }) => {
    await login(page);
    await page.goto("/deploy");
    await page.getByLabel("Name").fill("lost");
    await page.getByLabel("Image").fill("dropped:latest");
    await page.getByLabel("Host port").fill("8181");
    await page.getByRole("button", { name: "Deploy", exact: true }).click();
    const unknown = page.getByTestId("stream-unknown");
    await expect(unknown).toContainText("outcome unknown");
    await expect(unknown.getByRole("link", { name: "Open application list" })).toBeVisible();
  });

  test("logs follow only while at the bottom; Jump to latest restores it", async ({ page }) => {
    await login(page);
    const body = Array.from({ length: 200 }, (_, i) => `2026-11-26T10:00:${String(i % 60).padStart(2, "0")}.000000000Z line ${i}`).join("\n");
    await page.route("**/api/apps/hello/logs", (route) => route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ app: "hello", logs: body }) }));
    await page.goto("/apps/hello");
    const logs = page.getByTestId("logs");
    await expect(logs).toContainText("line 199");
    await expect(logs).toHaveAttribute("tabindex", "0");
    expect(await logs.evaluate((el) => el.closest("[aria-live]") === null)).toBe(true);
    const atBottom = () => logs.evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight < 30);
    await expect.poll(atBottom).toBe(true);

    await logs.evaluate((el) => {
      el.scrollTop = 0;
      el.dispatchEvent(new Event("scroll"));
    });
    const jump = page.getByRole("button", { name: "Jump to latest" });
    await expect(jump).toBeVisible();
    await expect(page.getByRole("button", { name: "Follow" })).toHaveAttribute("aria-pressed", "false");
    // After the next poll (5s) the view stays where the operator is reading.
    await page.mouse.move(10, 10);
    await page.waitForRequest("**/api/apps/hello/logs", { timeout: 8_000 });
    await page.waitForTimeout(200);
    expect(await logs.evaluate((el) => el.scrollTop)).toBe(0);

    await jump.click();
    await expect.poll(atBottom).toBe(true);
    await expect(jump).toBeHidden();
  });

  test("a slow list shows a busy skeleton; an error offers Retry that keeps focus", async ({ page }) => {
    await login(page);
    await request(page, "/__mode?down=0&delay=2500");
    await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Applications" }).click();
    await expect(page.locator('[aria-busy="true"]')).toBeVisible();
    await expect(page.getByTestId("apps-table")).toBeVisible({ timeout: 10_000 });

    await request(page, "/__mode?down=1");
    await page.reload();
    const error = page.getByTestId("controller-error");
    await expect(error).toContainText("failed to list applications");
    const retry = error.getByRole("button", { name: "Retry" });
    await retry.focus();
    await page.keyboard.press("Enter");
    await expect(error.getByRole("button", { name: /Retry/ })).toBeFocused();
    await expect(error.getByRole("button", { name: "Retry", exact: true })).toBeVisible();

    await request(page, "/__mode?down=0");
    await page.keyboard.press("Enter");
    await expect(page.getByTestId("apps-table")).toBeVisible();
  });

  test("an expired session returns to the same page after sign-in", async ({ page, context }) => {
    await login(page);
    await page.goto("/apps/hello");
    await expect(page.getByTestId("app-actions")).toBeVisible();
    await context.clearCookies();
    await page.getByTestId("app-actions").getByRole("button", { name: "Restart", exact: true }).click();
    await page.getByRole("button", { name: "Restart hello" }).click();
    await expect(page).toHaveURL(/\/login\?reason=expired&next=%2Fapps%2Fhello$/);
    await expect(page.getByTestId("session-expired")).toContainText("Your session ended after 30 minutes of inactivity.");
    await page.getByLabel("Password").fill(E2E.password);
    await page.getByRole("button", { name: "Sign in" }).click();
    await expect(page).toHaveURL(/\/apps\/hello$/);
  });

  test("an off-origin next is ignored after sign-in", async ({ page }) => {
    for (const next of ["//evil.example", "https://evil.example", "/\\evil.example", "javascript:alert(1)"]) {
      await page.context().clearCookies();
      await page.goto(`/login?next=${encodeURIComponent(next)}`);
      await page.getByLabel("Password").fill(E2E.password);
      await page.getByRole("button", { name: "Sign in" }).click();
      await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
      expect(new URL(page.url()).origin).toBe(E2E.baseURL);
      expect(new URL(page.url()).pathname).toBe("/");
    }
  });
});

test.describe("mobile 360x740", () => {
  test.use({ viewport: { width: 360, height: 740 } });

  const noHorizontalScroll = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);

  test("apps list and app detail fit without horizontal page scroll", async ({ page }) => {
    await login(page);
    expect(await noHorizontalScroll(page)).toBe(true);
    await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();

    await page.goto("/apps");
    const list = page.getByTestId("apps-list");
    await expect(list).toBeVisible();
    await expect(page.getByTestId("apps-table")).toBeHidden();
    // The previous version sits directly under its app.
    const names = await list.getByRole("link").filter({ hasNotText: /^Open / }).allTextContents();
    expect(names).toEqual(["hello", "hello_previous", "worker"]);
    expect(await noHorizontalScroll(page)).toBe(true);

    await page.goto("/apps/hello");
    await expect(page.getByTestId("logs")).toContainText("listening on :80");
    expect(await noHorizontalScroll(page)).toBe(true);
    await expectNoViolations(page, "app detail (mobile)");
  });
});
