import type { RollbackResponse, StreamEvent } from "@/lib/api/types";
import type { StreamOutcome } from "@/lib/ndjson";
import { proxySyncFromMessage } from "@/lib/status";

// Outcome classification for redeploy streams and manual rollback
// (docs/api.md, "Redeploy stream" and "POST /apps/{id}/rollback";
// docs/design/design-system.md, "D3 patterns"). Pure, so the views stay
// thin and every outcome is unit tested.

export interface RedeployRunInput {
  events: StreamEvent[];
  outcome: StreamOutcome;
  requestStatus: number | null;
  requestError: string | null;
}

export type RedeployOutcome =
  | { kind: "running" }
  /** The new version is running; previousKept when the old one could not be removed. */
  | { kind: "success"; event: StreamEvent; previousKept: boolean }
  /** Failed before the current version was taken out of service, or refused before the stream. */
  | { kind: "nothing-changed"; message: string; status: number | null }
  /** 503 before the stream: the Controller is shutting down; nothing was attempted. */
  | { kind: "shutting-down"; message: string }
  /** Failed; the previous version is <name> again. */
  | { kind: "restored"; event: StreamEvent }
  /** Failed and the previous version was not restored: manual rollback needed. */
  | { kind: "rollback-failed"; message: string }
  /** No final event (connection lost, canceled, 504). */
  | { kind: "unknown"; requestError: string | null };

const PREVIOUS_KEPT = "Warning: previous version kept";

/** True when the stream reported that the replaced container was kept. */
export function previousKept(events: StreamEvent[]): boolean {
  return events.some((e) => e.type === "progress" && e.stage === "redeploy" && e.message.startsWith(PREVIOUS_KEPT));
}

/** The proxy_sync value of the last proxy-stage progress message, if any. */
export function streamProxySync(events: StreamEvent[]): string | null {
  for (let i = events.length - 1; i >= 0; i--) {
    const e = events[i]!;
    if (e.type === "progress" && e.stage === "proxy") return proxySyncFromMessage(e.message);
  }
  return null;
}

export function classifyRedeploy(run: RedeployRunInput): RedeployOutcome {
  const { outcome } = run;
  if (outcome.state === "running") return { kind: "running" };
  if (outcome.state === "unknown") return { kind: "unknown", requestError: run.requestError };
  if (outcome.state === "success") return { kind: "success", event: outcome.event, previousKept: previousKept(run.events) };
  const event = outcome.event;
  if (run.requestStatus !== null) {
    if (run.requestStatus === 503) return { kind: "shutting-down", message: event.message };
    return { kind: "nothing-changed", message: event.message, status: run.requestStatus };
  }
  if (event.rollback === "restored") return { kind: "restored", event };
  if (event.rollback === "failed") return { kind: "rollback-failed", message: event.message };
  // "Nothing changed" only when the current version was provably never
  // touched: no rollback stage, no rollback field, and no "Keeping
  // current version as <name>_previous" progress. Otherwise unknown.
  const touched =
    event.stage === "rollback" ||
    event.rollback !== undefined ||
    run.events.some((e) => e.stage === "redeploy" && e.message.startsWith("Keeping current version as "));
  if (touched) return { kind: "unknown", requestError: event.message };
  return { kind: "nothing-changed", message: event.message, status: null };
}

export type RollbackResult =
  | { kind: "rolled_back"; body: RollbackResponse }
  /** 404: no previous version (already restored, removed, or never there). */
  | { kind: "nothing"; message: string }
  /** 409 "...resolve it manually": Atlas changed nothing. */
  | { kind: "manual"; message: string }
  /** 409 Application operation in progress. */
  | { kind: "busy"; message: string }
  | { kind: "error"; status: number; message: string }
  /** Sent, but no Controller answer (504, no JSON body): it may have acted. */
  | { kind: "unknown" };

/** Classifies the answer of POST /api/apps/{name}/rollback. */
export function classifyRollback(status: number, body: unknown): RollbackResult {
  const obj = typeof body === "object" && body !== null ? (body as Record<string, unknown>) : null;
  if (status === 200 && obj?.status === "rolled_back") return { kind: "rolled_back", body: obj as unknown as RollbackResponse };
  const message = typeof obj?.error === "string" ? obj.error : null;
  if (status === 504 || message === null) return { kind: "unknown" };
  if (status === 404) return { kind: "nothing", message };
  if (status === 409 && message === "Application operation in progress") return { kind: "busy", message };
  if (status === 409 && message.endsWith("resolve it manually")) return { kind: "manual", message };
  return { kind: "error", status, message };
}
