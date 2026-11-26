import { guard, json } from "@/lib/server/guard";
import { sessions } from "@/lib/server/session";

export const dynamic = "force-dynamic";

export function GET(req: Request): Response {
  const g = guard(req);
  if (!g.ok) return g.response;
  return json(200, sessions().view(g.session!));
}
