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

/**
 * Reports whether a request Host header names loopback (any case, any
 * valid port, or none). Port-agnostic so SSH tunnels on other local
 * ports work; mirrors cmd/controller isLocalHost.
 */
export function isLoopbackHostHeader(host: string | null): boolean {
  if (!host) return false;
  let name = host;
  let port: string | null = null;
  if (host.startsWith("[")) {
    const end = host.indexOf("]");
    if (end < 0) return false;
    name = host.slice(0, end + 1);
    const rest = host.slice(end + 1);
    if (rest !== "") {
      if (rest[0] !== ":") return false;
      port = rest.slice(1);
    }
  } else {
    const i = host.indexOf(":");
    if (i >= 0) {
      name = host.slice(0, i);
      port = host.slice(i + 1);
    }
  }
  if (port !== null && parsePort(port) === null) return false;
  const lower = name.toLowerCase();
  return lower === "localhost" || lower === "127.0.0.1" || lower === "[::1]";
}
