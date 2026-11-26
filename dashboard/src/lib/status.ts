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
      if (value === "not_ready") return { label: reason ? `not ready: ${reason}` : "not ready", role: "warning", icon: "triangle-alert" };
      return { label: "readiness unknown", role: "neutral", icon: "circle-help" };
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
