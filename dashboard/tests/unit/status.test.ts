import { describe, expect, it } from "vitest";
import type { StreamEvent } from "@/lib/api/types";
import { groupApps } from "@/lib/format";
import { proxySyncFromMessage, proxySyncNext, readinessAdvice, readinessShort, statusFor } from "@/lib/status";
import { previewRows, stageRows } from "@/lib/stream-stages";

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
    [{ domain: "readiness", value: "not_ready", reason: "http_status" }, "not ready · HTTP error", "warning"],
    [{ domain: "readiness", value: "unknown" }, "readiness unknown", "neutral"],
    [{ domain: "proxy-sync", value: "failed" }, "sync failed, retrying", "destructive"],
    [{ domain: "proxy-sync", value: "unchanged" }, "routes unchanged", "neutral"],
    [{ domain: "proxy", value: "pending" }, "pending first sync", "neutral"],
    [{ domain: "outcome", value: "unknown" }, "outcome unknown", "warning"],
  ] as const)("%o", (input, label, role) => {
    expect(statusFor(input)).toMatchObject({ label, role });
  });

  it("readiness: short badge text, meaning and next step; unknown reasons verbatim", () => {
    expect(statusFor({ domain: "readiness", value: "not_ready", reason: "oom_killed" }).label).toBe("not ready · out of memory");
    expect(statusFor({ domain: "readiness", value: "not_ready", reason: "x" }).label).toBe("not ready · x");
    expect(statusFor({ domain: "readiness", value: "unknown", reason: "probe_unavailable" }).label).toBe("readiness unknown · no probe");
    expect(readinessShort("timeout")).toBe("no response");
    expect(readinessAdvice("not_ready", "oom_killed")).toEqual({ meaning: "It was killed for exceeding its memory limit.", next: "Redeploy with more Memory (MiB)." });
    expect(readinessAdvice("ready", "")).toBeNull();
    expect(readinessAdvice("not_ready", "x")).toEqual({ meaning: "The app did not pass the readiness check.", next: "Open the logs." });
    expect(readinessAdvice("unknown", "checker_unavailable")?.next).toBe("Read the controller log.");
  });

  it("proxy sync next steps", () => {
    expect(proxySyncNext("failed")).toBe("Routes update at the next sync, within 30 seconds.");
    expect(proxySyncNext("deferred")).toBe("Routes update at the next sync, within 30 seconds.");
    expect(proxySyncNext("unavailable")).toBe("Routing was not updated; see Proxy routing on the Overview.");
    expect(proxySyncNext("synced")).toBeNull();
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

describe("previewRows", () => {
  it("lists the five deploy stages in order, all pending with no messages (P2-5)", () => {
    const rows = previewRows("deploy");
    expect(rows.map((r) => [r.stage, r.label, r.state])).toEqual([
      ["image", "Pull image", "pending"],
      ["volume", "Volumes", "pending"],
      ["container", "Create container", "pending"],
      ["readiness", "Readiness check", "pending"],
      ["proxy", "Route", "pending"],
    ]);
    expect(rows.every((r) => r.messages.length === 0)).toBe(true);
  });

  it("uses the redeploy stages on redeploy, without rollback until it runs", () => {
    const rows = previewRows("redeploy");
    expect(rows.map((r) => r.stage)).toEqual(["redeploy", "image", "volume", "container", "readiness", "proxy"]);
    expect(rows.every((r) => r.state === "pending" && r.messages.length === 0)).toBe(true);
    expect(rows[0]!.label).toBe("Keep the current version");
  });
});
