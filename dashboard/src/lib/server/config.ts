import "server-only";
import { AddrError, dashboardHost, parseControllerURL } from "./addr";
import { AppAddrError, loadAppAddressing, type AppAddressing } from "./appaddr";
import { parsePasswordHash, type PasswordHash } from "./password";

export interface DashboardConfig {
  controllerOrigin: string;
  controllerHost: string;
  controllerPort: number;
  /** null only when the controller runs with ATLAS_API_AUTH=disabled. */
  apiToken: string | null;
  passwordHash: PasswordHash;
  dashboardHost: string;
  /** Base domain and proxy port, for app links only (ADR-0007). */
  addressing: AppAddressing;
}

export class ConfigError extends Error {}

const DEFAULT_CONTROLLER_URL = "http://127.0.0.1:9000";

// RFC 6750 b64token, 32-512 bytes, not trimmed (internal/apiauth).
function validToken(s: string): boolean {
  return s.length >= 32 && s.length <= 512 && /^[A-Za-z0-9\-._~+/]+=*$/.test(s);
}

/** Reads and validates configuration. Errors never echo secret values. */
export function loadConfig(env: Record<string, string | undefined> = process.env): DashboardConfig {
  let controller;
  try {
    controller = parseControllerURL(env.ATLAS_CONTROLLER_URL ?? DEFAULT_CONTROLLER_URL);
  } catch (e) {
    throw new ConfigError(`invalid ATLAS_CONTROLLER_URL: ${e instanceof AddrError ? e.message : "unparseable"}`);
  }

  const token = env.ATLAS_API_TOKEN;
  const authMode = env.ATLAS_API_AUTH;
  let apiToken: string | null;
  if (authMode !== undefined && authMode !== "disabled") {
    throw new ConfigError("invalid ATLAS_API_AUTH: the only accepted value is disabled");
  }
  if (authMode === "disabled") {
    if (token) throw new ConfigError("ATLAS_API_TOKEN is set and ATLAS_API_AUTH=disabled; set only one of them");
    apiToken = null;
  } else {
    if (!token) throw new ConfigError("ATLAS_API_TOKEN is not set");
    if (!validToken(token)) throw new ConfigError("ATLAS_API_TOKEN is invalid: 32-512 characters of A-Z a-z 0-9 - . _ ~ + / and trailing =");
    apiToken = token;
  }

  let host: string;
  try {
    host = dashboardHost(env);
  } catch (e) {
    throw new ConfigError(`invalid ATLAS_DASHBOARD_HOST: ${e instanceof AddrError ? e.message : "unparseable"}`);
  }

  let addressing: AppAddressing;
  try {
    addressing = loadAppAddressing(env);
  } catch (e) {
    throw new ConfigError(e instanceof AppAddrError ? e.message : "invalid application addressing");
  }

  const rawHash = env.ATLAS_DASHBOARD_PASSWORD_HASH;
  if (!rawHash) {
    throw new ConfigError("ATLAS_DASHBOARD_PASSWORD_HASH is not set; generate one with: npm run hash-password");
  }
  const passwordHash = parsePasswordHash(rawHash);
  if (!passwordHash) throw new ConfigError("ATLAS_DASHBOARD_PASSWORD_HASH is not a valid scrypt hash");

  return {
    controllerOrigin: controller.origin,
    controllerHost: controller.host,
    controllerPort: controller.port,
    apiToken,
    passwordHash,
    dashboardHost: host,
    addressing,
  };
}

const KEY = Symbol.for("atlas.dashboard.config");
type G = typeof globalThis & { [KEY]?: DashboardConfig };

export function appAddressing(): AppAddressing {
  return config().addressing;
}

/** Process-wide configuration, loaded once. */
export function config(): DashboardConfig {
  const g = globalThis as G;
  g[KEY] ??= loadConfig();
  return g[KEY];
}
