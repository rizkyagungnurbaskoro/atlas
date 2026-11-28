import type { ProxyStatus } from "@/lib/api/types";
import { plural, relativeAge, utcClock } from "@/lib/format";
import type { Status } from "@/lib/status";

// What each global proxy state means and what to do next
// (docs/design/polish-v0.2.1.md, P1-2). Pure data so it can be unit
// tested and shared by the overview's attention list and ProxyCard.

/** Text with inline commands: commands render as <code> with a copy button. */
export type CopySegment = { text: string } | { code: string };

/** Splits "Run `atlas init` on the host." into text and code segments. */
export function segments(s: string): CopySegment[] {
  return s
    .split("`")
    .map((part, i) => (i % 2 === 1 ? { code: part } : { text: part }))
    .filter((seg) => ("code" in seg ? seg.code !== "" : seg.text !== ""));
}

/** Plain text of segments (commands without backticks). */
export function plainText(segs: CopySegment[]): string {
  return segs.map((s) => ("code" in s ? s.code : s.text)).join("");
}

export interface ProxyView {
  /** "pending", "in-sync", or the error class. */
  key: string;
  status: Status;
  title: string;
  meaning: string;
  /** Empty when there is nothing to do. */
  next: CopySegment[];
}

type ProxyStateInput = Pick<ProxyStatus, "last_attempt" | "consecutive_failures" | "last_error_class" | "routes">;

// Error classes that stop routing updates: destructive from the first failure.
const STUCK: Record<string, { label: string; title: string; meaning: string; next: string }> = {
  docker_unavailable: {
    label: "Docker unavailable",
    title: "Docker Engine is not answering",
    meaning: "Atlas cannot read containers, so routes are not updated. Routes already in the proxy keep working.",
    next: "On the host, run `docker info`, then start or fix Docker. Atlas retries every 30 seconds.",
  },
  proxy_missing: {
    label: "proxy missing",
    title: "The proxy container is missing",
    meaning: "No container named atlas-proxy exists, so no app hostname answers.",
    next: "Run `atlas init` on the host. Routes return at the next sync, within 30 seconds.",
  },
  proxy_unavailable: {
    label: "proxy stopped",
    title: "The proxy is not running",
    meaning: "atlas-proxy exists but is stopped, so app hostnames do not answer.",
    next: "Run `docker start atlas-proxy` or `atlas init`.",
  },
  proxy_unmanaged: {
    label: "proxy not managed",
    title: "atlas-proxy was not created by Atlas",
    meaning:
      "A container named atlas-proxy has no atlas.proxy=true label, so Atlas will not change it and routes are not updated. This is usually a proxy made by hand from older setup instructions.",
    next: 'Check it with `docker inspect atlas-proxy`. Do not remove it until you know what it is. To replace a hand-made Atlas proxy, see docs/runtime.md, "Replacing an unlabeled proxy".',
  },
};

// Transient error classes: a warning at 1-2 failures, destructive from 3
// (about 90 seconds of periodic failures).
const TRANSIENT: Record<string, { title: string; meaning: string; next: string }> = {
  timeout: {
    title: "Proxy sync timed out",
    meaning: "A sync took longer than 60 seconds and was stopped. Routes from the last success stay active.",
    next: "Atlas retries every 30 seconds. If it keeps failing, check `docker info` and the controller log.",
  },
  sync_failed: {
    title: "Routes could not be updated",
    meaning:
      "The proxy configuration was not updated. If Nginx rejected it, the previous configuration is still active; new or changed apps are not routed yet.",
    next: "Read the controller log line for this sync and run `docker exec atlas-proxy nginx -t`.",
  },
};

export const DEGRADED_AFTER = 3;

