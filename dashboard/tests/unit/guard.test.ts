import { describe, expect, it } from "vitest";
import { checkOrigin, guard, readCookie } from "@/lib/server/guard";
import { SESSION_COOKIE, SessionStore } from "@/lib/server/session";

function req(method: string, headers: Record<string, string>, body?: string): Request {
  return new Request("http://atlas_dashboard.localhost:3000/api/x", { method, headers, body });
}

const same = { host: "atlas_dashboard.localhost:3000", origin: "http://atlas_dashboard.localhost:3000", "content-type": "application/json" };

describe("checkOrigin", () => {
  it("allows safe methods from loopback hosts only", () => {
    expect(checkOrigin(req("GET", { host: "atlas_dashboard.localhost:3000" }))).toBe(true);
    expect(checkOrigin(req("GET", { host: "localhost:3000" }))).toBe(false);
    expect(checkOrigin(req("GET", { host: "attacker.example" }))).toBe(false);
  });

  it("requires an exact same-origin Origin on unsafe methods", () => {
    expect(checkOrigin(req("POST", same, "{}"))).toBe(true);
    expect(checkOrigin(req("POST", { ...same, origin: "http://127.0.0.1:8080" }, "{}"))).toBe(false);
    expect(checkOrigin(req("POST", { ...same, origin: "http://localhost:3000" }, "{}"))).toBe(false);
    // App ports and bare loopback names are never the dashboard origin.
    expect(checkOrigin(req("POST", { ...same, origin: "http://127.0.0.1:3000" }, "{}"))).toBe(false);
    expect(checkOrigin(req("POST", { ...same, host: "127.0.0.1:3000", origin: "http://127.0.0.1:3000" }, "{}"))).toBe(false);
    expect(checkOrigin(req("POST", { ...same, origin: "null" }, "{}"))).toBe(false);
    const { origin: _omit, ...noOrigin } = same;
    expect(checkOrigin(req("POST", noOrigin, "{}"))).toBe(false);
  });

  it("rejects cross-site fetch metadata", () => {
    expect(checkOrigin(req("POST", { ...same, "sec-fetch-site": "same-site" }, "{}"))).toBe(false);
    expect(checkOrigin(req("POST", { ...same, "sec-fetch-site": "cross-site" }, "{}"))).toBe(false);
    expect(checkOrigin(req("POST", { ...same, "sec-fetch-site": "same-origin" }, "{}"))).toBe(true);
  });

  it("requires JSON bodies (form posts are refused)", () => {
    expect(checkOrigin(req("POST", { ...same, "content-type": "application/x-www-form-urlencoded" }, "a=1"))).toBe(false);
    expect(checkOrigin(req("POST", { ...same, "content-type": "text/plain" }, "{}"))).toBe(false);
    expect(checkOrigin(req("POST", { ...same, "content-type": "application/json; charset=utf-8" }, "{}"))).toBe(true);
    const { "content-type": _ct, ...noCT } = same;
    expect(checkOrigin(req("POST", noCT))).toBe(true);
  });
});

describe("guard", () => {
  it("requires a live session and a CSRF token on unsafe methods", () => {
    const store = new SessionStore();
    const { id, session } = store.create();
    const cookie = `${SESSION_COOKIE}=${id}`;

    const noSession = guard(req("GET", { host: "atlas_dashboard.localhost:3000" }), { store });
    expect(noSession.ok).toBe(false);
    if (!noSession.ok) expect(noSession.response.status).toBe(401);

    expect(guard(req("GET", { host: "atlas_dashboard.localhost:3000", cookie }), { store }).ok).toBe(true);

    const noToken = guard(req("POST", { ...same, cookie }), { store });
    expect(noToken.ok).toBe(false);
    if (!noToken.ok) expect(noToken.response.status).toBe(403);

    const badToken = guard(req("POST", { ...same, cookie, "x-csrf-token": "nope" }), { store });
    expect(badToken.ok).toBe(false);

    expect(guard(req("POST", { ...same, cookie, "x-csrf-token": session.csrfToken }), { store }).ok).toBe(true);
  });

  it("a token from another session is refused", () => {
    const store = new SessionStore();
    const a = store.create();
    const b = store.create();
    const r = guard(req("POST", { ...same, cookie: `${SESSION_COOKIE}=${a.id}`, "x-csrf-token": b.session.csrfToken }), { store });
    expect(r.ok).toBe(false);
  });

  it("login runs without a session but still checks origin", () => {
    const store = new SessionStore();
    expect(guard(req("POST", same, "{}"), { store, requireSession: false }).ok).toBe(true);
    expect(guard(req("POST", { ...same, origin: "http://evil" }, "{}"), { store, requireSession: false }).ok).toBe(false);
  });

  it("forbidden responses never echo input", async () => {
    const r = guard(req("POST", { ...same, origin: "http://evil-marker" }, "{}"));
    expect(r.ok).toBe(false);
    if (!r.ok) expect(await r.response.text()).toBe('{"error":"forbidden"}');
  });
});

describe("readCookie", () => {
  it("finds the named cookie", () => {
    const r = req("GET", { cookie: `a=1; ${SESSION_COOKIE}=abc; b=2` });
    expect(readCookie(r, SESSION_COOKIE)).toBe("abc");
    expect(readCookie(r, "missing")).toBeNull();
  });
});
