import { defineConfig, devices } from "@playwright/test";
import { REAL } from "./tests/e2e-real/env";

// Dashboard E2E against the REAL atlas-controller and Docker. Never run
// it directly: scripts/dashboard-e2e-test.sh guards the disposable
// daemon, starts the controller and the dashboard, sets the ATLAS_E2E_*
// variables, and removes only what the run created
// (docs/testing-integration.md, "Dashboard end-to-end test").
//
// No webServer: the script owns every process. Serial and without
// retries: the specs share one app and run in order.
export default defineConfig({
  testDir: "tests/e2e-real",
  fullyParallel: false,
  workers: 1,
  retries: 0,
  forbidOnly: !!process.env.CI,
  timeout: 180_000,
  expect: { timeout: 30_000 },
  globalTimeout: 540_000,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: { baseURL: REAL.baseURL, trace: "off" /* traces would record the per-run password */, actionTimeout: 30_000 },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
});