export function proxyView(p: ProxyStateInput): ProxyView {
  if (p.last_attempt === null) {
    return {
      key: "pending",
      status: { label: "pending first sync", role: "neutral", icon: "clock" },
      title: "Waiting for the first sync",
      meaning: "The controller started recently and has not synced routes yet.",
      next: segments("None; it runs within 30 seconds. If it stays here, read the controller log."),
    };
  }
  if (p.consecutive_failures <= 0) {
    return {
      key: "in-sync",
      status: { label: "in sync", role: "success", icon: "circle-check" },
      title: "Routes in sync",
      meaning: `${plural(p.routes, "route")} ${p.routes === 1 ? "is" : "are"} active.`,
      next: [],
    };
  }
  const cls = p.last_error_class;
  const stuck = STUCK[cls];
  if (stuck) {
    return { key: cls, status: { label: stuck.label, role: "destructive", icon: "circle-x" }, title: stuck.title, meaning: stuck.meaning, next: segments(stuck.next) };
  }
  const transient = TRANSIENT[cls];
  const degraded = p.consecutive_failures >= DEGRADED_AFTER;
  const status: Status = degraded
    ? { label: "degraded", role: "destructive", icon: "circle-x" }
    : { label: "sync failing, retrying", role: "warning", icon: "triangle-alert" };
  if (transient) return { key: cls, status, title: transient.title, meaning: transient.meaning, next: segments(transient.next) };
  // A class this dashboard does not know yet: say so, verbatim.
  return {
    key: cls || "unknown",
    status,
    title: "Proxy sync is failing",
    meaning: cls ? `The controller reports error class ${cls}.` : "The controller reports failed syncs without an error class.",
    next: segments("Read the controller log."),
  };
}

const TRIGGERS: Record<string, string> = { startup: "controller start", periodic: "periodic check" };

/** "periodic check", "controller start", "after deploy"; null before the first attempt. */
export function triggerLabel(trigger: string): string | null {
  if (!trigger) return null;
  return TRIGGERS[trigger] ?? `after ${trigger}`;
}

/** "Failed 2 times in a row. Last success 10:00:05 UTC (12 min ago)." */
export function failureLine(p: Pick<ProxyStatus, "consecutive_failures" | "last_success">, now: number): string | null {
  if (p.consecutive_failures <= 0) return null;
  const head = `Failed ${plural(p.consecutive_failures, "time")} in a row.`;
  if (!p.last_success) return `${head} No successful sync since the controller started.`;
  const t = new Date(p.last_success).getTime();
  const age = Number.isNaN(t) ? "" : ` (${relativeAge(t, now)})`;
  return `${head} Last success ${utcClock(p.last_success, now)}${age}.`;
}

/** "Last attempt 10:00:35 UTC, periodic check." */
export function attemptLine(p: Pick<ProxyStatus, "last_attempt" | "last_trigger">, now: number): string | null {
  if (!p.last_attempt) return null;
  const trigger = triggerLabel(p.last_trigger);
  return `Last attempt ${utcClock(p.last_attempt, now)}${trigger ? `, ${trigger}` : ""}.`;
}

// Skipped route reasons (reconciliation.md): what it means and what to do.
const SKIPPED: Record<string, { copy: string; next: string }> = {
  "incomplete route labels": { copy: "Its route labels are incomplete.", next: "Redeploy it with Atlas." },
  "invalid route port": { copy: "Its route port is not 1-65535.", next: "Fix the port and redeploy." },
  "invalid app name": { copy: "Its name is not a valid Atlas name.", next: "Redeploy under a valid name." },
  "hostname mismatch": { copy: "Its hostname does not match the configured base domain.", next: "Redeploy it with Atlas, or restore the previous base domain." },
  "duplicate hostname": { copy: "Another container claims the same hostname; all of them are skipped.", next: "Keep the one that serves the app; delete the others with Atlas after checking which is which." },
};

export function skippedCopy(reason: string): { copy: string; next: string } {
  return SKIPPED[reason] ?? { copy: `Skipped: ${reason}.`, next: "Read the controller log." };
}

/**
 * The app name for a skipped route's 12-character container ID, joined
 * with the /apps IDs by prefix; the ID itself when nothing matches.
 */
export function skippedName(container: string, apps: { id: string; name: string }[] | null): string {
  const match = container && apps ? apps.find((a) => a.id.startsWith(container)) : undefined;
  return match ? (match.name.startsWith("/") ? match.name.slice(1) : match.name) : container;
}
