import { expect, test, type APIRequestContext, type Page } from "@playwright/test";
import { REAL } from "./env";

// One application through its whole life, against the real controller
// and Docker (milestone D3). The specs depend on each other and run in
// order in one browser page; a failure skips the rest, and
// scripts/dashboard-e2e-test.sh removes whatever is left.
//
// Redeploy and rollback go through the BFF API from the signed-in page
// (fetch with the CSRF token from /api/session), not through UI.

test.describe.configure({ mode: "serial" });

interface StreamEvent {
  type: "progress" | "error" | "success";
  stage?: string;
  message: string;
  container_id?: string;
  previous_container_id?: string;
  readiness?: string;
  readiness_reason?: string;
  rollback?: "restored" | "failed";
}

let page: Page;

test.beforeAll(async ({ browser }) => {
  page = await browser.newPage();
});

test.afterAll(async () => {
  await page?.close();
});

/** Status of GET / through atlas-proxy with Host: <app>.localhost. */
async function proxyStatus(request: APIRequestContext): Promise<number> {
  try {
    const res = await request.get(REAL.proxyURL, {
      headers: { Host: `${REAL.app}.localhost` },
      maxRedirects: 0,
      timeout: 5_000,
    });
    return res.status();
  } catch {
    return 0;
  }
}

async function expectProxy(request: APIRequestContext, want: number) {
  await expect.poll(() => proxyStatus(request), { timeout: 30_000, intervals: [500, 1_000] }).toBe(want);
}

function spec(readinessPath: string, timeoutSeconds: number) {
  return {
    name: REAL.app,
    image: REAL.image,
    host_port: Number(REAL.hostPort),
    container_port: 80,
    memory_mb: 256,
    cpus: 0.5,
    readiness: { path: readinessPath, timeout_seconds: timeoutSeconds },
  };
}

/** POST /api/redeploy/stream from the page; returns every NDJSON event. */
async function redeploy(body: object): Promise<{ status: number; events: StreamEvent[] }> {
  return page.evaluate(async (payload) => {
    const session = await fetch("/api/session", { cache: "no-store" });
    if (!session.ok) throw new Error(`GET /api/session: ${session.status}`);
    const { csrf_token } = (await session.json()) as { csrf_token: string };
    const res = await fetch("/api/redeploy/stream", {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/x-ndjson", "X-CSRF-Token": csrf_token },
      body: JSON.stringify(payload),
    });
    const text = await res.text();
    if (res.status !== 200) return { status: res.status, events: [{ type: "error", message: text }] };
    const events = text
      .split("\n")
      .filter((l) => l.trim() !== "")
      .map((l) => JSON.parse(l));
    return { status: res.status, events };
  }, body) as Promise<{ status: number; events: StreamEvent[] }>;
}

/** POST /api/apps/<app>/rollback from the page. */
async function rollback(name: string): Promise<{ status: number; body: unknown }> {
  return page.evaluate(async (app) => {
    const session = await fetch("/api/session", { cache: "no-store" });
    if (!session.ok) throw new Error(`GET /api/session: ${session.status}`);
    const { csrf_token } = (await session.json()) as { csrf_token: string };
    const res = await fetch(`/api/apps/${encodeURIComponent(app)}/rollback`, {
      method: "POST",
      headers: { "X-CSRF-Token": csrf_token },
    });
    return { status: res.status, body: await res.json() };
  }, name);
}

function finalEvent(events: StreamEvent[]): StreamEvent {
  const finals = events.filter((e) => e.type !== "progress");
  expect(finals, `exactly one final event in ${JSON.stringify(events)}`).toHaveLength(1);
  expect(events.at(-1)).toEqual(finals[0]);
  return finals[0]!;
}

async function expectRunning() {
  await page.goto(`/apps/${REAL.app}`);
  await expect(page.getByTestId("app-state")).toHaveText("running");
}

