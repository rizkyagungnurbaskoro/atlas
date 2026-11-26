import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { hashPassword } from "@/lib/server/password";
import { startFakeController } from "./fake-controller";

// D2 routes: lifecycle, delete, logs and the deploy stream.

const PASSWORD = "operator-password-2";
const TOKEN = "d".repeat(64);
const ORIGIN = "http://[::1]:3000";
let fake: Awaited<ReturnType<typeof startFakeController>>;
let streamClosed = false;

beforeAll(async () => {
  fake = await startFakeController((c, res) => {
    if (c.url === "/redeploy/stream" && c.body.includes('"busy"')) {
      res.writeHead(409, { "Content-Type": "application/json" });
      res.end('{"error":"Application has a previous version from an incomplete redeploy; roll it back or delete it first"}');
      return;
    }
    if (c.url === "/redeploy/stream") {
      res.writeHead(200, { "Content-Type": "application/x-ndjson" });
      res.end('{"type":"error","stage":"rollback","message":"Redeploy failed; the previous version was restored","container_id":"abc","readiness":"ready","rollback":"restored"}\n');
      return;
    }
    if (c.url === "/deploy/stream") {
      if (c.body.includes('"exists"')) {
        res.writeHead(409, { "Content-Type": "application/json" });
        res.end('{"error":"Application operation in progress"}');
        return;
      }
      res.writeHead(200, { "Content-Type": "application/x-ndjson" });
      res.write('{"type":"progress","stage":"deployment","message":"Deployment accepted"}\n');
      if (c.body.includes('"hang"')) {
        res.on("close", () => (streamClosed = true));
        return;
      }
      res.end('{"type":"success","stage":"deployment","message":"Application deployed successfully","container_id":"abc","readiness":"ready"}\n');
      return;
    }
    res.setHeader("Content-Type", "application/json");
    if (c.url === "/apps/hello/stop") return res.end('{"status":"stopped","container_id":"hello","proxy_sync":"synced"}');
    if (c.url === "/apps/hello/rollback") return res.end('{"status":"rolled_back","container_id":"abc","removed_container_id":"","proxy_sync":"synced","readiness":"ready","readiness_reason":""}');
    if (c.url === "/apps/hello/logs") return res.end('{"app":"hello","logs":"line\\n"}');
    if (c.method === "DELETE" && c.url === "/apps/hello") {
      res.statusCode = 409;
      return res.end('{"error":"Conflict"}');
    }
    res.statusCode = 404;
    res.end('{"error":"Not Found"}');
  });
  process.env.ATLAS_CONTROLLER_URL = `http://127.0.0.1:${fake.port}`;
  process.env.ATLAS_API_TOKEN = TOKEN;
  process.env.ATLAS_DASHBOARD_PASSWORD_HASH = await hashPassword(PASSWORD, { N: 16384, r: 8, p: 1 });
  (globalThis as Record<symbol, unknown>)[Symbol.for("atlas.dashboard.config")] = undefined;
});
afterAll(() => fake.close());

const base = { host: "[::1]:3000", origin: ORIGIN };
const params = (id: string) => ({ params: Promise.resolve({ id }) });

async function session(): Promise<{ cookie: string; csrf: string }> {
  const { POST } = await import("@/app/api/auth/login/route");
  const res = await POST(new Request(`${ORIGIN}/api/auth/login`, { method: "POST", headers: { ...base, "content-type": "application/json" }, body: JSON.stringify({ password: PASSWORD }) }));
  expect(res.status).toBe(204);
  const cookie = res.headers.get("set-cookie")!.split(";")[0]!;
  const { GET } = await import("@/app/api/session/route");
  const s = (await (await GET(new Request(`${ORIGIN}/api/session`, { headers: { ...base, cookie } }))).json()) as { csrf_token: string };
  return { cookie, csrf: s.csrf_token };
}

