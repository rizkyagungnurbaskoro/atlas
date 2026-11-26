import "server-only";
import { controllerRequest, ControllerUnavailable, type ControllerRequest, type ControllerTarget } from "./controller";
import { json } from "./guard";

// Maps controller responses to BFF responses (ADR-0012, section 9).

export const APP_ID_PATTERN = /^[a-z][a-z0-9-]{0,39}(_previous)?$/;

/**
 * App names and <name>_previous only. A plain hex-only name of 12 or
 * more characters is refused: the controller treats it as a container
 * ID prefix (docs/api.md, Conventions), so it could address another
 * app. `<name>_previous` contains "_" and is never an ID prefix.
 */
export function validAppId(id: string): boolean {
  if (!APP_ID_PATTERN.test(id)) return false;
  return id.endsWith("_previous") || !isAmbiguousHexName(id);
}

export function isAmbiguousHexName(name: string): boolean {
  return name.length >= 12 && /^[0-9a-f]+$/.test(name);
}

export function unavailableResponse(e: ControllerUnavailable): Response {
  if (e.kind === "timeout") return json(504, { error: "controller timed out" });
  // 504 so clients treat it as "no controller answer": it may have acted.
  if (e.kind === "no_answer") return json(504, { error: "controller closed the connection without answering" });
  if (e.kind === "too_large") return json(502, { error: "controller response too large" });
  return json(502, { error: "controller unreachable" });
}

/** Converts a buffered controller response into the BFF response. */
export function mapControllerResponse(status: number, contentType: string, body: string): Response {
  if (status === 401) return json(502, { error: "dashboard is not authorized by the controller" });
  const isJSON = contentType.split(";")[0]?.trim().toLowerCase() === "application/json";
  if (!isJSON) {
    // Plain-text 404/405 from the mux: the route does not exist there.
    return json(502, { error: "controller does not support this operation" });
  }
  try {
    JSON.parse(body);
  } catch {
    return json(502, { error: "invalid controller response" });
  }
  return new Response(body, {
    status,
    headers: { "Content-Type": "application/json", "Cache-Control": "no-store" },
  });
}

export async function forward(req: ControllerRequest, target?: ControllerTarget): Promise<Response> {
  try {
    const res = await controllerRequest(req, target);
    return mapControllerResponse(res.status, res.contentType, res.body);
  } catch (e) {
    if (e instanceof ControllerUnavailable) return unavailableResponse(e);
    throw e;
  }
}

/** Typed read for server components; throws a ControllerError on failure. */
export class ControllerError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

export async function readJSON<T>(path: string, timeoutMs: number): Promise<T> {
  let res;
  try {
    res = await controllerRequest({ method: "GET", path, timeoutMs });
  } catch (e) {
    if (e instanceof ControllerUnavailable) {
      const r = unavailableResponse(e);
      throw new ControllerError(r.status, ((await r.json()) as { error: string }).error);
    }
    throw e;
  }
  const mapped = mapControllerResponse(res.status, res.contentType, res.body);
  const body = (await mapped.json()) as unknown;
  if (!mapped.ok) {
    const msg = typeof body === "object" && body && "error" in body ? String((body as { error: unknown }).error) : "request failed";
    throw new ControllerError(mapped.status, msg);
  }
  return body as T;
}

export const MAX_BODY_BYTES = 1024 * 1024;

export type BodyResult = { ok: true; raw: string } | { ok: false; response: Response };

/** Reads a bounded request body that must be exactly one JSON object. */
export async function readJSONObjectBody(req: Request, max = MAX_BODY_BYTES): Promise<BodyResult> {
  const bad = (msg: string, status = 400): BodyResult => ({ ok: false, response: json(status, { error: msg }) });
  const declared = Number(req.headers.get("content-length") ?? "0");
  if (declared > max) return bad("request body too large", 413);
  if (!req.body) return bad("request must contain one JSON object");
  const reader = req.body.getReader();
  const chunks: Uint8Array[] = [];
  let size = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    size += value.byteLength;
    if (size > max) {
      await reader.cancel();
      return bad("request body too large", 413);
    }
    chunks.push(value);
  }
  const raw = Buffer.concat(chunks).toString("utf8");
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return bad("invalid JSON request");
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) {
    return bad("request must contain one JSON object");
  }
  return { ok: true, raw };
}
