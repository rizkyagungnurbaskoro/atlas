import { expect, test, type Page } from "@playwright/test";
import { controller, expectNoViolations, login } from "./helpers";

// v0.2.1 polish (docs/design/polish-v0.2.1.md, "Acceptance criteria").
// The fake controller's /__mode switches shape /health, /proxy/status and
// the app list; every /__mode call resets the switches it does not name.

const mode = (page: Page, query: string) => page.request.get(controller(`/__mode?${query}`));

test.beforeEach(async ({ request }) => {
  await request.get(controller("/__mode?down=0&reset=1"));
});
test.afterAll(async ({ request }) => {
  await request.get(controller("/__mode?down=0&reset=1"));
});

// Copy from the P1-2 table, verbatim (titles and next steps as plain text).
const PROXY_CLASSES = [
  {
    cls: "docker_unavailable",
    title: "Docker Engine is not answering",
    next: "On the host, run docker info, then start or fix Docker. Atlas retries every 30 seconds.",
  },
  {
    cls: "proxy_missing",
    title: "The proxy container is missing",
    next: "Run atlas init on the host. Routes return at the next sync, within 30 seconds.",
  },
  { cls: "proxy_unavailable", title: "The proxy is not running", next: "Run docker start atlas-proxy or atlas init." },
  {
    cls: "proxy_unmanaged",
    title: "atlas-proxy was not created by Atlas",
    next: 'Check it with docker inspect atlas-proxy. Do not remove it until you know what it is. To replace a hand-made Atlas proxy, see docs/runtime.md, "Replacing an unlabeled proxy".',
  },
  {
    cls: "timeout",
    title: "Proxy sync timed out",
    next: "Atlas retries every 30 seconds. If it keeps failing, check docker info and the controller log.",
  },
  {
    cls: "sync_failed",
    title: "Routes could not be updated",
    next: "Read the controller log line for this sync and run docker exec atlas-proxy nginx -t.",
  },
] as const;

// The scheme is set before the page loads: switching it on a loaded page
// samples colors mid-transition.
async function scanBothSchemes(page: Page, what: string) {
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme });
    await page.reload();
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await expectNoViolations(page, `${what} (${colorScheme})`);
  }
}

const attentionKinds = (page: Page) => page.getByTestId("attention-list").locator(":scope > li").evaluateAll((els) => els.map((e) => e.getAttribute("data-attention")));
const noHorizontalScroll = (page: Page) => page.evaluate(() => document.scrollingElement!.scrollWidth <= document.scrollingElement!.clientWidth);

