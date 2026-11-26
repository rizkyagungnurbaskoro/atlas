import { parseListenAddr } from "@/lib/server/addr";
import { loadConfig } from "@/lib/server/config";

export function checkStartup(): void {
  try {
    if (process.env.NODE_ENV === "production") {
      const host = process.env.HOSTNAME ?? "";
      const port = process.env.PORT ?? "3000";
      // Next.js binds HOSTNAME; it must be the loopback address the
      // launcher (scripts/start.mjs) chose.
      parseListenAddr(host.includes(":") ? `[${host}]:${port}` : `${host}:${port}`);
    }
    loadConfig();
  } catch (e) {
    console.error(`atlas-dashboard: configuration error: ${e instanceof Error ? e.message : "unknown"}`);
    process.exit(1);
  }
}
