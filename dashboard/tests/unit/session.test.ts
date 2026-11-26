import { describe, expect, it } from "vitest";
import { ABSOLUTE_TIMEOUT_MS, csrfTokenMatches, IDLE_TIMEOUT_MS, SessionStore } from "@/lib/server/session";

function clock(start = 1_000_000) {
  let t = start;
  return { now: () => t, advance: (ms: number) => (t += ms) };
}

describe("SessionStore", () => {
  it("creates distinct 256-bit IDs and finds them", () => {
    const s = new SessionStore();
    const a = s.create();
    const b = s.create();
    expect(a.id).toHaveLength(43);
    expect(a.id).not.toBe(b.id);
    expect(s.touch(a.id)).toBe(a.session);
    expect(a.session.csrfToken).not.toBe(b.session.csrfToken);
  });

  it("expires after idle timeout and refreshes on use", () => {
    const c = clock();
    const s = new SessionStore(c.now);
    const { id } = s.create();
    c.advance(IDLE_TIMEOUT_MS - 1);
    expect(s.touch(id)).not.toBeNull();
    c.advance(IDLE_TIMEOUT_MS - 1);
    expect(s.touch(id)).not.toBeNull();
    c.advance(IDLE_TIMEOUT_MS + 1);
    expect(s.touch(id)).toBeNull();
  });

  it("enforces the absolute timeout even when active", () => {
    const c = clock();
    const s = new SessionStore(c.now);
    const { id } = s.create();
    for (let t = 0; t < ABSOLUTE_TIMEOUT_MS; t += IDLE_TIMEOUT_MS / 2) {
      c.advance(IDLE_TIMEOUT_MS / 2);
      s.touch(id);
    }
    c.advance(1);
    expect(s.touch(id)).toBeNull();
  });

  it("destroy revokes and malformed IDs are ignored", () => {
    const s = new SessionStore();
    const { id } = s.create();
    s.destroy(id);
    expect(s.touch(id)).toBeNull();
    expect(s.touch("")).toBeNull();
    expect(s.touch("x".repeat(500))).toBeNull();
    expect(s.touch(null)).toBeNull();
  });

  it("caps the number of sessions", () => {
    const s = new SessionStore();
    for (let i = 0; i < 200; i++) s.create();
    expect(s.size).toBeLessThanOrEqual(64);
  });

  it("compares CSRF tokens exactly", () => {
    const s = new SessionStore();
    const { session } = s.create();
    expect(csrfTokenMatches(session, session.csrfToken)).toBe(true);
    expect(csrfTokenMatches(session, session.csrfToken.slice(1))).toBe(false);
    expect(csrfTokenMatches(session, null)).toBe(false);
    expect(csrfTokenMatches(session, "")).toBe(false);
  });
});
