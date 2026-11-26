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
  if (!/^[1-9][0-9]{0,4}$/.test(port) || Number(port) > 65535) return null;
  const h = host.toLowerCase();
  if (h === "127.0.0.1" || h === "localhost") return { host: "127.0.0.1", port };
  if (h === "::1") return { host: "::1", port };
  return null;
}

const addr = parseListenAddr(process.env.ATLAS_DASHBOARD_ADDR ?? "[::1]:3000");
if (!addr) {
  console.error(
    "atlas-dashboard: invalid ATLAS_DASHBOARD_ADDR: must be a loopback host:port (127.0.0.1, [::1] or localhost)",
  );
  process.exit(1);
}

// Same rules as src/lib/server/addr.ts (ADR-0012 section 4). The
// default [::1] keeps the session cookie on a host no app can serve.
const dashboardHost = process.env.ATLAS_DASHBOARD_HOST ?? "[::1]";
const nameHost = /^(?=[a-z0-9_-]{1,63}\.)[a-z0-9-]*_[a-z0-9_-]*\.localhost$/.test(dashboardHost);
if (dashboardHost !== "[::1]" && !nameHost) {
  console.error("atlas-dashboard: invalid ATLAS_DASHBOARD_HOST: must be [::1], or one label containing _ followed by .localhost");
  process.exit(1);
}
if (dashboardHost === "[::1]" && addr.host !== "::1") {
  console.error("atlas-dashboard: ATLAS_DASHBOARD_HOST=[::1] needs ATLAS_DASHBOARD_ADDR on [::1] (the default is [::1]:3000)");
  process.exit(1);
}
if (nameHost) {
  console.error(
    `atlas-dashboard: WARNING: ATLAS_DASHBOARD_HOST=${dashboardHost} isolates the session cookie less well than [::1]: an app can navigate the browser to that name on its own port and read the cookie (docs/dashboard.md)`,
  );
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
console.log(`atlas-dashboard: open http://${dashboardHost}:${addr.port}/ in Chromium or Firefox`);
await import(pathToFileURL(server).href);
