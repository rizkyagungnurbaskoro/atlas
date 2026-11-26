import "server-only";
import { controllerStream, ControllerUnavailable } from "./controller";
import { forward, mapControllerResponse, readJSONObjectBody, unavailableResponse, validAppId } from "./bff";
import { guard, json } from "./guard";

// Shared route-handler bodies for the BFF allowlist (ADR-0012, BFF API).

export type IdContext = { params: Promise<{ id: string }> };

// Controller limits plus 5 s (docs/api.md). Start and restart also wait
// up to 10 s for readiness.
const LIFECYCLE_TIMEOUT_MS = { stop: 20_000, start: 30_000, restart: 45_000 } as const;
const STREAM_TIMEOUT_MS = 10 * 60 * 1000;
const MAX_ERROR_BODY_BYTES = 64 * 1024;

async function readBounded(body: ReadableStream<Uint8Array>, max: number): Promise<string | null> {
  const reader = body.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    if (size > max) {
      await reader.cancel();
      return null;
    }
    chunks.push(value);
  }
  return Buffer.concat(chunks).toString("utf8");
}

async function appId(ctx: IdContext): Promise<string | null> {
  const { id } = await ctx.params;
  return validAppId(id) ? id : null;
}

const invalidId = () => json(400, { error: "invalid application name" });

export function lifecycleHandler(action: keyof typeof LIFECYCLE_TIMEOUT_MS) {
  return async function POST(req: Request, ctx: IdContext): Promise<Response> {
    const g = guard(req);
    if (!g.ok) return g.response;
    const id = await appId(ctx);
    if (!id) return invalidId();
    // Not tied to req.signal: a lifecycle call that reached the
    // controller should finish even if the browser navigates away.
    return forward({ method: "POST", path: `/apps/${id}/${action}`, timeoutMs: LIFECYCLE_TIMEOUT_MS[action] });
  };
}

/**
 * Manual rollback after an incomplete redeploy. The controller accepts
 * only the plain app name here (docs/api.md), so `<name>_previous` is
 * refused before calling it. Not tied to req.signal: once started it
 * should finish (controller budget 90 s).
 */
export async function rollbackApp(req: Request, ctx: IdContext): Promise<Response> {
  const g = guard(req);
  if (!g.ok) return g.response;
  const id = await appId(ctx);
  if (!id || id.endsWith("_previous")) return invalidId();
  return forward({ method: "POST", path: `/apps/${id}/rollback`, timeoutMs: 95_000 });
}

export async function deleteApp(req: Request, ctx: IdContext): Promise<Response> {
  const g = guard(req);
  if (!g.ok) return g.response;
  const id = await appId(ctx);
  if (!id) return invalidId();
  return forward({ method: "DELETE", path: `/apps/${id}`, timeoutMs: 20_000 });
}

export async function getLogs(req: Request, ctx: IdContext): Promise<Response> {
  const g = guard(req);
  if (!g.ok) return g.response;
  const id = await appId(ctx);
  if (!id) return invalidId();
  return forward({ method: "GET", path: `/apps/${id}/logs`, timeoutMs: 20_000, signal: req.signal });
}

/**
 * Proxies an NDJSON deploy or redeploy stream byte for byte. Closing
 * the browser connection aborts the upstream request, which cancels
 * the operation in the controller (a canceled redeploy rolls back).
 */
export function streamHandler(path: "/deploy/stream" | "/redeploy/stream") {
  return async function POST(req: Request): Promise<Response> {
    const g = guard(req);
    if (!g.ok) return g.response;
    const body = await readJSONObjectBody(req);
    if (!body.ok) return body.response;

    let upstream;
    try {
      upstream = await controllerStream({
        method: "POST",
        path,
        body: body.raw,
        accept: "application/x-ndjson",
        timeoutMs: STREAM_TIMEOUT_MS,
        signal: req.signal,
      });
    } catch (e) {
      if (e instanceof ControllerUnavailable) return unavailableResponse(e);
      throw e;
    }

    const isNDJSON = upstream.contentType.split(";")[0]?.trim().toLowerCase() === "application/x-ndjson";
    if (upstream.status !== 200 || !isNDJSON) {
      // Errors before the stream starts are plain JSON (bounded read).
      const text = await readBounded(upstream.body, MAX_ERROR_BODY_BYTES);
      if (text === null) return json(502, { error: "controller response too large" });
      return mapControllerResponse(upstream.status, upstream.contentType, text);
    }
    return new Response(upstream.body, {
      status: 200,
      headers: {
        "Content-Type": "application/x-ndjson",
        "Cache-Control": "no-store",
        "X-Accel-Buffering": "no",
      },
    });
  };
}
