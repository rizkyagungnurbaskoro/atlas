import { forward, validAppId } from "@/lib/server/bff";
import { guard, json } from "@/lib/server/guard";

export const dynamic = "force-dynamic";

export async function GET(req: Request, ctx: { params: Promise<{ id: string }> }): Promise<Response> {
  const g = guard(req);
  if (!g.ok) return g.response;
  const { id } = await ctx.params;
  if (!validAppId(id)) return json(400, { error: "invalid application name" });
  return forward({ method: "GET", path: `/apps/${id}`, timeoutMs: 15_000, signal: req.signal });
}

export { deleteApp as DELETE } from "@/lib/server/routes";
