import "server-only";
import { controllerRequest, ControllerUnavailable, type ControllerRequest, type ControllerTarget } from "./controller";
import { json } from "./guard";

// Maps controller responses to BFF responses (ADR-0012, section 9).

export const APP_ID_PATTERN = /^[a-z][a-z0-9-]{0,39}(_previous)?$/;

/**
 * App names and <name>_previous only. A hex-only name of 12 or more
 * characters is refused: the controller treats it as a container ID
 * prefix (docs/api.md, Conventions), so it could address another app.
 */
export function validAppId(id: string): boolean {
  if (!APP_ID_PATTERN.test(id)) return false;
  const base = id.endsWith("_previous") ? id.slice(0, -"_previous".length) : id;
  return !(base.length >= 12 && /^[0-9a-f]+$/.test(base));
}

export function unavailableResponse(e: ControllerUnavailable): Response {
  if (e.kind === "timeout") return json(504, { error: "controller timed out" });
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
      throw new ControllerError(e.kind === "timeout" ? 504 : 502, e.kind === "timeout" ? "controller timed out" : "controller unreachable");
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
