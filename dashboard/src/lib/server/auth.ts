import "server-only";
import { cookies, headers } from "next/headers";
import { redirect } from "next/navigation";
import { isLoopbackHostHeader } from "./addr";
import { SESSION_COOKIE, sessions, type Session } from "./session";

/**
 * Session check for server components and pages. Middleware is never
 * trusted for authentication (ADR-0012, section 6).
 */
export async function currentSession(): Promise<Session | null> {
  const h = await headers();
  if (!isLoopbackHostHeader(h.get("host"))) return null;
  const c = await cookies();
  return sessions().touch(c.get(SESSION_COOKIE)?.value);
}

export async function requireSession(): Promise<Session> {
  const s = await currentSession();
  if (!s) redirect("/login");
  return s;
}
