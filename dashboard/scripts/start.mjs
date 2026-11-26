#!/usr/bin/env node
// Production launcher. Validates ATLAS_DASHBOARD_ADDR (loopback only,
// default 127.0.0.1:3000), then runs the standalone Next.js server bound
// to that address. `next start` is not used: it binds every interface.
import { existsSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

export function parseListenAddr(value) {
  let host;
  let port;
  if (value.startsWith("[")) {
    const end = value.indexOf("]");
    if (end < 0 || value[end + 1] !== ":") return null;
    host = value.slice(1, end);
    port = value.slice(end + 2);
  } else {
    const i = value.lastIndexOf(":");
    if (i <= 0 || value.indexOf(":") !== i) return null;
    host = value.slice(0, i);
    port = value.slice(i + 1);
  }
  if (!/^[0-9]{1,5}$/.test(port) || Number(port) < 1 || Number(port) > 65535) return null;
  const h = host.toLowerCase();
  if (h === "127.0.0.1" || h === "localhost") return { host: "127.0.0.1", port };
  if (h === "::1") return { host: "::1", port };
  return null;
}

const addr = parseListenAddr(process.env.ATLAS_DASHBOARD_ADDR ?? "127.0.0.1:3000");
if (!addr) {
  console.error(
    "atlas-dashboard: invalid ATLAS_DASHBOARD_ADDR: must be a loopback host:port (127.0.0.1, [::1] or localhost)",
  );
  process.exit(1);
}

// Same rule as src/lib/server/addr.ts validDashboardHost.
const dashboardHost = process.env.ATLAS_DASHBOARD_HOST ?? "atlas_dashboard.localhost";
if (!/^(?=[a-z0-9_-]{1,63}\.)[a-z0-9-]*_[a-z0-9_-]*\.localhost$/.test(dashboardHost)) {
  console.error(
    "atlas-dashboard: invalid ATLAS_DASHBOARD_HOST: must be one label containing _ followed by .localhost, for example atlas_dashboard.localhost",
  );
  process.exit(1);
}

// Presence checks before the server binds. The full validation (formats,
// loopback controller URL) runs again in src/startup-check.ts.
const missing = [];
if (!process.env.ATLAS_DASHBOARD_PASSWORD_HASH) missing.push("ATLAS_DASHBOARD_PASSWORD_HASH");
if (!process.env.ATLAS_API_TOKEN && process.env.ATLAS_API_AUTH !== "disabled") missing.push("ATLAS_API_TOKEN");
if (missing.length > 0) {
  console.error(`atlas-dashboard: configuration error: ${missing.join(" and ")} not set`);
  process.exit(1);
}

const here = dirname(fileURLToPath(import.meta.url));
// Works from the source tree (dashboard/scripts/start.mjs, after npm run
// build) and from a packaged directory: the contents of .next/standalone
// with this script copied to <dir>/scripts/start.mjs, so <dir>/server.js
// is one level up (docs/dashboard.md, Packaging).
const candidates = [join(here, "..", ".next", "standalone", "server.js"), join(here, "..", "server.js")];
const server = candidates.find((p) => existsSync(p));
if (!server) {
  console.error("atlas-dashboard: standalone server not found; run npm run build first");
  process.exit(1);
}

process.env.HOSTNAME = addr.host;
process.env.PORT = addr.port;
process.env.NODE_ENV = "production";
process.env.NEXT_TELEMETRY_DISABLED = "1";
console.log(`atlas-dashboard: open http://${dashboardHost}:${addr.port}/ (Chromium or Firefox)`);
await import(pathToFileURL(server).href);
