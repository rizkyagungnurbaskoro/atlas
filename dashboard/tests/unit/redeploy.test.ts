import { describe, expect, it } from "vitest";
import type { StreamEvent } from "@/lib/api/types";
import { finalOutcome } from "@/lib/ndjson";
import { classifyRedeploy, classifyRollback, previousKept, streamProxySync } from "@/lib/redeploy";
import { stageRows } from "@/lib/stream-stages";

const p = (stage: string, message: string): StreamEvent => ({ type: "progress", stage, message });
const streamed = (events: StreamEvent[], ended = true) => ({ events, outcome: finalOutcome(events, ended), requestStatus: null, requestError: null });
const rejected = (status: number, message: string) => ({
  events: [],
  outcome: { state: "error" as const, event: { type: "error" as const, stage: "request", message } },
  requestStatus: status,
  requestError: message,
});

describe("classifyRedeploy", () => {
  it("is running until a final event or the end", () => {
    expect(classifyRedeploy(streamed([p("redeploy", "Redeploying application: hello")], false))).toEqual({ kind: "running" });
  });

  it("success, with and without the previous version kept", () => {
    const ok: StreamEvent = { type: "success", stage: "redeploy", message: "Application redeployed successfully", readiness: "ready" };
    expect(classifyRedeploy(streamed([p("redeploy", "Previous version removed"), ok]))).toMatchObject({ kind: "success", previousKept: false });
    const kept = [p("redeploy", "Warning: previous version kept; remove it with: atlas apps delete hello_previous --yes"), ok];
    expect(classifyRedeploy(streamed(kept))).toMatchObject({ kind: "success", previousKept: true });
  });

  it("an error without rollback changed nothing", () => {
    const err: StreamEvent = { type: "error", stage: "redeploy", message: "Docker image not found in registry" };
    expect(classifyRedeploy(streamed([err]))).toEqual({ kind: "nothing-changed", message: "Docker image not found in registry", status: null });
  });

  it("rollback restored and rollback failed", () => {
    const restored: StreamEvent = { type: "error", stage: "rollback", message: "Redeploy failed; the previous version was restored", rollback: "restored", readiness: "ready" };
    expect(classifyRedeploy(streamed([restored]))).toMatchObject({ kind: "restored", event: restored });
    const failed: StreamEvent = { type: "error", stage: "rollback", message: "Redeploy failed and the previous version was not restored; run: atlas apps rollback hello --yes", rollback: "failed" };
    expect(classifyRedeploy(streamed([failed]))).toEqual({ kind: "rollback-failed", message: failed.message });
  });

  it("refusals before the stream: 503 is shutting down, others changed nothing", () => {
    expect(classifyRedeploy(rejected(503, "Controller is shutting down; retry after it restarts"))).toEqual({
      kind: "shutting-down",
      message: "Controller is shutting down; retry after it restarts",
    });
    expect(classifyRedeploy(rejected(409, "Application operation in progress"))).toEqual({ kind: "nothing-changed", message: "Application operation in progress", status: 409 });
  });

  it("a stream without a final event is unknown", () => {
    expect(classifyRedeploy(streamed([p("redeploy", "Redeploying application: hello")]))).toEqual({ kind: "unknown", requestError: null });
  });
});

describe("stream helpers", () => {
  it("previousKept only looks at redeploy progress", () => {
    expect(previousKept([p("image", "Warning: previous version kept")])).toBe(false);
  });

  it("streamProxySync takes the last proxy message", () => {
    expect(streamProxySync([p("proxy", "Proxy sync failed; it will be retried automatically"), p("proxy", "Proxy routes synchronized")])).toBe("synced");
    expect(streamProxySync([p("image", "x")])).toBeNull();
  });

  it("a restored rollback marks the rollback stage done", () => {
    const events = [
      p("redeploy", "Redeploying application: hello"),
      p("rollback", "Previous version restored: hello"),
      { type: "error", stage: "rollback", message: "Redeploy failed; the previous version was restored", rollback: "restored" } as StreamEvent,
    ];
    const rows = stageRows(events, "redeploy", finalOutcome(events, true));
    expect(rows.find((r) => r.stage === "rollback")?.state).toBe("done");
  });
});

describe("classifyRollback", () => {
  it.each([
    [200, { status: "rolled_back", container_id: "a", removed_container_id: "", proxy_sync: "synced", readiness: "ready", readiness_reason: "" }, "rolled_back"],
    [404, { error: "No previous version to roll back to" }, "nothing"],
    [409, { error: "Both versions exist and the previous one is running; nothing changed; resolve it manually" }, "manual"],
    [409, { error: "A container named hello_previous exists that Atlas does not manage; resolve it manually" }, "manual"],
    [409, { error: "Application operation in progress" }, "busy"],
    [500, { error: "Internal Server Error" }, "error"],
    [504, { error: "controller timed out" }, "unknown"],
    [502, null, "unknown"],
    [200, { status: "something else" }, "unknown"],
  ] as const)("%i %o -> %s", (status, body, kind) => {
    expect(classifyRollback(status, body).kind).toBe(kind);
  });

  it("keeps the Controller message verbatim", () => {
    const message = "The container named hello is not an Atlas-managed version of this application; nothing changed; resolve it manually";
    expect(classifyRollback(409, { error: message })).toEqual({ kind: "manual", message });
  });
});

describe("classifyRedeploy never claims nothing changed after the current version was touched", () => {
  const err = (extra: Partial<StreamEvent>): StreamEvent => ({ type: "error", stage: "redeploy", message: "Redeploy failed", ...extra });
  const run = (events: StreamEvent[]) => ({ events, outcome: finalOutcome(events, true), requestStatus: null, requestError: null });
  it("a rollback-stage error without a rollback field is unknown", () => {
    expect(classifyRedeploy(run([err({ stage: "rollback" })])).kind).toBe("unknown");
  });
  it("an unexpected rollback value is unknown", () => {
    expect(classifyRedeploy(run([err({ rollback: "partial" as never })])).kind).toBe("unknown");
  });
  it("an error after 'Keeping current version as' is unknown", () => {
    const keep: StreamEvent = { type: "progress", stage: "redeploy", message: "Keeping current version as hello_previous" };
    expect(classifyRedeploy(run([keep, err({})])).kind).toBe("unknown");
  });
  it("a plain early error is still nothing-changed", () => {
    expect(classifyRedeploy(run([err({ message: "Docker image not found in registry" })])).kind).toBe("nothing-changed");
  });
});
