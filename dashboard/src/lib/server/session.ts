import { createHash, randomBytes, timingSafeEqual } from "node:crypto";

export const SESSION_COOKIE = "__Host-atlas_session";
export const IDLE_TIMEOUT_MS = 30 * 60 * 1000;
export const ABSOLUTE_TIMEOUT_MS = 12 * 60 * 60 * 1000;
const MAX_SESSIONS = 64;

export interface Session {
  csrfToken: string;
  createdAt: number;
  lastSeen: number;
}

export interface SessionView {
  csrf_token: string;
  idle_expires_at: string;
  expires_at: string;
}

function digest(id: string): string {
  return createHash("sha256").update(id).digest("base64url");
}

/**
 * In-memory session store keyed by SHA-256 of the session ID, so a heap
 * dump does not reveal usable cookies. A restart logs everyone out.
 */
export class SessionStore {
  private readonly sessions = new Map<string, Session>();
  constructor(private readonly now: () => number = Date.now) {}

  create(): { id: string; session: Session } {
    this.sweep();
    if (this.sessions.size >= MAX_SESSIONS) {
      // Evict the least recently used session.
      let oldestKey: string | null = null;
      let oldest = Infinity;
      for (const [k, s] of this.sessions) {
        if (s.lastSeen < oldest) {
          oldest = s.lastSeen;
          oldestKey = k;
        }
      }
      if (oldestKey) this.sessions.delete(oldestKey);
    }
    const id = randomBytes(32).toString("base64url");
    const t = this.now();
    const session: Session = { csrfToken: randomBytes(32).toString("base64url"), createdAt: t, lastSeen: t };
    this.sessions.set(digest(id), session);
    return { id, session };
  }

  /** Returns the live session for an ID and refreshes its idle timer. */
  touch(id: string | undefined | null): Session | null {
    if (!id || id.length !== 43 || !/^[A-Za-z0-9_-]+$/.test(id)) return null;
    const key = digest(id);
    const s = this.sessions.get(key);
    if (!s) return null;
    const t = this.now();
    if (t - s.lastSeen > IDLE_TIMEOUT_MS || t - s.createdAt > ABSOLUTE_TIMEOUT_MS) {
      this.sessions.delete(key);
      return null;
    }
    s.lastSeen = t;
    return s;
  }

  destroy(id: string | undefined | null): void {
    if (id) this.sessions.delete(digest(id));
  }

  view(s: Session): SessionView {
    return {
      csrf_token: s.csrfToken,
      idle_expires_at: new Date(s.lastSeen + IDLE_TIMEOUT_MS).toISOString(),
      expires_at: new Date(s.createdAt + ABSOLUTE_TIMEOUT_MS).toISOString(),
    };
  }

  get size(): number {
    return this.sessions.size;
  }

  private sweep(): void {
    const t = this.now();
    for (const [k, s] of this.sessions) {
      if (t - s.lastSeen > IDLE_TIMEOUT_MS || t - s.createdAt > ABSOLUTE_TIMEOUT_MS) this.sessions.delete(k);
    }
  }
}

export function csrfTokenMatches(session: Session, presented: string | null): boolean {
  if (!presented) return false;
  const a = Buffer.from(session.csrfToken);
  const b = Buffer.from(presented);
  return a.length === b.length && timingSafeEqual(a, b);
}

const KEY = Symbol.for("atlas.dashboard.sessions");
type G = typeof globalThis & { [KEY]?: SessionStore };

/** The process-wide store (route bundles share globalThis). */
export function sessions(): SessionStore {
  const g = globalThis as G;
  g[KEY] ??= new SessionStore();
  return g[KEY];
}
