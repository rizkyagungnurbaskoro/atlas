import { config } from "@/lib/server/config";
import { guard, json, sessionCookie } from "@/lib/server/guard";
import { verifyPassword } from "@/lib/server/password";
import { loginLimiter } from "@/lib/server/ratelimit";
import { sessions } from "@/lib/server/session";

export const dynamic = "force-dynamic";

const MAX_BODY = 4096;

export async function POST(req: Request): Promise<Response> {
  const g = guard(req, { requireSession: false });
  if (!g.ok) return g.response;

  const text = await req.text();
  if (text.length > MAX_BODY) return json(400, { error: "invalid request" });
  let password: unknown;
  try {
    password = (JSON.parse(text) as { password?: unknown }).password;
  } catch {
    return json(400, { error: "invalid request" });
  }
  if (typeof password !== "string" || password.length === 0 || password.length > 1024) {
    return json(400, { error: "invalid request" });
  }

  const limiter = loginLimiter();
  const admission = await limiter.admit();
  if (!admission.ok) {
    return json(429, { error: "too many attempts" }, { headers: { "Retry-After": String(admission.retryAfterSeconds) } });
  }
  let valid: boolean;
  try {
    valid = await verifyPassword(password, config().passwordHash);
  } finally {
    admission.release();
  }
  if (!valid) {
    limiter.recordFailure();
    return json(401, { error: "invalid credentials" });
  }
  limiter.recordSuccess();

  // New ID on every login (no fixation); drop any session presented.
  const store = sessions();
  store.destroy(g.sessionId);
  const { id } = store.create();
  return new Response(null, {
    status: 204,
    headers: { "Set-Cookie": sessionCookie(id), "Cache-Control": "no-store" },
  });
}
