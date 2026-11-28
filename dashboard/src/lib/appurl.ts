// The URL an application is routed at, built like AppURL in
// internal/appaddr. Pure and client-safe: the server validates the
// inputs at startup (lib/server/appaddr.ts) and passes them down.

export interface AppAddressing {
  baseDomain: string;
  proxyPort: number;
}

const ROUTED_NAME = /^[a-z][a-z0-9-]{0,39}$/;

/**
 * http://<name>.<base>[:port], port omitted when 80. Null for names that
 * are not routed (for example <name>_previous, which contains "_").
 */
export function appURL(name: string, a: AppAddressing): string | null {
  if (!ROUTED_NAME.test(name)) return null;
  return `http://${name}.${a.baseDomain}${a.proxyPort === 80 ? "" : `:${a.proxyPort}`}`;
}
