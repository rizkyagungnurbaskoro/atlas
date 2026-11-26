import { classifyHost, dashboardHost } from "./addr";
import { csrfTokenMatches, SESSION_COOKIE, sessions, type Session, type SessionStore } from "./session";

// Request checks for /api/* route handlers (ADR-0012, sections 4 and 7).
// Each failure returns a fixed message that never echoes input.

export type GuardResult = { ok: true; session: Session | null; sessionId: string | null } | { ok: false; response: Response };

const SAFE_METHODS = new Set(["GET", "HEAD"]);

export function json(status: number, body: unknown, init: ResponseInit = {}): Response {
  const headers = new Headers(init.headers);
  headers.set("Content-Type", "application/json");
  headers.set("Cache-Control", "no-store");
  return new Response(JSON.stringify(body), { ...init, status, headers });
}

export const forbidden = () => json(403, { error: "forbidden" });
export const sessionRequired = () => json(401, { error: "session required" });

export function readCookie(req: Request, name: string): string | null {
  const header = req.headers.get("cookie");
  if (!header) return null;
  for (const part of header.split(";")) {
    const i = part.indexOf("=");
    if (i < 0) continue;
    if (part.slice(0, i).trim() === name) return part.slice(i + 1).trim();
  }
  return null;
}

/** Host allowlist plus, for unsafe methods, same-origin and JSON checks. */
export function checkOrigin(req: Request, expectedHost: string = dashboardHost()): boolean {
  const host = req.headers.get("host");
  if (classifyHost(host, expectedHost) !== "dashboard") return false;
  if (SAFE_METHODS.has(req.method)) return true;

  const origin = req.headers.get("origin");
  if (origin === null || origin !== `http://${host}`) return false;
  const site = req.headers.get("sec-fetch-site");
  if (site !== null && site !== "same-origin") return false;

  const hasBody = req.headers.get("content-length") !== null && req.headers.get("content-length") !== "0";
  const ct = req.headers.get("content-type");
  if (hasBody || req.headers.get("transfer-encoding") !== null || ct !== null) {
    if (ct === null || ct.split(";")[0]?.trim().toLowerCase() !== "application/json") return false;
  }
  return true;
}

export interface GuardOptions {
  /** Login is the only route that runs without a session. */
  requireSession?: boolean;
  store?: SessionStore;
}

export function guard(req: Request, opts: GuardOptions = {}): GuardResult {
  const requireSession = opts.requireSession ?? true;
  const store = opts.store ?? sessions();
  if (!checkOrigin(req)) return { ok: false, response: forbidden() };

  const sessionId = readCookie(req, SESSION_COOKIE);
  const session = store.touch(sessionId);
  if (!requireSession) return { ok: true, session, sessionId };
  if (!session) return { ok: false, response: sessionRequired() };
  if (!SAFE_METHODS.has(req.method) && !csrfTokenMatches(session, req.headers.get("x-csrf-token"))) {
    return { ok: false, response: forbidden() };
  }
  return { ok: true, session, sessionId };
}

export function sessionCookie(id: string): string {
  return `${SESSION_COOKIE}=${id}; Path=/; HttpOnly; Secure; SameSite=Strict`;
}

export function clearedSessionCookie(): string {
  return `${SESSION_COOKIE}=; Path=/; HttpOnly; Secure; SameSite=Strict; Max-Age=0`;
}
