import { expect, test, type Page } from "@playwright/test";
import { E2E } from "./env";

async function loginAt(page: Page, base: string) {
  await page.goto(`${base}/login`);
  await page.getByLabel("Password").fill(E2E.password);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("heading", { name: "Overview" })).toBeVisible();
}

// The fake controller is shared by every spec: leave it as found.
const reset = async ({ request }: { request: import("@playwright/test").APIRequestContext }) => {
  await request.get(`http://127.0.0.1:${E2E.controllerPort}/__mode?down=0&reset=1`);
};
test.beforeEach(reset);
test.afterEach(reset);

test("default configuration: links to <name>.localhost:8080", async ({ page }) => {
  await loginAt(page, E2E.baseURL);
  await page.goto(`${E2E.baseURL}/apps/hello`);
  const link = page.getByTestId("app-url").getByRole("link");
  await expect(link).toHaveAttribute("href", "http://hello.localhost:8080");
  await expect(link).toHaveAttribute("target", "_blank");
  await expect(link).toHaveAttribute("rel", "noopener noreferrer");
  await page.goto(`${E2E.baseURL}/deploy`);
  await expect(page.getByText("Routed at <name>.localhost:8080")).toBeVisible();
});

test("a stopped app's link says it is not running; a previous version gets no link", async ({ page }) => {
  await loginAt(page, E2E.baseURL);
  await page.goto(`${E2E.baseURL}/apps/worker`);
  await expect(page.getByTestId("app-url")).toContainText("not running");
  await page.goto(`${E2E.baseURL}/apps/hello_previous`);
  await expect(page.getByTestId("app-detail").or(page.getByRole("heading", { name: "hello_previous" })).first()).toBeVisible();
  await expect(page.getByTestId("app-url")).toHaveCount(0);
});

test("custom configuration: base domain and proxy port 80 (no port in the URL)", async ({ page }) => {
  await loginAt(page, E2E.customBaseURL);
  await page.goto(`${E2E.customBaseURL}/apps/hello`);
  await expect(page.getByTestId("app-url").getByRole("link")).toHaveAttribute("href", "http://hello.apps.test");
  await page.goto(`${E2E.customBaseURL}/deploy`);
  await expect(page.getByText("Routed at <name>.apps.test", { exact: true })).toBeVisible();
});

test("the deploy success view links to the routed URL", async ({ page }) => {
  await loginAt(page, E2E.customBaseURL);
  await page.goto(`${E2E.customBaseURL}/deploy`);
  await page.getByLabel("Name").fill("shop");
  await page.getByLabel("Image").fill("nginx:1.30-alpine");
  await page.getByLabel("Host port").fill("8181");
  await page.getByRole("button", { name: "Deploy", exact: true }).click();
  await expect(page.getByTestId("app-url").getByRole("link")).toHaveAttribute("href", "http://shop.apps.test");
});
