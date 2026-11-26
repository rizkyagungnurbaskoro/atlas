// Global login throttle. Every client is loopback, so per-IP limits
// mean nothing; after FREE_FAILURES consecutive failures each attempt
// must wait an exponentially growing delay, capped at MAX_DELAY_MS.
// Delays only, never a hard lockout. Verification is serialized with a
// bounded queue so concurrent scrypt calls cannot exhaust memory.

const FREE_FAILURES = 5;
const BASE_DELAY_MS = 1000;
const MAX_DELAY_MS = 60_000;
const MAX_QUEUE = 4;

export type Admission = { ok: true; release: () => void } | { ok: false; retryAfterSeconds: number };

export class LoginLimiter {
  private failures = 0;
  private lastFailure = 0;
  private busy = false;
  private waiting = 0;
  private queue: Array<() => void> = [];

  constructor(private readonly now: () => number = Date.now) {}

  /** Milliseconds until the next attempt is allowed. */
  waitMs(): number {
    if (this.failures < FREE_FAILURES) return 0;
    const delay = Math.min(MAX_DELAY_MS, BASE_DELAY_MS * 2 ** (this.failures - FREE_FAILURES));
    return Math.max(0, this.lastFailure + delay - this.now());
  }

  async admit(): Promise<Admission> {
    const wait = this.waitMs();
    if (wait > 0) return { ok: false, retryAfterSeconds: Math.ceil(wait / 1000) };
    if (this.busy) {
      if (this.waiting >= MAX_QUEUE) return { ok: false, retryAfterSeconds: 1 };
      this.waiting++;
      await new Promise<void>((resolve) => this.queue.push(resolve));
      this.waiting--;
    }
    this.busy = true;
    let released = false;
    const release = () => {
      if (released) return;
      released = true;
      const next = this.queue.shift();
      if (next) next();
      else this.busy = false;
    };
    // Failures recorded while this request waited may have started a
    // backoff: check again so queued requests cannot skip it.
    const after = this.waitMs();
    if (after > 0) {
      release();
      return { ok: false, retryAfterSeconds: Math.ceil(after / 1000) };
    }
    return { ok: true, release };
  }

  recordFailure(): void {
    this.failures++;
    this.lastFailure = this.now();
  }

  recordSuccess(): void {
    this.failures = 0;
  }
}

const KEY = Symbol.for("atlas.dashboard.loginLimiter");
type G = typeof globalThis & { [KEY]?: LoginLimiter };

export function loginLimiter(): LoginLimiter {
  const g = globalThis as G;
  g[KEY] ??= new LoginLimiter();
  return g[KEY];
}
