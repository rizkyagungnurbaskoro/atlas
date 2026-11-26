import { clearedSessionCookie, guard } from "@/lib/server/guard";
import { sessions } from "@/lib/server/session";

export const dynamic = "force-dynamic";

export function POST(req: Request): Response {
  const g = guard(req);
  if (!g.ok) return g.response;
  sessions().destroy(g.sessionId);
  return new Response(null, {
    status: 204,
    headers: { "Set-Cookie": clearedSessionCookie(), "Cache-Control": "no-store" },
  });
}
