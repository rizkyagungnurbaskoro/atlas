import { describe, expect, it } from "vitest";
import type { StreamEvent } from "@/lib/api/types";
import { groupApps } from "@/lib/format";
import { proxySyncFromMessage, statusFor } from "@/lib/status";
import { stageRows } from "@/lib/stream-stages";

describe("statusFor", () => {
  it.each([
    [{ domain: "state", value: "running" }, "running", "success"],
    [{ domain: "state", value: "exited" }, "stopped", "neutral"],
    [{ domain: "state", value: "exited", exitCode: 0 }, "stopped", "neutral"],
    [{ domain: "state", value: "exited", exitCode: 1 }, "exited (code 1)", "destructive"],
    [{ domain: "state", value: "created" }, "stopped", "neutral"],
    [{ domain: "state", value: "dead" }, "dead", "destructive"],
    [{ domain: "state", value: "restarting" }, "restarting", "info"],
    [{ domain: "state", value: "weird" }, "weird", "neutral"],
    [{ domain: "health", value: "unhealthy" }, "unhealthy", "destructive"],
    [{ domain: "readiness", value: "not_ready", reason: "http_status" }, "not ready: http_status", "warning"],
    [{ domain: "readiness", value: "unknown" }, "readiness unknown", "neutral"],
    [{ domain: "proxy-sync", value: "failed" }, "sync failed, retrying", "destructive"],
    [{ domain: "proxy-sync", value: "unchanged" }, "routes unchanged", "neutral"],
    [{ domain: "proxy", value: "pending" }, "pending first sync", "neutral"],
    [{ domain: "outcome", value: "unknown" }, "outcome unknown", "warning"],
  ] as const)("%o", (input, label, role) => {
    expect(statusFor(input)).toMatchObject({ label, role });
  });

  it("maps proxy progress messages", () => {
    expect(proxySyncFromMessage("Proxy sync failed; it will be retried automatically")).toBe("failed");
    expect(proxySyncFromMessage("Proxy routes already up to date")).toBe("unchanged");
    expect(proxySyncFromMessage("other")).toBeNull();
  });
});

describe("groupApps", () => {
  it("puts a previous version directly under its app", () => {
    const g = groupApps([{ name: "/hello_previous" }, { name: "/hello-api" }, { name: "/hello" }, { name: "/orphan_previous" }]);
    expect(g.map((x) => [x.name, x.app?.name ?? null, x.previous?.name ?? null])).toEqual([
      ["hello", "/hello", "/hello_previous"],
      ["hello-api", "/hello-api", null],
      ["orphan", null, "/orphan_previous"],
    ]);
  });
});

const p = (stage: string, message: string): StreamEvent => ({ type: "progress", stage, message }) as StreamEvent;

describe("stageRows", () => {
  it("tracks the active stage while running and collapses pull lines", () => {
    const events = [p("deployment", "Deployment accepted"), p("image", "Checking image: x"), p("image", "Pulling a"), p("image", "Pulling b"), p("image", "Image ready: x")];
    const rows = stageRows(events, "deploy", { state: "running" });
    expect(rows.map((r) => [r.stage, r.state])).toEqual([
      ["deployment", "done"],
      ["image", "active"],
      ["volume", "pending"],
      ["container", "pending"],
      ["readiness", "pending"],
      ["proxy", "pending"],
    ]);
    expect(rows[1]!.messages).toEqual(["Checking image: x", "Pulling b", "Image ready: x"]);
  });

  it("marks the last stage failed on error and unseen stages not run", () => {
    const final = { type: "error", stage: "deployment", message: "Docker image not found in registry" } as StreamEvent;
    const rows = stageRows([p("deployment", "Deployment accepted"), p("image", "Checking image: x"), final], "deploy", { state: "error", event: final });
    expect(rows.find((r) => r.stage === "image")!.state).toBe("failed");
    expect(rows.find((r) => r.stage === "container")!.state).toBe("skipped");
  });

  it("shows rollback for redeploy only once it appears", () => {
    expect(stageRows([], "redeploy", { state: "running" }).some((r) => r.stage === "rollback")).toBe(false);
    expect(stageRows([p("rollback", "rolling back")], "redeploy", { state: "running" }).some((r) => r.stage === "rollback")).toBe(true);
  });
});
