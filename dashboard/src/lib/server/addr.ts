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
  // Canonical decimal only (no leading zero), like internal/appaddr.
  if (!/^[1-9][0-9]{0,4}$/.test(s)) return null;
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

// Dashboard host (cookie isolation, ADR-0012 section 4). Cookies ignore
// the port, so a cookie set on 127.0.0.1 or localhost also reaches
// every app's host_port there. Atlas publishes apps on 127.0.0.1 only
// (internal/docker), never on ::1, so the default dashboard host is the
// IPv6 loopback literal [::1]: no app can serve a page on that host, on
// any port, so no app page can ever be same-site with the dashboard.
//
// Fallback for hosts without IPv6 loopback: a name under .localhost that
// contains "_" (app hostnames cannot). Weaker: an app can navigate the
// browser to <name>:<its host_port> and then read the cookie from a
// same-site request (second hop), so it is opt-in and warned about.

export const DEFAULT_DASHBOARD_HOST = "[::1]";
const NAME_HOST_PATTERN = /^(?=[a-z0-9_-]{1,63}\.)[a-z0-9-]*_[a-z0-9_-]*\.localhost$/;

export function validDashboardHost(name: string): boolean {
  return name === "[::1]" || NAME_HOST_PATTERN.test(name);
}

export function isNameDashboardHost(name: string): boolean {
  return name !== "[::1]";
}

/** The configured dashboard host (no port). Throws AddrError if invalid. */
export function dashboardHost(env: Record<string, string | undefined> = process.env): string {
  const v = env.ATLAS_DASHBOARD_HOST ?? DEFAULT_DASHBOARD_HOST;
  if (!validDashboardHost(v)) {
    throw new AddrError("dashboard host must be [::1], or one label containing _ followed by .localhost");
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
