import { expect, test, type Page } from "@playwright/test";
import { E2E } from "./env";

async function login(page: Page) {
  await page.goto("/login");
  await page.getByLabel("Password").fill(E2E.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
}

test.afterEach(async ({ request }) => {
  await request.get(`http://127.0.0.1:${E2E.controllerPort}/__mode?down=0`);
});

test("unauthenticated pages redirect to login", async ({ page }) => {
  for (const path of ["/", "/apps", "/apps/hello"]) {
    await page.goto(path);
    await expect(page).toHaveURL(/\/login$/);
  }
});

test("unauthenticated API access is refused", async ({ request }) => {
  const res = await request.get(`${E2E.loopbackURL}/api/apps`, { headers: { Host: E2E.host } });
  expect(res.status()).toBe(401);
  expect(await res.json()).toEqual({ error: "session required" });
});

test("wrong password shows an error and sets no session", async ({ page, context }) => {
  await page.goto("/login");
  await page.getByLabel("Password").fill("not-the-password");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "Incorrect password." })).toBeVisible();
  expect((await context.cookies()).find((c) => c.name === "__Host-atlas_session")).toBeUndefined();
});

test("login, overview, list, detail and logout", async ({ page, context }) => {
  const errors: string[] = [];
  page.on("console", (m) => {
    if (m.type() === "error") errors.push(m.text());
  });
  await login(page);

  const cookie = (await context.cookies()).find((c) => c.name === "__Host-atlas_session");
  expect(cookie).toMatchObject({ httpOnly: true, secure: true, sameSite: "Strict", path: "/" });

  await expect(page.getByTestId("controller-status")).toHaveText("controller online");
  await expect(page.getByTestId("app-count")).toHaveText("2");
  await expect(page.getByTestId("running-count")).toHaveText("1");
  await expect(page.getByTestId("previous-warning")).toContainText("1 incomplete redeploy");
  await expect(page.getByTestId("proxy-card")).toContainText("in sync");

  await page.getByRole("link", { name: "Applications" }).first().click();
  const table = page.getByTestId("apps-table");
  await expect(table.getByRole("row")).toHaveCount(4);
  await expect(table).toContainText("previous version");

  await table.getByRole("link", { name: "hello", exact: true }).click();
  await expect(page).toHaveURL(/\/apps\/hello$/);
  await expect(page.getByTestId("app-detail")).toContainText("nginx:1.30-alpine");

  await page.goto("/apps/missing");
  await expect(page.getByTestId("controller-error")).toContainText("Not Found");

  // The token never reaches the browser.
  const html = await page.content();
  expect(html).not.toContain(E2E.token);

  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page).toHaveURL(/\/login$/);
  await page.goto("/apps");
  await expect(page).toHaveURL(/\/login$/);

  // No CSP violations or script errors during the flow.
  expect(errors).toEqual([]);
});

test("controller failure is shown, not hidden", async ({ page, request }) => {
  await login(page);
  await request.get(`http://127.0.0.1:${E2E.controllerPort}/__mode?down=1`);
  await page.goto("/apps");
  await expect(page.getByTestId("controller-error")).toContainText("failed to list applications");
});

test("cross-origin state-changing request is refused even with a session", async ({ page }) => {
  await login(page);
  const status = await page.evaluate(async () => {
    const res = await fetch("/api/auth/logout", { method: "POST" });
    return res.status;
  });
  // Same-origin but no CSRF token: refused, session survives.
  expect(status).toBe(403);
  await page.goto("/apps");
  await expect(page.getByTestId("apps-table")).toBeVisible();

  const res = await page.request.post(`${E2E.loopbackURL}/api/auth/logout`, { headers: { Host: E2E.host, Origin: "http://127.0.0.1:8080" } });
  expect(res.status()).toBe(403);
});

test("non-loopback Host is refused", async ({ request }) => {
  const res = await request.get(`${E2E.loopbackURL}/login`, { headers: { Host: "attacker.example:13100" } });
  expect(res.status()).toBe(403);
});

test.describe("session cookie isolation", () => {
  test("bare loopback URLs redirect to the dashboard host; the API refuses them", async ({ page, request }) => {
    await page.goto(`${E2E.loopbackURL}/apps`);
    await expect(page).toHaveURL(`${E2E.baseURL}/login`);
    const api = await request.get(`${E2E.loopbackURL}/api/health`, { maxRedirects: 0 });
    expect(api.status()).toBe(403);
    const redirect = await request.get(`${E2E.loopbackURL}/login?next=http://evil.example`, { maxRedirects: 0 });
    expect(redirect.status()).toBe(308);
    expect(redirect.headers()["location"]).toBe(`${E2E.baseURL}/login`);
  });

  test("an app on another loopback port never receives the session cookie", async ({ page, context }) => {
    await login(page);
    expect((await context.cookies()).find((c) => c.name === "__Host-atlas_session")?.domain).toBe("atlas_dashboard.localhost");
    const app = `http://127.0.0.1:${E2E.controllerPort}`;

    // The operator opens an app directly on its host port.
    await page.goto(`${app}/__echo-cookie`);
    expect(JSON.parse((await page.textContent("body"))!)).toEqual({ cookie: null });

    // The app navigates the browser to the dashboard name on its own
    // port: a cross-site navigation, so the Strict cookie is withheld.
    await page.goto(`${app}/__attacker`);
    await page.click("#go");
    await expect(page).toHaveURL(/atlas_dashboard\.localhost:\d+\/__echo-cookie$/);
    expect(JSON.parse((await page.textContent("body"))!)).toEqual({ cookie: null });
  });
});
