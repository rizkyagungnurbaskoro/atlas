import { describe, expect, it } from "vitest";
import { LoginLimiter } from "@/lib/server/ratelimit";

describe("LoginLimiter", () => {
  it("allows five failures, then backs off exponentially up to 60s", async () => {
    let t = 0;
    const l = new LoginLimiter(() => t);
    for (let i = 0; i < 5; i++) {
      const a = await l.admit();
      expect(a.ok).toBe(true);
      if (a.ok) a.release();
      l.recordFailure();
    }
    const blocked = await l.admit();
    expect(blocked).toEqual({ ok: false, retryAfterSeconds: 1 });
    t += 1000;
    const a = await l.admit();
    expect(a.ok).toBe(true);
    if (a.ok) a.release();
    for (let i = 0; i < 20; i++) l.recordFailure();
    expect(l.waitMs()).toBe(60_000);
    l.recordSuccess();
    expect(l.waitMs()).toBe(0);
  });

  it("serializes verification and bounds the queue", async () => {
    const l = new LoginLimiter();
    const first = await l.admit();
    expect(first.ok).toBe(true);
    const waiters = [1, 2, 3, 4].map(() => l.admit());
    const overflow = await l.admit();
    expect(overflow.ok).toBe(false);
    if (first.ok) first.release();
    for (const w of waiters) {
      const a = await w;
      expect(a.ok).toBe(true);
      if (a.ok) a.release();
    }
  });
});

describe("LoginLimiter under concurrency", () => {
  it("queued requests cannot skip a backoff that started while they waited", async () => {
    let t = 0;
    const l = new LoginLimiter(() => t);
    for (let i = 0; i < 5; i++) l.recordFailure();
    t += 1000; // the first backoff window has passed
    const attempts = [l.admit(), l.admit(), l.admit(), l.admit(), l.admit()];
    const first = await attempts[0]!;
    expect(first.ok).toBe(true);
    l.recordFailure(); // the guess was wrong
    if (first.ok) first.release();
    const rest = await Promise.all(attempts.slice(1));
    expect(rest.filter((a) => a.ok)).toHaveLength(0);
  });
});
