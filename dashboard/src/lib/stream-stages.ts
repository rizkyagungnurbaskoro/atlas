import type { StreamEvent } from "@/lib/api/types";
import type { StreamOutcome } from "@/lib/ndjson";

// Turns NDJSON progress events into one row per stage, in the API order
// (docs/api.md, "NDJSON streams"). Pure, so StreamTimeline stays a view.

export type StreamKind = "deploy" | "redeploy";
export type StageState = "pending" | "active" | "done" | "failed" | "skipped" | "unknown";

export interface StageRow {
  stage: string;
  label: string;
  state: StageState;
  /** Messages of this stage, consecutive image pull lines collapsed to the latest. */
  messages: string[];
}

const ORDER: Record<StreamKind, string[]> = {
  deploy: ["deployment", "image", "volume", "container", "readiness", "proxy"],
  redeploy: ["redeploy", "image", "volume", "container", "readiness", "rollback", "proxy"],
};

// Shown only once an event for them arrives.
const OPTIONAL = new Set(["rollback"]);

export const STAGE_LABELS: Record<string, string> = {
  deployment: "Deployment",
  redeploy: "Redeploy",
  image: "Image",
  volume: "Volumes",
  container: "Container",
  readiness: "Readiness",
  rollback: "Rollback",
  proxy: "Proxy",
};

export const STATE_LABELS: Record<StageState, string> = {
  pending: "pending",
  active: "in progress",
  done: "done",
  failed: "failed",
  skipped: "not run",
  unknown: "outcome unknown",
};

function isPullLine(message: string): boolean {
  return !/^(Checking image|Using cached image|Image ready)/.test(message);
}

export function stageRows(events: StreamEvent[], kind: StreamKind, outcome: StreamOutcome): StageRow[] {
  const messages = new Map<string, string[]>();
  let last: string | null = null;
  let lastWasPull = false;
  for (const e of events) {
    if (e.type !== "progress") continue;
    const stage = e.stage ?? "deployment";
    const list = messages.get(stage) ?? [];
    const pull = stage === "image" && isPullLine(e.message);
    if (pull && lastWasPull && last === stage && list.length > 0) list[list.length - 1] = e.message;
    else list.push(e.message);
    messages.set(stage, list);
    lastWasPull = pull;
    last = stage;
  }

  const order = [...ORDER[kind]];
  for (const stage of messages.keys()) if (!order.includes(stage)) order.push(stage);

  const ended = outcome.state !== "running";
  const restored = outcome.state === "error" && outcome.event.rollback === "restored";
  return order
    .filter((stage) => !OPTIONAL.has(stage) || messages.has(stage))
    .map((stage) => {
      const msgs = messages.get(stage) ?? [];
      let state: StageState;
      if (msgs.length === 0) {
        if (!ended) state = "pending";
        else if (outcome.state === "error" && last === null && stage === order[0]) state = "failed";
        else state = "skipped";
      } else if (stage !== last) state = "done";
      else if (!ended) state = "active";
      else if (outcome.state === "success" || restored) state = "done";
      else if (outcome.state === "error") state = "failed";
      else state = "unknown";
      return { stage, label: STAGE_LABELS[stage] ?? stage, state, messages: msgs };
    });
}

// Labels for the pre-submit preview (polish-v0.2.1.md, P2-5): what each
// stage does, in the API order. Rollback only runs when needed.
const PREVIEW_LABELS: Record<string, string> = {
  redeploy: "Keep the current version",
  image: "Pull image",
  volume: "Volumes",
  container: "Create container",
  readiness: "Readiness check",
  proxy: "Route",
};

export function previewRows(kind: StreamKind): StageRow[] {
  return ORDER[kind]
    .filter((stage) => !OPTIONAL.has(stage) && (kind === "redeploy" || stage !== "deployment"))
    .map((stage) => ({ stage, label: PREVIEW_LABELS[stage] ?? STAGE_LABELS[stage] ?? stage, state: "pending" as const, messages: [] }));
}
