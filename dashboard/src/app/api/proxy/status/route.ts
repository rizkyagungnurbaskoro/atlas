import { forward } from "@/lib/server/bff";
import { guard } from "@/lib/server/guard";

export const dynamic = "force-dynamic";

export async function GET(req: Request): Promise<Response> {
  const g = guard(req);
  if (!g.ok) return g.response;
  return forward({ method: "GET", path: "/proxy/status", timeoutMs: 5_000, signal: req.signal });
}