test.describe("overview: needs attention", () => {
  test("orders items by role, destructive first; links only, no destructive buttons", async ({ page }) => {
    await mode(page, "proxy=docker_unavailable&failures=2");
    await login(page);
    const section = page.getByTestId("attention");
    await expect(section.getByRole("heading", { level: 2 })).toHaveText("Needs attention (3)");
    expect(await attentionKinds(page)).toEqual(["proxy", "previous", "stopped"]);
    const items = page.getByTestId("attention-list").locator(":scope > li");
    await expect(items.first()).toHaveAttribute("data-status", "destructive");
    await expect(items.first()).toContainText("Docker Engine is not answering");
    await expect(items.nth(1)).toContainText("hello_previous is kept; roll back or delete it.");
    await expect(items.nth(2)).toContainText("worker is stopped");
    await expect(items.nth(2)).toContainText("Exited (0) 1 hour ago");
    await expect(section.getByRole("button")).toHaveCount(0);
    await expect(items.nth(1).getByRole("link", { name: "Open hello" })).toHaveAttribute("href", "/apps/hello");
  });

  test("dead, restarting and paused apps are named with their next step", async ({ page }) => {
    await mode(page, "state=worker:dead&state=hello:restarting&previous=0");
    await login(page);
    expect(await attentionKinds(page)).toEqual(["dead", "restarting"]);
    const items = page.getByTestId("attention-list").locator(":scope > li");
    await expect(items.first()).toContainText("worker is dead");
    await expect(items.nth(1)).toContainText("hello keeps restarting");
    await expect(items.nth(1).getByRole("link", { name: "Open hello logs" })).toHaveAttribute("href", "/apps/hello#logs");
  });

  test("nothing to do says so; partial data never claims it", async ({ page }) => {
    await mode(page, "previous=0&state=worker:running");
    await login(page);
    await expect(page.getByTestId("attention-list")).toHaveCount(0);
    await expect(page.getByTestId("attention")).toContainText("Nothing needs attention. All 2 applications are running and routes are in sync.");
    await expect(page.getByTestId("strip-apps").locator("dd")).toHaveText("2 applications · 2 running · 0 not running");
    await scanBothSchemes(page, "overview nothing-to-do");

    await mode(page, "proxy=down");
    await page.reload();
    const attention = page.getByTestId("attention");
    await expect(attention).toContainText("Proxy status unavailable: proxy status failed");
    await expect(attention).not.toContainText("Nothing needs attention");
  });

  test("controller down: one alert, dashes in the strip, no other items", async ({ page }) => {
    await login(page);
    await mode(page, "health=down");
    await page.reload();
    const main = page.locator("main");
    await expect(main.getByRole("alert")).toHaveCount(1);
    await expect(main.getByRole("alert")).toContainText("The controller is unreachable");
    await expect(page.getByTestId("controller-status")).toHaveText("Controller unreachable");
    for (const cell of ["strip-proxy", "strip-apps"]) {
      await expect(page.getByTestId(cell)).toContainText("—");
      await expect(page.getByTestId(cell)).toContainText("unavailable");
    }
    expect(await attentionKinds(page)).toEqual(["controller"]);
    await expect(page.getByTestId("attention").getByRole("heading", { level: 2 })).toHaveText("Needs attention (1)");
  });

  test("a skipped route names its app and reason", async ({ page }) => {
    await mode(page, "skipped=duplicate hostname");
    await login(page);
    const item = page.getByTestId("attention-list").locator('[data-attention="skipped"]');
    await expect(item).toContainText("1 app has no route");
    await expect(item).toContainText("hello: Another container claims the same hostname");
    await expect(page.getByTestId("proxy-skipped")).toContainText("hello: Another container claims the same hostname");
  });

  test("compact applications list footer names the total current app count", async ({ page }) => {
    await login(page);
    await expect(page.getByTestId("overview-apps").getByRole("link", { name: "View all 2 applications" })).toHaveAttribute("href", "/apps");
  });
});

test.describe("proxy card", () => {
  for (const c of PROXY_CLASSES) {
    test(`${c.cls}: title and next step verbatim; axe clean in both schemes`, async ({ page }) => {
      await mode(page, `proxy=${c.cls}&failures=3`);
      await login(page);
      const card = page.getByTestId("proxy-card");
      await expect(card).toHaveAttribute("data-status", "destructive");
      await expect(page.getByTestId("proxy-title")).toHaveText(c.title);
      await expect(page.getByTestId("proxy-next")).toHaveText(c.next);
      await expect(page.getByTestId("proxy-failures")).toContainText("Failed 3 times in a row. Last success");
      await expect(card).toContainText("Status is kept in memory and resets when the controller restarts.");
      // Commands are code with a copy button.
      await expect(page.getByTestId("proxy-next").locator("code").first()).toBeVisible();
      const commands = await page.getByTestId("proxy-next").locator("code").allTextContents();
      for (const cmd of commands) {
        await expect(page.getByTestId("proxy-commands").getByRole("button", { name: `Copy command: ${cmd}`, exact: true })).toBeVisible();
      }
      expect(await page.locator("main").textContent()).not.toContain("rm -f");
      await scanBothSchemes(page, `overview ${c.cls}`);
    });
  }

  test("timeout is a warning below 3 failures and destructive from 3", async ({ page }) => {
    await mode(page, "proxy=timeout&failures=1");
    await login(page);
    await expect(page.getByTestId("proxy-card")).toHaveAttribute("data-status", "warning");
    await expect(page.getByTestId("proxy-status")).toHaveText("sync failing, retrying");
    await mode(page, "proxy=timeout&failures=3");
    await page.reload();
    await expect(page.getByTestId("proxy-card")).toHaveAttribute("data-status", "destructive");
    await expect(page.getByTestId("proxy-status")).toHaveText("degraded");
  });

  test("no success since start, trigger label, syncing and pending states", async ({ page }) => {
    await mode(page, "proxy=sync_failed&failures=2&success=null&trigger=deploy&syncing=1");
    await login(page);
    const card = page.getByTestId("proxy-card");
    await expect(page.getByTestId("proxy-failures")).toHaveText("Failed 2 times in a row. No successful sync since the controller started.");
    await expect(card).toContainText(/Last attempt .* UTC, after deploy\./);
    await expect(card.locator('[data-status="info"]')).toHaveText("syncing");

    await mode(page, "attempt=null");
    await page.reload();
    await expect(page.getByTestId("proxy-status")).toHaveText("pending first sync");
    await expect(page.getByTestId("proxy-title")).toHaveText("Waiting for the first sync");
    await expect(page.getByTestId("attention-list").locator('[data-attention="proxy"]')).toHaveCount(0);
  });
});

