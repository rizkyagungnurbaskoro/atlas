import type { StreamEvent } from "@/lib/api/types";

export const MAX_LINE_BYTES = 64 * 1024;

export type StreamItem = { kind: "event"; event: StreamEvent } | { kind: "invalid" };

function isStreamEvent(v: unknown): v is StreamEvent {
  if (typeof v !== "object" || v === null) return false;
  const o = v as Record<string, unknown>;
  return (o.type === "progress" || o.type === "error" || o.type === "success") && typeof o.message === "string";
}

/**
 * Parses an NDJSON body into events. Lines over MAX_LINE_BYTES and
 * lines that are not events are reported as invalid, never thrown, so
 * a hostile or broken stream cannot crash the page.
 */
export async function* readNDJSON(body: ReadableStream<Uint8Array>): AsyncGenerator<StreamItem> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buf = "";
  let skipping = false;
  const parse = (line: string): StreamItem | null => {
    if (line.trim() === "") return null;
    if (line.length > MAX_LINE_BYTES / 3 && new TextEncoder().encode(line).byteLength > MAX_LINE_BYTES) return { kind: "invalid" };
    try {
      const v: unknown = JSON.parse(line);
      return isStreamEvent(v) ? { kind: "event", event: v } : { kind: "invalid" };
    } catch {
      return { kind: "invalid" };
    }
  };
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      buf += decoder.decode(value, { stream: true });
      let nl: number;
      while ((nl = buf.indexOf("\n")) >= 0) {
        const line = buf.slice(0, nl);
        buf = buf.slice(nl + 1);
        if (skipping) {
          skipping = false;
          continue;
        }
        const item = parse(line);
        if (item) yield item;
      }
      // Cheap test first (a UTF-16 unit is 1-3 UTF-8 bytes), exact after.
      if (buf.length > MAX_LINE_BYTES / 3 && new TextEncoder().encode(buf).byteLength > MAX_LINE_BYTES) {
        if (!skipping) yield { kind: "invalid" };
        skipping = true;
        buf = "";
      }
    }
    buf += decoder.decode();
    if (!skipping) {
      const item = parse(buf);
      if (item) yield item;
    }
  } finally {
    reader.releaseLock();
  }
}

export type StreamOutcome =
  | { state: "running" }
  | { state: "success"; event: StreamEvent }
  | { state: "error"; event: StreamEvent }
  | { state: "unknown" };

/** The outcome after the stream ended: exactly one final event, or unknown. */
export function finalOutcome(events: StreamEvent[], ended: boolean): StreamOutcome {
  const final = events.find((e) => e.type === "success" || e.type === "error");
  if (final) return { state: final.type === "success" ? "success" : "error", event: final };
  return ended ? { state: "unknown" } : { state: "running" };
}
