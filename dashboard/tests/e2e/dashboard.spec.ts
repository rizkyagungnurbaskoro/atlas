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
  const res = await request.get("/api/apps");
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
  expect(errors.filter((e) => !e.includes("404"))).toEqual([]);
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

  const res = await page.request.post("/api/auth/logout", { headers: { Origin: "http://127.0.0.1:8080" } });
  expect(res.status()).toBe(403);
});

test("non-loopback Host is refused", async ({ request }) => {
  const res = await request.get("/login", { headers: { Host: "attacker.example:13100" } });
  expect(res.status()).toBe(403);
});