test.describe("readiness copy", () => {
  const startWith = (page: Page, reason: string) =>
    page.route("**/api/apps/worker/start", (route) =>
      route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ status: "running", container_id: "w", proxy_sync: "deferred", readiness: "not_ready", readiness_reason: reason }),
      }),
    );

  test("a known reason has a short badge, meaning and next step", async ({ page }) => {
    await login(page);
    await page.goto("/apps/worker");
    await startWith(page, "oom_killed");
    await page.getByTestId("app-actions").getByRole("button", { name: "Start", exact: true }).click();
    const result = page.getByTestId("action-result");
    await expect(result.getByTestId("result-readiness")).toHaveText("not ready · out of memory");
    await expect(result).toContainText("It was killed for exceeding its memory limit. Redeploy with more Memory (MiB).");
    await expect(result).toContainText("Routes update at the next sync, within 30 seconds.");
  });

  test("an unknown reason falls back to the raw value", async ({ page }) => {
    await login(page);
    await page.goto("/apps/worker");
    await startWith(page, "x");
    await page.getByTestId("app-actions").getByRole("button", { name: "Start", exact: true }).click();
    await expect(page.getByTestId("result-readiness")).toHaveText("not ready · x");
  });

  test("redeploy success with not_ready gives meaning, next step and the report-not-gate note once", async ({ page }) => {
    await login(page);
    const lines = [
      { type: "progress", stage: "redeploy", message: "Redeploying application: worker" },
      { type: "progress", stage: "image", message: "Checking image: busybox:1.38" },
      { type: "progress", stage: "proxy", message: "Proxy routes synchronized" },
      { type: "success", stage: "redeploy", message: "Application redeployed successfully", container_id: "f".repeat(64), readiness: "not_ready", readiness_reason: "oom_killed" },
    ];
    await page.route("**/api/redeploy/stream", (route) =>
      route.fulfill({ status: 200, contentType: "application/x-ndjson", body: lines.map((l) => JSON.stringify(l)).join("\n") + "\n" }),
    );
    await page.goto("/apps/worker/redeploy");
    await page.getByLabel("Host port").fill("8282");
    await page.getByLabel("Container port").fill("80");
    await page.getByLabel("Memory (MiB)").fill("256");
    await page.getByLabel("CPUs").fill("0.5");
    await page.getByRole("button", { name: "Redeploy worker", exact: true }).click();
    const outcome = page.getByTestId("redeploy-outcome");
    await expect(outcome).toHaveAttribute("data-outcome", "success");
    await expect(outcome.getByTestId("outcome-readiness")).toHaveText("not ready · out of memory");
    await expect(outcome).toContainText("It was killed for exceeding its memory limit. Redeploy with more Memory (MiB). worker is deployed; readiness is a report, not a gate.");
    await expect(outcome.getByText(/worker is deployed; readiness is a report, not a gate\./)).toHaveCount(1);
  });
});

