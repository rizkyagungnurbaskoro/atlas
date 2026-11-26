import { parseListenAddr } from "@/lib/server/addr";
import { loadConfig } from "@/lib/server/config";

export function checkStartup(): void {
  try {
    if (process.env.NODE_ENV === "production") {
      const host = process.env.HOSTNAME ?? "";
      const port = process.env.PORT ?? "3000";
      // Next.js binds HOSTNAME; it must be the loopback address the
      // launcher (scripts/start.mjs) chose.
      const bind = parseListenAddr(host.includes(":") ? `[${host}]:${port}` : `${host}:${port}`);
      // Backstop for the launcher's rule: the [::1] host needs a [::1] bind.
      if (loadConfig().dashboardHost === "[::1]" && bind.host !== "::1") {
        throw new Error("ATLAS_DASHBOARD_HOST=[::1] needs the server bound on [::1]");
      }
    }
    loadConfig();
  } catch (e) {
    console.error(`atlas-dashboard: configuration error: ${e instanceof Error ? e.message : "unknown"}`);
    process.exit(1);
  }
}
