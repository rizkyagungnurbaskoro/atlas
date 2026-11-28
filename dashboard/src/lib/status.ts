// Status mapping for StatusIndicator (docs/design/design-system.md,
// "Status mapping"). Pure data so it can be unit tested and shared by
// server and client components. Every status has a text label and an
// icon; color is never the only signal.

export type StatusRole = "success" | "warning" | "destructive" | "info" | "neutral";

export type StatusIcon =
  | "check"
  | "circle-check"
  | "circle-stop"
  | "circle-x"
  | "circle-help"
  | "loader"
  | "heart-pulse"
  | "heart-crack"
  | "triangle-alert"
  | "clock"
  | "unplug"
  | "history";

export interface Status {
  label: string;
  role: StatusRole;
  icon: StatusIcon;
}

export type StatusDomain = "state" | "health" | "readiness" | "proxy-sync" | "proxy" | "previous" | "controller" | "outcome";

export interface StatusInput {
  domain: StatusDomain;
  /** The API value. For "proxy" pass "pending" | "degraded" | "in-sync" (see proxyStatusValue). */
  value: string;
  /** Exit code from inspect; only used for container state "exited". */
  exitCode?: number | undefined;
  /** readiness_reason for "not_ready". */
  reason?: string | undefined;
}

export function containerState(state: string, exitCode?: number): Status {
  switch (state) {
    case "running":
      return { label: "running", role: "success", icon: "circle-check" };
    case "exited":
      if (exitCode !== undefined && exitCode !== 0) return { label: `exited (code ${exitCode})`, role: "destructive", icon: "circle-x" };
      return { label: "stopped", role: "neutral", icon: "circle-stop" };
    case "created":
      return { label: "stopped", role: "neutral", icon: "circle-stop" };
    case "dead":
      return { label: "dead", role: "destructive", icon: "circle-x" };
    case "restarting":
    case "removing":
    case "paused":
      return { label: state, role: "info", icon: "loader" };
    default:
      return { label: state || "unknown", role: "neutral", icon: "circle-help" };
  }
}

export function statusFor({ domain, value, exitCode, reason }: StatusInput): Status {
  switch (domain) {
    case "state":
      return containerState(value, exitCode);
    case "health":
      if (value === "healthy") return { label: "healthy", role: "success", icon: "heart-pulse" };
      if (value === "unhealthy") return { label: "unhealthy", role: "destructive", icon: "heart-crack" };
      if (value === "starting") return { label: "starting", role: "info", icon: "loader" };
      return { label: value, role: "neutral", icon: "circle-help" };
    case "readiness":
      if (value === "ready") return { label: "ready", role: "success", icon: "circle-check" };
      if (value === "not_ready") return { label: reason ? `not ready · ${readinessShort(reason)}` : "not ready", role: "warning", icon: "triangle-alert" };
      return { label: reason ? `readiness unknown · ${readinessShort(reason)}` : "readiness unknown", role: "neutral", icon: "circle-help" };
    case "proxy-sync":
      switch (value) {
        case "synced":
          return { label: "routes synced", role: "success", icon: "circle-check" };
        case "unchanged":
          return { label: "routes unchanged", role: "neutral", icon: "check" };
        case "deferred":
          return { label: "sync deferred, retrying", role: "warning", icon: "clock" };
        case "failed":
          return { label: "sync failed, retrying", role: "destructive", icon: "circle-x" };
        case "unavailable":
          return { label: "sync unavailable", role: "warning", icon: "unplug" };
        default:
          return { label: value, role: "neutral", icon: "circle-help" };
      }
    case "proxy":
      if (value === "pending") return { label: "pending first sync", role: "neutral", icon: "clock" };
      if (value === "degraded") return { label: "degraded", role: "destructive", icon: "circle-x" };
      return { label: "in sync", role: "success", icon: "circle-check" };
    case "previous":
      return { label: value || "previous version", role: "warning", icon: "history" };
    case "controller":
      return value === "online"
        ? { label: "Controller online", role: "success", icon: "circle-check" }
        : { label: "Controller unreachable", role: "destructive", icon: "circle-x" };
    case "outcome":
      return { label: "outcome unknown", role: "warning", icon: "circle-help" };
  }
}