test.describe("log toggles", () => {
  test("aria-pressed and the check icon follow each other; off state is axe clean", async ({ page }) => {
    await login(page);
    await page.goto("/apps/hello");
    const toolbar = page.getByRole("toolbar", { name: "Log display" });
    for (const colorScheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme });
      await page.reload();
      for (const name of ["Follow", "Wrap", "Timestamps"]) {
        const toggle = toolbar.getByRole("button", { name, exact: true });
        await expect(toggle).toHaveAttribute("aria-pressed", "true");
        await expect(toggle.locator('svg[data-icon="check"]')).toHaveCount(1);
        await toggle.click();
        await expect(toggle).toHaveAttribute("aria-pressed", "false");
        await expect(toggle.locator('svg[data-icon="check"]')).toHaveCount(0);
      }
      // Let the short color transition finish before sampling contrast.
      await page.mouse.move(0, 0);
      await page.waitForTimeout(300);
      await expectNoViolations(page, `log toggles off (${colorScheme})`);
    }
    const wrap = toolbar.getByRole("button", { name: "Wrap", exact: true });
    await wrap.click();
    await expect(wrap).toHaveAttribute("aria-pressed", "true");
    await expect(wrap.locator('svg[data-icon="check"]')).toHaveCount(1);
  });

  test("forced colors: toggle state and the mark stay visible", async ({ page, browserName }) => {
    test.skip(browserName !== "chromium", "forced-colors emulation is Chromium-only");
    await page.emulateMedia({ forcedColors: "active" });
    await login(page);
    await page.goto("/apps/hello");
    await expect(page.getByRole("button", { name: "Follow", exact: true }).locator('svg[data-icon="check"]')).toBeVisible();
    const mark = page.locator("header svg[data-atlas-mark]");
    await expect(mark).toBeVisible();
    expect(await mark.evaluate((el) => getComputedStyle(el).stroke)).not.toBe("none");
  });

  test.describe("390px", () => {
    test.use({ viewport: { width: 390, height: 844 } });
    test("row 1 holds the three toggles on one line; Pause is on row 2", async ({ page }) => {
      await login(page);
      await page.goto("/apps/hello");
      await expect(page.getByTestId("logs")).toContainText("listening on :80");
      const box = async (name: string) => {
        const b = await page.getByRole("toolbar", { name: "Log display" }).getByRole("button", { name, exact: true }).boundingBox();
        if (!b) throw new Error(`${name} toggle is not visible`);
        return b;
      };
      const follow = await box("Follow");
      const wrap = await box("Wrap");
      const timestamps = await box("Timestamps");
      const pause = await box("Pause");
      expect(Math.abs(wrap.y - follow.y)).toBeLessThan(2);
      expect(Math.abs(timestamps.y - follow.y)).toBeLessThan(2);
      expect(timestamps.x + timestamps.width).toBeLessThanOrEqual(390);
      expect(pause.y).toBeGreaterThanOrEqual(follow.y + follow.height - 1);
    });
  });
});

test.describe("deploy feedback", () => {
  test("before submit the progress column previews the stages; the summary repeats the input", async ({ page }) => {
    await login(page);
    await page.goto("/deploy");
    const rows = page.getByTestId("stream-events").locator(":scope > li");
    await expect(rows).toHaveCount(5);
    expect(await rows.evaluateAll((els) => els.map((e) => e.getAttribute("data-state")))).toEqual(Array(5).fill("pending"));
    await expect(page.getByTestId("stage-preview")).toContainText("What happens when you deploy");
    await page.getByLabel("Name").fill("shop");
    await page.getByLabel("Image").fill("nginx:1.30-alpine");
    await page.getByLabel("Host port").fill("8081");
    await expect(page.getByTestId("submit-summary")).toHaveText("Deploys shop from nginx:1.30-alpine, host port 8081.");
  });

  test("redeploy previews its own stages", async ({ page }) => {
    await login(page);
    await page.goto("/apps/worker/redeploy");
    await expect(page.getByTestId("stage-preview")).toContainText("What happens when you redeploy");
    await expect(page.getByTestId("stream-events").locator(":scope > li").first()).toHaveAttribute("data-stage", "redeploy");
  });

  test.describe("390px", () => {
    test.use({ viewport: { width: 390, height: 844 } });
    test("after submit the Progress heading is focused and in view", async ({ page }) => {
      await login(page);
      await page.goto("/deploy");
      await page.getByLabel("Name").fill("slowshop");
      await page.getByLabel("Image").fill("slow:latest");
      await page.getByLabel("Host port").fill("8181");
      await page.getByRole("button", { name: "Deploy", exact: true }).click();
      const heading = page.getByTestId("progress-heading");
      await expect(heading).toBeFocused();
      await expect(heading).toBeInViewport();
      await expect(page.getByTestId("stream-success")).toBeVisible({ timeout: 15_000 });
    });
  });
});

