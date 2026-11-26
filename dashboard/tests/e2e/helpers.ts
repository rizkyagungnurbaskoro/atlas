import AxeBuilder from "@axe-core/playwright";
import { expect, type Page } from "@playwright/test";
import { E2E } from "./env";

// Shared E2E helpers (accessibility.spec.ts, redeploy.spec.ts).

export const TAGS = ["wcag2a", "wcag2aa", "wcag21aa", "wcag22aa"];
export const controller = (path: string) => `http://127.0.0.1:${E2E.controllerPort}${path}`;

export async function login(page: Page) {
  await page.goto("/login");
  await page.getByLabel("Password").fill(E2E.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
}

export async function expectNoViolations(page: Page, what: string) {
  // Next.js streams page metadata; scan once the title has arrived.
  await expect(page).toHaveTitle(/ · Atlas$/);
  const { violations } = await new AxeBuilder({ page }).withTags(TAGS).analyze();
  const summary = violations.map((v) => `${v.id}: ${v.help} (${v.nodes.map((n) => n.target.join(" ")).join(", ")})`);
  expect(summary, `axe violations on ${what}`).toEqual([]);
}