/** Maps a global proxy status to the "proxy" domain value. */
export function proxyStatusValue(p: { last_attempt: string | null; consecutive_failures: number }): "pending" | "degraded" | "in-sync" {
  if (p.last_attempt === null) return "pending";
  if (p.consecutive_failures > 0) return "degraded";
  return "in-sync";
}

/** Maps a proxy-stage progress message to a proxy_sync value. */
export function proxySyncFromMessage(message: string): string | null {
  if (message.startsWith("Proxy routes synchronized")) return "synced";
  if (message.startsWith("Proxy routes already up to date")) return "unchanged";
  if (message.startsWith("Proxy sync deferred")) return "deferred";
  if (message.startsWith("Proxy sync failed")) return "failed";
  if (message.startsWith("Proxy sync unavailable")) return "unavailable";
  return null;
}

// Readiness reasons (polish-v0.2.1.md, P2-2): a short badge text, what it
// means and the next step. Unknown reasons fall back to the raw value.
interface ReadinessCopy {
  short: string;
  meaning: string;
  next: string;
}

const READINESS: Record<string, ReadinessCopy> = {
  exited: { short: "exited", meaning: "The container exited during the check.", next: "Open the logs to see why." },
  oom_killed: { short: "out of memory", meaning: "It was killed for exceeding its memory limit.", next: "Redeploy with more Memory (MiB)." },
  restarting: { short: "crash loop", meaning: "Docker restarted it during the check.", next: "Open the logs." },
  unhealthy: { short: "unhealthy", meaning: "The image's health check reports unhealthy.", next: "Open the logs." },
  timeout: { short: "no response", meaning: "The app did not answer HTTP before the timeout.", next: "Check that it listens on its container port on 0.0.0.0, not 127.0.0.1." },
  http_status: { short: "HTTP error", meaning: "The readiness path kept answering 4xx or 5xx.", next: "Check the readiness path; it must return 2xx or 3xx." },
  proxy_unavailable: { short: "proxy unavailable", meaning: "The proxy could not run the check.", next: "See Proxy routing on the Overview." },
  probe_unavailable: { short: "no probe", meaning: "The proxy image lacks the probe tool.", next: 'Recreate the proxy (docs/runtime.md, "Recreating the proxy").' },
  invalid_route_metadata: { short: "no route", meaning: "Its route labels are invalid or its port is not exposed.", next: "Redeploy it with Atlas." },
  not_on_network: { short: "not on network", meaning: "It has no usable atlas-network address.", next: "Read the controller log." },
  docker_unavailable: { short: "Docker unavailable", meaning: "Docker did not answer.", next: "Run docker info on the host." },
  canceled: { short: "canceled", meaning: "The check was canceled or the container was removed.", next: "Refresh to see the current state." },
  checker_unavailable: { short: "not checked", meaning: "This controller cannot check readiness.", next: "Read the controller log." },
};

/** Short badge text for a readiness_reason; unknown reasons verbatim. */
export function readinessShort(reason: string): string {
  return READINESS[reason]?.short ?? reason;
}

/**
 * One sentence of meaning and the next step for a readiness result, or
 * null when it is ready (nothing to do).
 */
export function readinessAdvice(readiness: string | undefined, reason: string | undefined): { meaning: string; next: string } | null {
  if (!readiness || readiness === "ready") return null;
  const known = reason ? READINESS[reason] : undefined;
  if (known) return { meaning: known.meaning, next: known.next };
  if (readiness === "not_ready") return { meaning: "The app did not pass the readiness check.", next: "Open the logs." };
  return { meaning: "Readiness could not be checked.", next: "Read the controller log." };
}

/** The next step for a per-operation proxy_sync value, or null when routing is fine. */
export function proxySyncNext(value: string | null | undefined): string | null {
  if (value === "failed" || value === "deferred") return "Routes update at the next sync, within 30 seconds.";
  if (value === "unavailable") return "Routing was not updated; see Proxy routing on the Overview.";
  return null;
}
