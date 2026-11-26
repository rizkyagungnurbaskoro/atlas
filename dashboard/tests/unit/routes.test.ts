import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { hashPassword } from "@/lib/server/password";
import { SESSION_COOKIE } from "@/lib/server/session";
import { startFakeController } from "./fake-controller";

// Exercises the BFF route handlers end to end against a fake controller.

const PASSWORD = "operator-password-1";
const TOKEN = "k".repeat(64);
const ORIGIN = "http://atlas_dashboard.localhost:3000";
let fake: Awaited<ReturnType<typeof startFakeController>>;

beforeAll(async () => {
  fake = await startFakeController((c, res) => {
    res.setHeader("Content-Type", "application/json");
    if (c.headers.authorization !== `Bearer ${TOKEN}`) {
      res.statusCode = 401;
      res.end('{"error":"unauthorized"}');
      return;
    }
    if (c.url === "/apps") res.end('[{"id":"abc","name":"/hello","image":"nginx","state":"running","status":"Up"}]');
    else if (c.url === "/apps/missing") {
      res.statusCode = 404;
      res.end('{"error":"Not Found"}');
    } else res.end('{"service":"atlas-controller","status":"ok"}');
  });
  process.env.ATLAS_CONTROLLER_URL = `http://127.0.0.1:${fake.port}`;
  process.env.ATLAS_API_TOKEN = TOKEN;
  process.env.ATLAS_DASHBOARD_PASSWORD_HASH = await hashPassword(PASSWORD, { N: 16384, r: 8, p: 1 });
});
afterAll(() => fake.close());

function post(path: string, body: unknown, headers: Record<string, string> = {}) {
  return new Request(`${ORIGIN}${path}`, {
    method: "POST",
    headers: { host: "atlas_dashboard.localhost:3000", origin: ORIGIN, "content-type": "application/json", ...headers },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}
function get(path: string, headers: Record<string, string> = {}) {
  return new Request(`${ORIGIN}${path}`, { headers: { host: "atlas_dashboard.localhost:3000", ...headers } });
}
const params = (id: string) => ({ params: Promise.resolve({ id }) });

async function login(): Promise<string> {
  const { POST } = await import("@/app/api/auth/login/route");
  const res = await POST(post("/api/auth/login", { password: PASSWORD }));
  expect(res.status).toBe(204);
  const setCookie = res.headers.get("set-cookie")!;
  expect(setCookie).toMatch(/^__Host-atlas_session=[A-Za-z0-9_-]{43}; Path=\/; HttpOnly; Secure; SameSite=Strict$/);
  return setCookie.split(";")[0]!;
}

describe("BFF routes", () => {
  it("rejects a wrong password with 401 and no cookie", async () => {
    const { POST } = await import("@/app/api/auth/login/route");
    const res = await POST(post("/api/auth/login", { password: "wrong-password" }));
    expect(res.status).toBe(401);
    expect(res.headers.get("set-cookie")).toBeNull();
  });

  it("rejects oversized and non-object login bodies", async () => {
    const { POST } = await import("@/app/api/auth/login/route");
    expect((await POST(post("/api/auth/login", { password: "x".repeat(5000) }))).status).toBe(400);
    expect((await POST(post("/api/auth/login", [PASSWORD]))).status).toBe(400);
  });

  it("rejects a cross-origin login", async () => {
    const { POST } = await import("@/app/api/auth/login/route");
    const res = await POST(post("/api/auth/login", { password: PASSWORD }, { origin: "http://127.0.0.1:8080" }));
    expect(res.status).toBe(403);
  });

  it("unauthenticated API reads get 401", async () => {
    const { GET } = await import("@/app/api/apps/route");
    const res = await GET(get("/api/apps"));
    expect(res.status).toBe(401);
    expect(fake.captured.some((c) => c.url === "/apps")).toBe(false);
  });

  it("authenticated reads proxy to the controller with the server token", async () => {
    const cookie = await login();
    const { GET } = await import("@/app/api/apps/route");
    const res = await GET(get("/api/apps", { cookie }));
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual([{ id: "abc", name: "/hello", image: "nginx", state: "running", status: "Up" }]);
    const upstream = fake.captured.find((c) => c.url === "/apps")!;
    expect(upstream.headers.authorization).toBe(`Bearer ${TOKEN}`);
    expect(upstream.headers.cookie).toBeUndefined();
  });

  it("validates app IDs before calling the controller", async () => {
    const cookie = await login();
    const { GET } = await import("@/app/api/apps/[id]/route");
    const before = fake.captured.length;
    for (const id of ["../health", "ABC", "a".repeat(41), "abc123def456abc", "x_previous_previous"]) {
      const res = await GET(get(`/api/apps/x`, { cookie }), params(id));
      expect(res.status, id).toBe(400);
    }
    expect(fake.captured.length).toBe(before);
    const prev = await GET(get("/api/apps/x", { cookie }), params("deadbeefcafe_previous"));
    expect(prev.status).not.toBe(400);
    const missing = await GET(get("/api/apps/missing", { cookie }), params("missing"));
    expect(missing.status).toBe(404);
  });

  it("session endpoint returns the CSRF token; logout needs it and revokes the session", async () => {
    const cookie = await login();
    const { GET: session } = await import("@/app/api/session/route");
    const s = (await (await session(get("/api/session", { cookie }))).json()) as { csrf_token: string };
    expect(s.csrf_token).toHaveLength(43);

    const { POST: logout } = await import("@/app/api/auth/logout/route");
    expect((await logout(post("/api/auth/logout", undefined, { cookie }))).status).toBe(403);
    const ok = await logout(post("/api/auth/logout", undefined, { cookie, "x-csrf-token": s.csrf_token }));
    expect(ok.status).toBe(204);
    expect(ok.headers.get("set-cookie")).toContain("Max-Age=0");
    expect((await session(get("/api/session", { cookie }))).status).toBe(401);
  });

  it("a forged cookie is not a session", async () => {
    const { GET } = await import("@/app/api/session/route");
    const res = await GET(get("/api/session", { cookie: `${SESSION_COOKIE}=${"A".repeat(43)}` }));
    expect(res.status).toBe(401);
  });
});

describe("login backoff", () => {
  it("answers 429 with Retry-After after repeated failures", async () => {
    const { POST } = await import("@/app/api/auth/login/route");
    let last: Response | null = null;
    for (let i = 0; i < 7; i++) last = await POST(post("/api/auth/login", { password: `wrong-${i}` }));
    expect(last!.status).toBe(429);
    expect(Number(last!.headers.get("retry-after"))).toBeGreaterThan(0);
    // Even the right password waits during the backoff.
    expect((await POST(post("/api/auth/login", { password: PASSWORD }))).status).toBe(429);
  });
});