test("login", async () => {
  await page.goto("/login");
  await page.getByLabel("Password").fill(REAL.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
  await expect(page.getByTestId("controller-status")).toHaveText("Controller online");
});

test("deploy through the form; the app is reachable through the proxy", async ({ request }) => {
  await page.goto("/deploy");
  await page.getByLabel("Name").fill(REAL.app);
  await page.getByLabel("Image").fill(REAL.image);
  await page.getByLabel("Host port").fill(REAL.hostPort);
  await page.getByLabel("HTTP path").fill("/");
  await page.getByLabel("Timeout (s)").fill("30");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();

  await expect(page.getByTestId("stream-success")).toContainText("Application deployed successfully", { timeout: 150_000 });
  await expect(page.getByTestId("stream-events")).toContainText("Application is ready");
  await expectProxy(request, 200);

  await page.getByRole("link", { name: `Open ${REAL.app}` }).click();
  await expect(page).toHaveURL(new RegExp(`/apps/${REAL.app}$`));
  await expect(page.getByTestId("app-state")).toHaveText("running");
  await expect(page.getByTestId("app-detail")).toContainText(REAL.image);
});

test("logs are visible on the detail page", async ({ request }) => {
  // A request through the proxy puts an access-log line on stdout.
  await expectProxy(request, 200);
  await page.goto(`/apps/${REAL.app}`);
  const logs = page.getByTestId("logs");
  // The log viewer polls every 5s; the access line can take one poll.
  await expect(logs).toContainText(/"GET \/ HTTP\/1\.[01]" 200/, { timeout: 30_000 });
  expect(await logs.textContent()).not.toContain("\u001b");
});

test("restart through the UI", async ({ request }) => {
  await page.goto(`/apps/${REAL.app}`);
  await page.getByTestId("app-actions").getByRole("button", { name: "Restart", exact: true }).click();
  await page.getByTestId("confirm-inline").getByRole("button", { name: `Restart ${REAL.app}` }).click();
  const result = page.getByTestId("action-result");
  await expect(result).toHaveAttribute("data-outcome", "success", { timeout: 90_000 });
  await expect(result).toContainText(`Restarted ${REAL.app}`);
  await expect(page.getByTestId("app-state")).toHaveText("running");
  await expectProxy(request, 200);
});

test("redeploy the same image through /api/redeploy/stream succeeds", async ({ request }) => {
  const { status, events } = await redeploy(spec("/", 30));
  expect(status).toBe(200);
  const final = finalEvent(events);
  expect(final, JSON.stringify(events)).toMatchObject({ type: "success", readiness: "ready" });
  expect(final.container_id).toMatch(/^[0-9a-f]{64}$/);
  expect(final.previous_container_id).toMatch(/^[0-9a-f]{64}$/);
  expect(final.container_id).not.toBe(final.previous_container_id);
  await expectRunning();
  await expectProxy(request, 200);
});

test("a redeploy whose readiness path 404s rolls back and the app keeps running", async ({ request }) => {
  const { status, events } = await redeploy(spec("/atlas-e2e-missing", 5));
  expect(status).toBe(200);
  const final = finalEvent(events);
  expect(final, JSON.stringify(events)).toMatchObject({ type: "error", rollback: "restored" });
  await expectRunning();
  await expectProxy(request, 200);
  // The automatic rollback left no previous version behind.
  await page.goto("/apps");
  await expect(page.getByTestId("apps-table").getByRole("link", { name: `${REAL.app}_previous`, exact: true })).toHaveCount(0);
});

test("manual rollback with nothing to roll back answers 404", async () => {
  const { status, body } = await rollback(REAL.app);
  expect(status).toBe(404);
  expect(body).toEqual({ error: "No previous version to roll back to" });
  await expectRunning();
});

test("stop and delete through the UI with typed confirmation", async ({ request }) => {
  await page.goto(`/apps/${REAL.app}`);
  const actions = page.getByTestId("app-actions");

  await actions.getByRole("button", { name: "Stop", exact: true }).click();
  const stop = page.getByRole("dialog", { name: `Stop ${REAL.app}?` });
  const stopGo = stop.getByRole("button", { name: `Stop ${REAL.app}` });
  await expect(stopGo).toBeDisabled();
  await stop.getByLabel(`Type ${REAL.app} to confirm`).fill(REAL.app);
  await stopGo.click();
  await expect(page.getByRole("status").filter({ hasText: `Stopped ${REAL.app}` })).toBeVisible({ timeout: 60_000 });
  await expect(page.getByTestId("app-state")).toHaveText(/^(stopped|exited \(code \d+\))$/);
  // A stopped container is not routed; the default server answers.
  await expectProxy(request, 404);

  await actions.getByRole("button", { name: "Delete", exact: true }).click();
  const del = page.getByRole("dialog", { name: `Delete ${REAL.app}?` });
  await del.getByLabel(`Type ${REAL.app} to confirm`).fill(REAL.app);
  await del.getByRole("button", { name: `Delete ${REAL.app}` }).click();
  await expect(page).toHaveURL(new RegExp(`/apps\\?deleted=${REAL.app}$`));
  await expect(page.getByTestId("apps-table").getByRole("link", { name: REAL.app, exact: true })).toHaveCount(0);
});

test("logout", async () => {
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page).toHaveURL(/\/login$/);
  await page.goto("/apps");
  await expect(page).toHaveURL(/\/login$/);
});
