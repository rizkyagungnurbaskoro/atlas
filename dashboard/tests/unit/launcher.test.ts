import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const script = fileURLToPath(new URL("../../scripts/start.mjs", import.meta.url));
const run = (env: Record<string, string>) =>
  spawnSync(process.execPath, [script], { env: { PATH: process.env.PATH ?? "", NODE_ENV: "test", ...env }, encoding: "utf8", timeout: 10_000 });

describe("scripts/start.mjs", () => {
  it.each(["0.0.0.0:3000", "192.168.1.5:3000", "[::]:3000", "127.0.0.1", "example.com:3000", "127.0.0.1:0", "[::1]:03000"])("refuses ATLAS_DASHBOARD_ADDR=%s", (addr) => {
    const r = run({ ATLAS_DASHBOARD_ADDR: addr, ATLAS_API_TOKEN: "x".repeat(64), ATLAS_DASHBOARD_PASSWORD_HASH: "x" });
    expect(r.status).toBe(1);
    expect(r.stderr).toContain("invalid ATLAS_DASHBOARD_ADDR");
  });

  it("refuses a [::1] host with an IPv4 bind, and an invalid host", () => {
    const base = { ATLAS_API_TOKEN: "x".repeat(64), ATLAS_DASHBOARD_PASSWORD_HASH: "x" };
    const mismatch = run({ ...base, ATLAS_DASHBOARD_ADDR: "127.0.0.1:3999" });
    expect(mismatch.status).toBe(1);
    expect(mismatch.stderr).toContain("needs ATLAS_DASHBOARD_ADDR on [::1]");
    const bad = run({ ...base, ATLAS_DASHBOARD_ADDR: "127.0.0.1:3999", ATLAS_DASHBOARD_HOST: "dashboard.localhost" });
    expect(bad.status).toBe(1);
    expect(bad.stderr).toContain("invalid ATLAS_DASHBOARD_HOST");
  });

  it("refuses to start without the password hash or token", () => {
    const r = run({ ATLAS_DASHBOARD_ADDR: "[::1]:3999" });
    expect(r.status).toBe(1);
    expect(r.stderr).toContain("ATLAS_DASHBOARD_PASSWORD_HASH and ATLAS_API_TOKEN not set");
  });
});
