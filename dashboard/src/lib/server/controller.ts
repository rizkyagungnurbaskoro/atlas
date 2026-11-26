import "server-only";
import http from "node:http";
import { Readable } from "node:stream";
import { config } from "./config";

// The only module that talks to the Atlas controller. Each request is
// built from a fresh header set (Authorization, Accept, and
// Content-Type only when a body is sent). Incoming browser headers are
// never copied, so the controller never sees Origin, Sec-Fetch-* or
// Cookie, which it would refuse (cmd/controller/security.go).

export interface ControllerTarget {
  host: string;
  port: number;
  token: string | null;
}

export interface ControllerRequest {
  method: "GET" | "POST" | "DELETE";
  path: string;
  /** Raw JSON body. Omitted for body-less calls: no Content-Type is sent. */
  body?: string;
  accept?: string;
  timeoutMs: number;
  signal?: AbortSignal;
}

export interface ControllerResponse {
  status: number;
  contentType: string;
  body: string;
}

export class ControllerUnavailable extends Error {
  /**
   * unreachable: the connection was never made, so nothing was sent.
   * no_answer: connected (the request may have been received) but the
   * connection failed before a response; the outcome is unknown.
   */
  constructor(readonly kind: "unreachable" | "no_answer" | "timeout" | "aborted" | "too_large") {
    super(`controller ${kind}`);
  }
}

const MAX_RESPONSE_BYTES = 4 * 1024 * 1024;

export function defaultTarget(): ControllerTarget {
  const c = config();
  return { host: c.controllerHost, port: c.controllerPort, token: c.apiToken };
}

function buildHeaders(t: ControllerTarget, req: ControllerRequest): http.OutgoingHttpHeaders {
  const headers: http.OutgoingHttpHeaders = {
    Accept: req.accept ?? "application/json",
  };
  if (t.token !== null) headers.Authorization = `Bearer ${t.token}`;
  if (req.body !== undefined) {
    headers["Content-Type"] = "application/json";
    headers["Content-Length"] = Buffer.byteLength(req.body);
  }
  return headers;
}

interface Opened {
  res: http.IncomingMessage;
  /** Why the request was ended early, if it was (timeout or abort). */
  endedBy: () => ControllerUnavailable["kind"] | null;
}

function open(t: ControllerTarget, req: ControllerRequest): Promise<Opened> {
  return new Promise((resolve, reject) => {
    if (req.signal?.aborted) {
      reject(new ControllerUnavailable("aborted"));
      return;
    }
    const r = http.request({
      host: t.host,
      port: t.port,
      method: req.method,
      path: req.path,
      headers: buildHeaders(t, req),
      // Host header must be a loopback literal to pass the controller's check.
      setHost: true,
      agent: false,
    });
    let connected = false;
    r.once("socket", (s) => {
      if (!s.connecting) connected = true;
      else s.once("connect", () => (connected = true));
    });
    let settled = false;
    let endedBy: ControllerUnavailable["kind"] | null = null;
    const fail = (e: ControllerUnavailable) => {
      endedBy = e.kind;
      if (settled) {
        r.destroy(e);
        return;
      }
      settled = true;
      r.destroy();
      reject(e);
    };
    const timer = setTimeout(() => fail(new ControllerUnavailable("timeout")), req.timeoutMs);
    const onAbort = () => fail(new ControllerUnavailable("aborted"));
    req.signal?.addEventListener("abort", onAbort, { once: true });
    r.on("response", (res) => {
      settled = true;
      res.once("close", () => {
        clearTimeout(timer);
        req.signal?.removeEventListener("abort", onAbort);
      });
      resolve({ res, endedBy: () => endedBy });
    });
    r.on("error", () => {
      clearTimeout(timer);
      req.signal?.removeEventListener("abort", onAbort);
      if (!settled) {
        settled = true;
        reject(new ControllerUnavailable(req.signal?.aborted ? "aborted" : connected ? "no_answer" : "unreachable"));
      }
    });
    r.end(req.body);
  });
}

/** Sends a request and buffers the (bounded) response. */
export async function controllerRequest(
  req: ControllerRequest,
  target: ControllerTarget = defaultTarget(),
): Promise<ControllerResponse> {
  const { res, endedBy } = await open(target, req);
  const chunks: Buffer[] = [];
  let size = 0;
  try {
    for await (const chunk of res) {
      size += (chunk as Buffer).length;
      if (size > MAX_RESPONSE_BYTES) {
        res.destroy();
        throw new ControllerUnavailable("too_large");
      }
      chunks.push(chunk as Buffer);
    }
  } catch (e) {
    if (e instanceof ControllerUnavailable) throw e;
    throw new ControllerUnavailable(endedBy() ?? (req.signal?.aborted ? "aborted" : "unreachable"));
  }
  return {
    status: res.statusCode ?? 502,
    contentType: String(res.headers["content-type"] ?? ""),
    body: Buffer.concat(chunks).toString("utf8"),
  };
}

export interface ControllerStream {
  status: number;
  contentType: string;
  body: ReadableStream<Uint8Array>;
}

/**
 * Opens a streaming request. Aborting `signal` destroys the upstream
 * connection, which cancels the operation in the controller.
 */
export async function controllerStream(
  req: ControllerRequest,
  target: ControllerTarget = defaultTarget(),
): Promise<ControllerStream> {
  const { res } = await open(target, req);
  const onAbort = () => res.destroy();
  req.signal?.addEventListener("abort", onAbort, { once: true });
  res.once("close", () => req.signal?.removeEventListener("abort", onAbort));
  return {
    status: res.statusCode ?? 502,
    contentType: String(res.headers["content-type"] ?? ""),
    body: Readable.toWeb(res) as ReadableStream<Uint8Array>,
  };
}