test.describe("app detail", () => {
  test("mono title, destructive Stop text, Docker status in the status row, logs anchor", async ({ page }) => {
    await login(page);
    await page.goto("/apps/hello");
    const h1 = page.getByRole("heading", { level: 1 });
    expect(await h1.evaluate((el) => getComputedStyle(el).fontFamily)).toMatch(/monospace|ui-monospace/);
    const stop = page.getByTestId("app-actions").getByRole("button", { name: "Stop", exact: true });
    const [color, expected] = await stop.evaluate((el) => {
      const probe = document.createElement("span");
      probe.style.color = "var(--destructive-foreground)";
      document.body.append(probe);
      const want = getComputedStyle(probe).color;
      probe.remove();
      return [getComputedStyle(el).color, want];
    });
    expect(color).toBe(expected);
    await expect(page.getByTestId("docker-status")).toHaveText("Up 5 minutes");
    await expect(page.locator("#logs")).toContainText("Logs");
    // Actions in order: Redeploy, Restart, Stop.
    const labels = await page.getByTestId("app-actions").locator("a, button").allTextContents();
    expect(labels.map((l) => l.trim())).toEqual(["Redeploy", "Restart", "Stop"]);
  });
});

test.describe("identity and keyboard", () => {
  test("header mark, wordmark name and the 2px accent rule", async ({ page }) => {
    await login(page);
    const header = page.locator("header");
    const mark = header.locator("svg[data-atlas-mark]");
    await expect(mark).toHaveAttribute("aria-hidden", "true");
    await expect(header.getByRole("link", { name: "atlas", exact: true })).toBeVisible();
    expect(await header.evaluate((el) => getComputedStyle(el).borderTopWidth)).toBe("2px");
    await expect(page).toHaveTitle(/^Overview · Atlas$/);
  });

  test("tab order from load: skip link, home, nav, Sign out, then the attention links", async ({ page }) => {
    await login(page);
    await page.goto("/");
    await expect(page.getByTestId("attention-list")).toBeVisible();
    const nav = page.getByRole("navigation", { name: "Main" });
    const expected = [
      page.getByRole("link", { name: "Skip to content" }),
      page.locator("header").getByRole("link", { name: "atlas", exact: true }),
      nav.getByRole("link", { name: "Overview" }),
      nav.getByRole("link", { name: "Applications" }),
      nav.getByRole("link", { name: "Deploy" }),
      page.getByRole("button", { name: "Sign out" }),
      page.getByTestId("attention-list").getByRole("link", { name: "Open hello" }),
      page.getByTestId("attention-list").getByRole("link", { name: "Open worker" }),
    ];
    for (const target of expected) {
      await page.keyboard.press("Tab");
      await expect(target).toBeFocused();
    }
    const positive = await page.evaluate(() => [...document.querySelectorAll("[tabindex]")].filter((e) => Number(e.getAttribute("tabindex")) > 0).length);
    expect(positive).toBe(0);
  });
});

test.describe("reflow", () => {
  for (const width of [360, 640]) {
    test.describe(`${width}px`, () => {
      // 640 CSS px is 1280px at 200% zoom.
      test.use({ viewport: { width, height: 800 } });
      test("no horizontal page scroll on the changed pages", async ({ page }) => {
        await mode(page, "proxy=proxy_unmanaged&failures=4&skipped=duplicate hostname");
        await login(page);
        expect(await noHorizontalScroll(page), "overview").toBe(true);
        for (const path of ["/apps", "/apps/hello", "/apps/hello_previous", "/deploy", "/apps/worker/redeploy"]) {
          await page.goto(path);
          await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
          expect(await noHorizontalScroll(page), path).toBe(true);
        }
      });
    });
  }
});
