import type { AppAddressing } from "@/lib/appurl";

// Application addresses, ported from internal/appaddr (ADR-0007) so the
// dashboard shows the same URL the CLI prints. The dashboard reads the
// same variables as the controller and the CLI; the controller's values
// decide routing, these only build links. Errors never echo the value.

export const DEFAULT_BASE_DOMAIN = "localhost";
export const DEFAULT_PROXY_ADDR = "127.0.0.1:8080";
const MAX_BASE_DOMAIN_LEN = 212;
const MAX_LABEL_LEN = 63;
const RESERVED_LABEL = "invalid";

export type { AppAddressing };

export class AppAddrError extends Error {}

// asciiLower in internal/appaddr: only A-Z change, never other scripts.
function asciiLower(s: string): string {
  return s.replace(/[A-Z]/g, (c) => String.fromCharCode(c.charCodeAt(0) + 32));
}

/** validateBaseDomain in internal/appaddr. Returns an error message or null. */
export function baseDomainError(base: string): string | null {
  if (base === "") return "must not be empty";
  if (!/^[a-z0-9.-]+$/.test(base)) return "use lowercase letters, digits, hyphens and dots";
  const labels = base.split(".");
  if (labels.some((l) => l === "")) return "use lowercase letters, digits, hyphens and dots";
  if (labels.some((l) => l.length > MAX_LABEL_LEN || l.startsWith("-") || l.endsWith("-"))) {
    return "each label must be 1-63 characters and must not start or end with a hyphen";
  }
  if (base.length > MAX_BASE_DOMAIN_LEN) return `must be at most ${MAX_BASE_DOMAIN_LEN} characters`;
  const last = labels[labels.length - 1]!;
  // An IP address, or a last label without a letter, is not a domain.
  if (!/[a-z]/.test(last)) return "must be a domain name, not an IP address";
  if (last === RESERVED_LABEL) return 'must not end in ".invalid"';
  return null;
}

function canonicalPort(port: string): number | null {
  if (!/^[1-9][0-9]{0,4}$/.test(port)) return null;
  const n = Number(port);
  return n <= 65535 ? n : null;
}

/** parseProxyAddr in internal/appaddr: a loopback host:port; returns the port. */
export function proxyPort(value: string): number {
  let host: string;
  let port: string;
  let bracketed = false;
  if (value.startsWith("[")) {
    const end = value.indexOf("]");
    if (end < 0 || value[end + 1] !== ":") throw new AppAddrError("must be host:port");
    host = value.slice(1, end);
    port = value.slice(end + 2);
    bracketed = true;
  } else {
    const i = value.lastIndexOf(":");
    if (i <= 0 || value.indexOf(":") !== i) throw new AppAddrError("must be host:port");
    host = value.slice(0, i);
    port = value.slice(i + 1);
  }
  const h = asciiLower(host);
  const ok = ((h === "127.0.0.1" || h === "localhost") && !bracketed) || (h === "::1" && bracketed);
  if (!ok) throw new AppAddrError("host must be 127.0.0.1, localhost or [::1]");
  const p = canonicalPort(port);
  if (p === null) throw new AppAddrError("port must be 1-65535 without leading zeros");
  return p;
}

export function loadAppAddressing(env: Record<string, string | undefined>): AppAddressing {
  const base = env.ATLAS_BASE_DOMAIN ?? DEFAULT_BASE_DOMAIN;
  const err = baseDomainError(base);
  if (err) throw new AppAddrError(`invalid ATLAS_BASE_DOMAIN: ${err}`);
  let port: number;
  try {
    port = proxyPort(env.ATLAS_PROXY_ADDR ?? DEFAULT_PROXY_ADDR);
  } catch (e) {
    throw new AppAddrError(`invalid ATLAS_PROXY_ADDR: ${e instanceof Error ? e.message : "unparseable"}`);
  }
  return { baseDomain: base, proxyPort: port };
}

export { appURL } from "@/lib/appurl";
