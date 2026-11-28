import { describe, expect, it } from "vitest";
import { relativeAge, utcClock } from "@/lib/format";
import { attemptLine, failureLine, plainText, proxyView, segments, skippedCopy, triggerLabel } from "@/lib/proxy-copy";

const base = { last_attempt: "2026-11-26T10:00:35Z", routes: 3, consecutive_failures: 0, last_error_class: "" as const };

describe("proxyView", () => {
  it.each([
    ["docker_unavailable", "Docker unavailable", "Docker Engine is not answering"],
    ["proxy_missing", "proxy missing", "The proxy container is missing"],
    ["proxy_unavailable", "proxy stopped", "The proxy is not running"],
    ["proxy_unmanaged", "proxy not managed", "atlas-proxy was not created by Atlas"],
  ] as const)("%s is destructive from the first failure", (cls, label, title) => {
    expect(proxyView({ ...base, consecutive_failures: 1, last_error_class: cls })).toMatchObject({ status: { label, role: "destructive" }, title });
  });

  it.each(["timeout", "sync_failed"] as const)("%s is a warning at 1-2 failures, degraded from 3", (cls) => {
    expect(proxyView({ ...base, consecutive_failures: 2, last_error_class: cls }).status).toMatchObject({ label: "sync failing, retrying", role: "warning" });
    expect(proxyView({ ...base, consecutive_failures: 3, last_error_class: cls }).status).toMatchObject({ label: "degraded", role: "destructive" });
  });

  it("pending, in sync and an unknown class", () => {
    expect(proxyView({ ...base, last_attempt: null })).toMatchObject({ key: "pending", title: "Waiting for the first sync", status: { role: "neutral" } });
    expect(proxyView(base)).toMatchObject({ key: "in-sync", meaning: "3 routes are active.", next: [] });
    expect(proxyView({ ...base, routes: 1 }).meaning).toBe("1 route is active.");
    expect(proxyView({ ...base, consecutive_failures: 1, last_error_class: "new_class" as never }).meaning).toBe("The controller reports error class new_class.");
  });

  it("the unmanaged next step points at the replacement docs and never at rm -f", () => {
    const next = plainText(proxyView({ ...base, consecutive_failures: 1, last_error_class: "proxy_unmanaged" }).next);
    expect(next).toBe('Check it with docker inspect atlas-proxy. Do not remove it until you know what it is. To replace a hand-made Atlas proxy, see docs/runtime.md, "Replacing an unlabeled proxy".');
    for (const cls of ["docker_unavailable", "proxy_missing", "proxy_unavailable", "proxy_unmanaged", "timeout", "sync_failed"] as const) {
      const v = proxyView({ ...base, consecutive_failures: 5, last_error_class: cls });
      expect(`${v.title} ${v.meaning} ${plainText(v.next)}`).not.toContain("rm -f");
    }
  });
});

describe("copy helpers", () => {
  it("splits commands into code segments", () => {
    expect(segments("Run `atlas init` on the host.")).toEqual([{ text: "Run " }, { code: "atlas init" }, { text: " on the host." }]);
  });

  it("labels triggers", () => {
    expect(triggerLabel("startup")).toBe("controller start");
    expect(triggerLabel("periodic")).toBe("periodic check");
    expect(triggerLabel("deploy")).toBe("after deploy");
    expect(triggerLabel("")).toBeNull();
  });

  it("formats failure and attempt lines", () => {
    const now = Date.parse("2026-11-26T10:12:05Z");
    expect(failureLine({ consecutive_failures: 2, last_success: "2026-11-26T10:00:05Z" }, now)).toBe("Failed 2 times in a row. Last success 10:00:05 UTC (12 min ago).");
    expect(failureLine({ consecutive_failures: 1, last_success: null }, now)).toBe("Failed 1 time in a row. No successful sync since the controller started.");
    expect(failureLine({ consecutive_failures: 0, last_success: null }, now)).toBeNull();
    expect(attemptLine({ last_attempt: "2026-11-26T10:00:35Z", last_trigger: "periodic" }, now)).toBe("Last attempt 10:00:35 UTC, periodic check.");
    expect(attemptLine({ last_attempt: "2026-11-25T10:00:35Z", last_trigger: "" }, now)).toBe("Last attempt 2026-11-25 10:00:35 UTC.");
  });

  it("skipped reasons fall back to the raw value", () => {
    expect(skippedCopy("hostname mismatch").copy).toBe("Its hostname does not match the configured base domain.");
    expect(skippedCopy("something new")).toEqual({ copy: "Skipped: something new.", next: "Read the controller log." });
  });

  it("relative ages and UTC clocks", () => {
    const now = Date.parse("2026-11-26T12:00:00Z");
    expect(relativeAge(now - 2_000, now)).toBe("just now");
    expect(relativeAge(now - 40_000, now)).toBe("40s ago");
    expect(relativeAge(now - 3 * 3_600_000, now)).toBe("3 h ago");
    expect(relativeAge(now - 2 * 86_400_000, now)).toBe("2 days ago");
    expect(utcClock(null, now)).toBe("never");
    expect(utcClock("nope", now)).toBe("unknown");
  });
});
