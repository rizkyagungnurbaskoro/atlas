// Loopback address rules shared by the dashboard listener and the
// controller URL. They mirror internal/controladdr (ADR-0006): only
// 127.0.0.1, [::1] and localhost (normalized to 127.0.0.1), with an
// explicit port 1-65535. Error messages never echo the rejected value.

export interface HostPort {
  host: "127.0.0.1" | "::1";
  port: number;
}

export class AddrError extends Error {}

function parsePort(s: string): number | null {
  if (!/^[0-9]{1,5}$/.test(s)) return null;
  const n = Number(s);
  return n >= 1 && n <= 65535 ? n : null;
}

/** Parses "host:port" for a listener. */
export function parseListenAddr(value: string): HostPort {
  let host: string;
  let port: string;
  if (value.startsWith("[")) {
    const end = value.indexOf("]");
    if (end < 0 || value[end + 1] !== ":") throw new AddrError("address must be host:port");
    host = value.slice(1, end);
    port = value.slice(end + 2);
  } else {
    const i = value.lastIndexOf(":");
    if (i <= 0 || value.indexOf(":") !== i) throw new AddrError("address must be host:port");
    host = value.slice(0, i);
    port = value.slice(i + 1);
  }
  const p = parsePort(port);
  if (p === null) throw new AddrError("port must be 1-65535");
  switch (host.toLowerCase()) {
    case "127.0.0.1":
    case "localhost":
      return { host: "127.0.0.1", port: p };
    case "::1":
      return { host: "::1", port: p };
    default:
      throw new AddrError("host must be loopback: 127.0.0.1, [::1] or localhost");
  }
}

/**
 * Parses the controller URL: http://host:port with nothing else (no
 * credentials, path, query or fragment). Returns the normalized origin.
 */
export function parseControllerURL(value: string): HostPort & { origin: string } {
  const m = /^http:\/\/([^/?#@]+)\/?$/.exec(value);
  if (!m || m[1] === undefined) {
    throw new AddrError("controller URL must be http://<loopback host>:<port>");
  }
  const hp = parseListenAddr(m[1]);
  const origin = hp.host === "::1" ? `http://[::1]:${hp.port}` : `http://127.0.0.1:${hp.port}`;
  return { ...hp, origin };
}

// Dashboard hostname (cookie isolation). Cookies ignore the port, so a
// session cookie set on 127.0.0.1 or localhost would also be sent to
// every app port on that host. The dashboard therefore serves pages and
// API only on its own name under .localhost, which Chromium and Firefox
// resolve to loopback. The name must contain "_": app hostnames and
// base domains use only a-z, 0-9, "-" and ".", so no app can ever share
// the dashboard's host or site (internal/appaddr).

export const DEFAULT_DASHBOARD_HOST = "atlas_dashboard.localhost";
const DASHBOARD_HOST_PATTERN = /^(?=[a-z0-9_-]{1,63}\.)[a-z0-9-]*_[a-z0-9_-]*\.localhost$/;

export function validDashboardHost(name: string): boolean {
  return DASHBOARD_HOST_PATTERN.test(name);
}

/** The configured dashboard host name (no port). Throws AddrError if invalid. */
export function dashboardHost(env: Record<string, string | undefined> = process.env): string {
  const v = env.ATLAS_DASHBOARD_HOST ?? DEFAULT_DASHBOARD_HOST;
  if (!validDashboardHost(v)) {
    throw new AddrError("dashboard host must be one label containing _ followed by .localhost, for example atlas_dashboard.localhost");
  }
  return v;
}

/** Splits a Host header into name and optional port; null if malformed. */
function splitHost(host: string): { name: string; port: string | null } | null {
  if (host.startsWith("[")) {
    const end = host.indexOf("]");
    if (end < 0) return null;
    const rest = host.slice(end + 1);
    if (rest !== "" && rest[0] !== ":") return null;
    return { name: host.slice(0, end + 1), port: rest === "" ? null : rest.slice(1) };
  }
  const i = host.indexOf(":");
  return i < 0 ? { name: host, port: null } : { name: host.slice(0, i), port: host.slice(i + 1) };
}

export type HostClass = "dashboard" | "loopback" | "other";

/**
 * Classifies a Host header: the dashboard's own name (any valid port),
 * a bare loopback name (redirected to the dashboard name), or anything
 * else (refused).
 */
export function classifyHost(host: string | null, expected: string): HostClass {
  if (!host) return "other";
  const parts = splitHost(host);
  if (!parts) return "other";
  if (parts.port !== null && parsePort(parts.port) === null) return "other";
  const name = parts.name.toLowerCase();
  if (name === expected) return "dashboard";
  if (name === "localhost" || name === "127.0.0.1" || name === "[::1]") return "loopback";
  return "other";
}

export function hostPort(host: string): string | null {
  return splitHost(host)?.port ?? null;
}
