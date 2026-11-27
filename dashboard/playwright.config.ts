import { defineConfig, devices } from "@playwright/test";
import { E2E } from "./tests/e2e/env";

export default defineConfig({
  testDir: "tests/e2e",
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: { baseURL: E2E.baseURL, trace: "retain-on-failure" },
  projects: process.env.E2E_WEBKIT ? [{ name: "webkit", use: { ...devices["Desktop Safari"] } }] : [
    { name: "chromium", use: { ...devices["Desktop Chrome"] } },
    { name: "firefox", use: { ...devices["Desktop Firefox"] } },
  ],
  webServer: [
    {
      command: "node tests/e2e/fake-controller.mjs",
      url: undefined,
      port: E2E.controllerPort,
      env: { ATLAS_API_TOKEN: E2E.token, FAKE_CONTROLLER_PORT: String(E2E.controllerPort) },
      reuseExistingServer: false,
    },
    {
      command: "node scripts/start.mjs",
      url: `${E2E.baseURL}/login`,
      env: {
        ATLAS_DASHBOARD_ADDR: `[::1]:${E2E.dashboardPort}`,
        ATLAS_CONTROLLER_URL: `http://127.0.0.1:${E2E.controllerPort}`,
        ATLAS_API_TOKEN: E2E.token,
        ATLAS_DASHBOARD_PASSWORD_HASH: E2E.passwordHash,
      },
      reuseExistingServer: false,
      timeout: 60_000,
    },
    {
      command: "node scripts/start.mjs",
      url: `${E2E.customBaseURL}/login`,
      env: {
        ATLAS_DASHBOARD_ADDR: `[::1]:${E2E.customPort}`,
        ATLAS_CONTROLLER_URL: `http://127.0.0.1:${E2E.controllerPort}`,
        ATLAS_API_TOKEN: E2E.token,
        ATLAS_DASHBOARD_PASSWORD_HASH: E2E.passwordHash,
        ATLAS_BASE_DOMAIN: "apps.test",
        ATLAS_PROXY_ADDR: "127.0.0.1:80",
      },
      reuseExistingServer: false,
      timeout: 60_000,
    },
  ],
});
