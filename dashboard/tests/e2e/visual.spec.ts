import { mkdir } from "node:fs/promises";
import path from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { controller, login } from "./helpers";

// Screenshot capture for docs/design/polish-v0.2.1.md review evidence, not a
// snapshot gate: it skips unless E2E_SCREENSHOT_DIR is set, so a normal
// `npm run test:e2e` never fails on missing baselines or writes PNGs.
//
// Capture before (base) and after (branch) with:
//   E2E_SCREENSHOT_DIR=/abs/path/to/evidence/U-1 E2E_SCREENSHOT_PHASE=before \
//     npx playwright test tests/e2e/visual.spec.ts --project=chromium
// and again with E2E_SCREENSHOT_PHASE=after on the polished branch.

const outDir = process.env.E2E_SCREENSHOT_DIR;
const phase = process.env.E2E_SCREENSHOT_PHASE || "after";

const VIEWPORTS = [
  { width: 1366, height: 900 },
  { width: 390, height: 844 },
] as const;

const mode = (page: Page, query: string) => page.request.get(controller(`/__mode?${query}`));

async function save(page: Page, name: string) {
  if (!outDir) throw new Error("E2E_SCREENSHOT_DIR is required");
  const dir = path.join(outDir, phase);
  await mkdir(dir, { recursive: true });
  await page.screenshot({ path: path.join(dir, `${name}.png`), fullPage: true, animations: "disabled" });
}

test.describe("polish screenshots", () => {
  test.beforeEach(async ({ browserName, request }) => {
    test.skip(!outDir || browserName !== "chromium", "Set E2E_SCREENSHOT_DIR and run with --project=chromium");
    await request.get(controller("/__mode?down=0&reset=1"));
  });

  test.afterAll(async ({ request }) => {
    if (outDir) await request.get(controller("/__mode?down=0&reset=1"));
  });

  test("login (desktop 1366, mobile 390, light and dark)", async ({ browser }) => {
    test.setTimeout(60_000);
    for (const vp of VIEWPORTS) {
      for (const colorScheme of ["light", "dark"] as const) {
        const context = await browser.newContext({ viewport: { width: vp.width, height: vp.height }, colorScheme });
        try {
          const page = await context.newPage();
          await page.goto("/login");
          await expect(page.getByRole("heading", { level: 1, name: "atlas" })).toBeVisible();
          await save(page, `login-${vp.width}-${colorScheme}`);
        } finally {
          await context.close();
        }
      }
    }
  });

  for (const vp of VIEWPORTS) {
    for (const colorScheme of ["light", "dark"] as const) {
      test(`pages at ${vp.width}px in ${colorScheme}`, async ({ page }) => {
        test.setTimeout(60_000);
        await page.setViewportSize({ width: vp.width, height: vp.height });
        await page.emulateMedia({ colorScheme });
        await login(page);
        const tag = `${vp.width}-${colorScheme}`;

        // Overview: Needs attention (incomplete redeploy + stopped worker).
        await page.goto("/");
        await expect(page.getByTestId("attention-list")).toBeVisible();
        await save(page, `overview-attention-${tag}`);

        // Overview: proxy unmanaged (destructive proxy card and attention item).
        await mode(page, "proxy=proxy_unmanaged&failures=4");
        await page.goto("/");
        await expect(page.getByTestId("proxy-card")).toHaveAttribute("data-status", "destructive");
        await save(page, `overview-degraded-${tag}`);

        // Overview: nothing needs attention (honest all-clear line).
        await mode(page, "previous=0&state=worker:running");
        await page.goto("/");
        await expect(page.getByTestId("attention-nothing")).toBeVisible();
        await save(page, `overview-nothing-${tag}`);
        await mode(page, "down=0&reset=1");

        await page.goto("/apps");
        await expect(page.getByTestId("apps-table")).toBeAttached();
        await expect(page.getByRole("heading", { level: 1, name: "Applications" })).toBeVisible();
        await save(page, `apps-${tag}`);

        // App detail: pressed (check icon + accent border) then unpressed toggles.
        await page.goto("/apps/hello");
        await expect(page.getByTestId("logs")).toContainText("listening on :80");
        const toolbar = page.getByRole("toolbar", { name: "Log display" });
        await expect(toolbar.getByRole("button", { name: "Follow", exact: true }).locator('svg[data-icon="check"]')).toHaveCount(1);
        await save(page, `detail-toggles-on-${tag}`);

        for (const label of ["Follow", "Wrap", "Timestamps"]) {
          await toolbar.getByRole("button", { name: label, exact: true }).click();
        }
        await expect(toolbar.getByRole("button", { name: "Timestamps", exact: true })).toHaveAttribute("aria-pressed", "false");
        await save(page, `detail-toggles-off-${tag}`);

        await page.goto("/apps/hello_previous");
        await expect(page.getByTestId("previous-banner")).toBeVisible();
        await save(page, `previous-${tag}`);

        // Deploy: pre-submit stage preview and submit summary, then the stream outcome.
        await page.goto("/deploy");
        await page.getByLabel("Name").fill("shop");
        await page.getByLabel("Image").fill("nginx:1.30-alpine");
        await page.getByLabel("Host port").fill("8081");
        await expect(page.getByTestId("stage-preview")).toBeVisible();
        await expect(page.getByTestId("submit-summary")).toHaveText("Deploys shop from nginx:1.30-alpine, host port 8081.");
        await save(page, `deploy-preview-${tag}`);

        await page.getByRole("button", { name: "Deploy", exact: true }).click();
        await expect(page.getByTestId("stream-success")).toBeVisible({ timeout: 15_000 });
        await save(page, `deploy-success-${tag}`);

        await page.goto("/apps/worker/redeploy");
        await expect(page.getByTestId("stage-preview")).toContainText("What happens when you redeploy");
        await save(page, `redeploy-${tag}`);
      });
    }
  }
});
