import { afterEach, describe, expect, it } from "vitest";
import { forward, mapControllerResponse } from "@/lib/server/bff";
import { controllerRequest, controllerStream, ControllerUnavailable } from "@/lib/server/controller";
import { startFakeController } from "./fake-controller";

const TOKEN = "t".repeat(64);
let close: (() => Promise<void>) | null = null;
afterEach(async () => {
  await close?.();
  close = null;
});

describe("controller client", () => {
  it("sends a fresh header set: token, no Origin, Sec-Fetch-Site or Cookie", async () => {
    const fake = await startFakeController((_c, res) => {
      res.setHeader("Content-Type", "application/json");
      res.end("[]");
    });
    close = fake.close;
    const r = await controllerRequest({ method: "GET", path: "/apps", timeoutMs: 2000 }, { host: "127.0.0.1", port: fake.port, token: TOKEN });
    expect(r.status).toBe(200);
    const h = fake.captured[0]!.headers;
    expect(h.authorization).toBe(`Bearer ${TOKEN}`);
    expect(h.host).toBe(`127.0.0.1:${fake.port}`);
    for (const k of ["origin", "sec-fetch-site", "sec-fetch-mode", "cookie", "content-type", "referer"]) {
      expect(h[k], k).toBeUndefined();
    }
  });

  it("body-less POST sends no body and no Content-Type", async () => {
    const fake = await startFakeController((_c, res) => {
      res.setHeader("Content-Type", "application/json");
      res.end("{}");
    });
    close = fake.close;
    await controllerRequest({ method: "POST", path: "/apps/a/stop", timeoutMs: 2000 }, { host: "127.0.0.1", port: fake.port, token: TOKEN });
    const c = fake.captured[0]!;
    expect(c.body).toBe("");
    expect(c.headers["content-type"]).toBeUndefined();
  });

  it("JSON bodies are sent with application/json", async () => {
    const fake = await startFakeController((_c, res) => {
      res.setHeader("Content-Type", "application/json");
      res.end("{}");
    });
    close = fake.close;
    await controllerRequest({ method: "POST", path: "/deploy", body: '{"name":"a"}', timeoutMs: 2000 }, { host: "127.0.0.1", port: fake.port, token: TOKEN });
    expect(fake.captured[0]!.headers["content-type"]).toBe("application/json");
    expect(fake.captured[0]!.body).toBe('{"name":"a"}');
  });

  it("omits Authorization when auth is disabled", async () => {
    const fake = await startFakeController((_c, res) => res.end("{}"));
    close = fake.close;
    await controllerRequest({ method: "GET", path: "/health", timeoutMs: 2000 }, { host: "127.0.0.1", port: fake.port, token: null });
    expect(fake.captured[0]!.headers.authorization).toBeUndefined();
  });

  it("reports unreachable and timeout", async () => {
    await expect(controllerRequest({ method: "GET", path: "/", timeoutMs: 500 }, { host: "127.0.0.1", port: 1, token: null })).rejects.toMatchObject({
      kind: "unreachable",
    });
    const fake = await startFakeController(() => {
      /* never answers */
    });
    close = fake.close;
    await expect(
      controllerRequest({ method: "GET", path: "/", timeoutMs: 100 }, { host: "127.0.0.1", port: fake.port, token: null }),
    ).rejects.toBeInstanceOf(ControllerUnavailable);
  });

  it("aborting a stream closes the upstream connection", async () => {
    let closed = false;
    const fake = await startFakeController((_c, res) => {
      res.setHeader("Content-Type", "application/x-ndjson");
      res.write('{"type":"progress","stage":"deployment","message":"Deployment accepted"}\n');
      res.on("close", () => (closed = true));
    });
    close = fake.close;
    const ac = new AbortController();
    const s = await controllerStream(
      { method: "POST", path: "/deploy/stream", body: "{}", timeoutMs: 5000, signal: ac.signal },
      { host: "127.0.0.1", port: fake.port, token: TOKEN },
    );
    const reader = s.body.getReader();
    const first = await reader.read();
    expect(new TextDecoder().decode(first.value)).toContain("Deployment accepted");
    ac.abort();
    await expect.poll(() => closed, { timeout: 2000 }).toBe(true);
  });
});

describe("no answer after connecting", () => {
  it("a connection closed before any response is no_answer (504), not unreachable", async () => {
    const fake = await startFakeController((_c, res) => res.socket?.destroy());
    close = fake.close;
    await expect(controllerRequest({ method: "POST", path: "/redeploy/stream", body: "{}", timeoutMs: 2000 }, { host: "127.0.0.1", port: fake.port, token: null })).rejects.toMatchObject({
      kind: "no_answer",
    });
    const r = await forward({ method: "POST", path: "/x", body: "{}", timeoutMs: 2000 }, { host: "127.0.0.1", port: fake.port, token: null });
    expect(r.status).toBe(504);
  });
});

describe("error mapping", () => {
  it("maps a controller 401 to 502 so it does not look like session expiry", async () => {
    const r = mapControllerResponse(401, "application/json", '{"error":"unauthorized"}');
    expect(r.status).toBe(502);
    expect(await r.json()).toEqual({ error: "dashboard is not authorized by the controller" });
  });

  it("passes JSON errors through and maps plain-text mux errors", async () => {
    const r = mapControllerResponse(404, "application/json", '{"error":"Not Found"}');
    expect(r.status).toBe(404);
    expect(r.headers.get("cache-control")).toBe("no-store");
    const t = mapControllerResponse(404, "text/plain; charset=utf-8", "404 page not found\n");
    expect(t.status).toBe(502);
  });

  it("forward reports an unreachable controller as 502", async () => {
    const r = await forward({ method: "GET", path: "/health", timeoutMs: 500 }, { host: "127.0.0.1", port: 1, token: null });
    expect(r.status).toBe(502);
    expect(await r.json()).toEqual({ error: "controller unreachable" });
  });
});