describe("D2 routes", () => {
  it("stop requires the CSRF token and forwards with no body", async () => {
    const { cookie, csrf } = await session();
    const { POST } = await import("@/app/api/apps/[id]/stop/route");
    const denied = await POST(new Request(`${ORIGIN}/api/apps/hello/stop`, { method: "POST", headers: { ...base, cookie } }), params("hello"));
    expect(denied.status).toBe(403);
    expect(fake.captured.some((c) => c.url === "/apps/hello/stop")).toBe(false);

    const ok = await POST(new Request(`${ORIGIN}/api/apps/hello/stop`, { method: "POST", headers: { ...base, cookie, "x-csrf-token": csrf } }), params("hello"));
    expect(ok.status).toBe(200);
    expect(await ok.json()).toEqual({ status: "stopped", container_id: "hello", proxy_sync: "synced" });
    const up = fake.captured.find((c) => c.url === "/apps/hello/stop")!;
    expect(up.body).toBe("");
    expect(up.headers["content-type"]).toBeUndefined();
    expect(up.headers.origin).toBeUndefined();
  });

  it("delete passes a controller conflict through", async () => {
    const { cookie, csrf } = await session();
    const { DELETE } = await import("@/app/api/apps/[id]/route");
    const res = await DELETE(new Request(`${ORIGIN}/api/apps/hello`, { method: "DELETE", headers: { ...base, cookie, "x-csrf-token": csrf } }), params("hello"));
    expect(res.status).toBe(409);
    expect(await res.json()).toEqual({ error: "Conflict" });
  });

  it("logs need a session", async () => {
    const { GET } = await import("@/app/api/apps/[id]/logs/route");
    expect((await GET(new Request(`${ORIGIN}/api/apps/hello/logs`, { headers: base }), params("hello"))).status).toBe(401);
    const { cookie } = await session();
    const res = await GET(new Request(`${ORIGIN}/api/apps/hello/logs`, { headers: { ...base, cookie } }), params("hello"));
    expect(await res.json()).toEqual({ app: "hello", logs: "line\n" });
  });

  it("deploy stream passes NDJSON through", async () => {
    const { cookie, csrf } = await session();
    const { POST } = await import("@/app/api/deploy/stream/route");
    const res = await POST(
      new Request(`${ORIGIN}/api/deploy/stream`, { method: "POST", headers: { ...base, cookie, "x-csrf-token": csrf, "content-type": "application/json" }, body: '{"name":"ok"}' }),
    );
    expect(res.status).toBe(200);
    expect(res.headers.get("content-type")).toBe("application/x-ndjson");
    const text = await res.text();
    expect(text.trim().split("\n")).toHaveLength(2);
    const up = fake.captured.find((c) => c.url === "/deploy/stream")!;
    expect(up.headers["content-type"]).toBe("application/json");
    expect(up.headers.accept).toBe("application/x-ndjson");
    expect(up.body).toBe('{"name":"ok"}');
  });

  it("errors before the stream starts are JSON", async () => {
    const { cookie, csrf } = await session();
    const { POST } = await import("@/app/api/deploy/stream/route");
    const res = await POST(
      new Request(`${ORIGIN}/api/deploy/stream`, { method: "POST", headers: { ...base, cookie, "x-csrf-token": csrf, "content-type": "application/json" }, body: '{"name":"exists"}' }),
    );
    expect(res.status).toBe(409);
    expect(await res.json()).toEqual({ error: "Application operation in progress" });
  });

  it("rejects non-object and oversized bodies before calling the controller", async () => {
    const { cookie, csrf } = await session();
    const { POST } = await import("@/app/api/deploy/stream/route");
    const before = fake.captured.length;
    const h = { ...base, cookie, "x-csrf-token": csrf, "content-type": "application/json" };
    for (const body of ["[1]", "nope", "null", '"x"']) {
      const res = await POST(new Request(`${ORIGIN}/api/deploy/stream`, { method: "POST", headers: h, body }));
      expect(res.status, body).toBe(400);
    }
    const big = await POST(new Request(`${ORIGIN}/api/deploy/stream`, { method: "POST", headers: h, body: JSON.stringify({ a: "x".repeat(1024 * 1024 + 1) }) }));
    expect(big.status).toBe(413);
    expect(fake.captured.length).toBe(before);
  });

  it("aborting the browser request closes the upstream stream", async () => {
    const { cookie, csrf } = await session();
    const { POST } = await import("@/app/api/deploy/stream/route");
    const ac = new AbortController();
    const res = await POST(
      new Request(`${ORIGIN}/api/deploy/stream`, {
        method: "POST",
        headers: { ...base, cookie, "x-csrf-token": csrf, "content-type": "application/json" },
        body: '{"name":"hang"}',
        signal: ac.signal,
      }),
    );
    const reader = res.body!.getReader();
    await reader.read();
    ac.abort();
    await expect.poll(() => streamClosed, { timeout: 2000 }).toBe(true);
  });
});

describe("D3 routes", () => {
  it("rollback needs CSRF, refuses _previous, forwards a body-less POST", async () => {
    const { cookie, csrf } = await session();
    const { POST } = await import("@/app/api/apps/[id]/rollback/route");
    const url = `${ORIGIN}/api/apps/hello/rollback`;
    expect((await POST(new Request(url, { method: "POST", headers: { ...base, cookie } }), params("hello"))).status).toBe(403);
    const prev = await POST(new Request(url, { method: "POST", headers: { ...base, cookie, "x-csrf-token": csrf } }), params("hello_previous"));
    expect(prev.status).toBe(400);
    const ok = await POST(new Request(url, { method: "POST", headers: { ...base, cookie, "x-csrf-token": csrf } }), params("hello"));
    expect(ok.status).toBe(200);
    expect(((await ok.json()) as { status: string }).status).toBe("rolled_back");
    const up = fake.captured.find((c) => c.url === "/apps/hello/rollback")!;
    expect(up.body).toBe("");
    expect(up.headers["content-type"]).toBeUndefined();
  });

  it("redeploy stream passes NDJSON through, including rollback outcomes", async () => {
    const { cookie, csrf } = await session();
    const { POST } = await import("@/app/api/redeploy/stream/route");
    const res = await POST(
      new Request(`${ORIGIN}/api/redeploy/stream`, { method: "POST", headers: { ...base, cookie, "x-csrf-token": csrf, "content-type": "application/json" }, body: '{"name":"hello"}' }),
    );
    expect(res.status).toBe(200);
    expect(await res.text()).toContain('"rollback":"restored"');
  });
});

describe("D3 redeploy route checks", () => {
  it("needs the CSRF token and passes a pre-stream 409 through as JSON", async () => {
    const { cookie, csrf } = await session();
    const { POST } = await import("@/app/api/redeploy/stream/route");
    const url = `${ORIGIN}/api/redeploy/stream`;
    const h = { ...base, cookie, "content-type": "application/json" };
    expect((await POST(new Request(url, { method: "POST", headers: h, body: '{"name":"hello"}' }))).status).toBe(403);
    const busy = await POST(new Request(url, { method: "POST", headers: { ...h, "x-csrf-token": csrf }, body: '{"name":"busy"}' }));
    expect(busy.status).toBe(409);
    expect(((await busy.json()) as { error: string }).error).toMatch(/incomplete redeploy/);
  });
});
