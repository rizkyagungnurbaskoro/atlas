import type { AppSummary, ProxyStatus } from "@/lib/api/types";
import { appName, baseAppName, isPreviousVersion, plural } from "@/lib/format";
import { proxyView, skippedCopy, skippedName } from "@/lib/proxy-copy";
import type { Status, StatusRole } from "@/lib/status";

// The overview's "Needs attention" list (docs/design/polish-v0.2.1.md,
// P1-1). Pure, so the ordering and copy are unit tested. Items only link
// to where the operator acts; destructive actions stay on the app page.

export type AttentionKind = "proxy" | "skipped" | "previous" | "dead" | "restarting" | "paused" | "stopped" | "other";

export interface AttentionItem {
  kind: AttentionKind;
  /** Stable React key. */
  key: string;
  status: Status;
  title: string;
  /** One line of meaning (Docker status verbatim for app states). */
  meaning: string;
  /** Extra lines, e.g. one per skipped route. */
  lines?: string[];
  link: { href: string; label: string };
}

const ROLE_ORDER: Record<StatusRole, number> = { destructive: 0, warning: 1, info: 2, neutral: 3, success: 4 };
// Collapse stopped apps into one item from this many.
export const STOPPED_COLLAPSE = 4;
/** In-page anchor of the overview's Proxy routing card. */
export const PROXY_ANCHOR = "#proxy-routing";

const appHref = (name: string) => `/apps/${encodeURIComponent(name)}`;

/** Current (non-previous) apps with their plain names. */
export function currentApps(apps: AppSummary[]): (AppSummary & { plain: string })[] {
  return apps.map((a) => ({ ...a, plain: appName(a.name) })).filter((a) => !isPreviousVersion(a.plain));
}

export function appCounts(apps: AppSummary[]): { total: number; running: number; notRunning: number } {
  const current = currentApps(apps);
  const running = current.filter((a) => a.state === "running").length;
  return { total: current.length, running, notRunning: current.length - running };
}

/**
 * Attention items from the proxy status and the app list (either may be
 * null when it failed to load), sorted by role (destructive, warning,
 * info, neutral), then system items before apps, then by name.
 */
export function attentionItems(proxy: ProxyStatus | null, apps: AppSummary[] | null): AttentionItem[] {
  const items: { item: AttentionItem; system: boolean; name: string }[] = [];

  if (proxy && proxy.last_attempt !== null && proxy.consecutive_failures > 0) {
    const v = proxyView(proxy);
    items.push({
      system: true,
      name: "0",
      item: { kind: "proxy", key: "proxy", status: v.status, title: v.title, meaning: v.meaning, link: { href: PROXY_ANCHOR, label: "Open Proxy routing" } },
    });
  }

  if (proxy && proxy.skipped > 0) {
    const lines = proxy.skipped_routes.map((r) => {
      const c = skippedCopy(r.reason);
      return `${skippedName(r.container, apps)}: ${c.copy} ${c.next}`;
    });
    const n = proxy.skipped;
    items.push({
      system: true,
      name: "1",
      item: {
        kind: "skipped",
        key: "skipped",
        status: { label: "no route", role: "warning", icon: "triangle-alert" },
        title: `${plural(n, "app")} ${n === 1 ? "has" : "have"} no route`,
        meaning: "The proxy skipped these containers, so their hostnames do not answer.",
        lines,
        link: { href: PROXY_ANCHOR, label: "Open Proxy routing" },
      },
    });
  }

  if (apps) {
    const names = new Set(apps.map((a) => appName(a.name)));
    for (const prev of [...names].filter(isPreviousVersion)) {
      const base = baseAppName(prev);
      const target = names.has(base) ? base : prev;
      items.push({
        system: false,
        name: base,
        item: {
          kind: "previous",
          key: `previous:${base}`,
          status: { label: "previous version", role: "warning", icon: "history" },
          title: `Incomplete redeploy of ${base}`,
          meaning: `${prev} is kept; roll back or delete it.`,
          link: { href: appHref(target), label: `Open ${target}` },
        },
      });
    }

    const stopped: (AppSummary & { plain: string })[] = [];
    for (const a of currentApps(apps)) {
      const n = a.plain;
      const add = (kind: AttentionKind, status: Status, title: string, link: { href: string; label: string }) =>
        items.push({ system: false, name: n, item: { kind, key: `${kind}:${n}`, status, title, meaning: a.status, link } });
      switch (a.state) {
        case "dead":
          add("dead", { label: "dead", role: "destructive", icon: "circle-x" }, `${n} is dead`, { href: appHref(n), label: `Open ${n}` });
          break;
        case "restarting":
          add("restarting", { label: "restarting", role: "warning", icon: "loader" }, `${n} keeps restarting`, { href: `${appHref(n)}#logs`, label: `Open ${n} logs` });
          break;
        case "paused":
          add("paused", { label: "paused", role: "info", icon: "loader" }, `${n} is paused`, { href: appHref(n), label: `Open ${n}` });
          break;
        case "exited":
        case "created":
          stopped.push(a);
          break;
        case "running":
          break;
        default:
          // Any other or future Docker state (for example removing) is
          // never hidden: it is not running.
          add("other", { label: a.state || "unknown", role: "warning", icon: "triangle-alert" }, `${n} is ${a.state || "in an unknown state"}`, { href: appHref(n), label: `Open ${n}` });
      }
    }
    const stoppedStatus: Status = { label: "stopped", role: "neutral", icon: "circle-stop" };
    if (stopped.length >= STOPPED_COLLAPSE) {
      const list = stopped.map((a) => a.plain).sort();
      items.push({
        system: false,
        name: list[0]!,
        item: {
          kind: "stopped",
          key: "stopped",
          status: stoppedStatus,
          title: `${stopped.length} applications are stopped: ${list.join(", ")}`,
          meaning: "They do not serve traffic until you start them.",
          link: { href: "/apps", label: "Open Applications" },
        },
      });
    } else {
      for (const a of stopped) {
        items.push({
          system: false,
          name: a.plain,
          item: { kind: "stopped", key: `stopped:${a.plain}`, status: stoppedStatus, title: `${a.plain} is stopped`, meaning: a.status, link: { href: appHref(a.plain), label: `Open ${a.plain}` } },
        });
      }
    }
  }

  return items
    .sort(
      (a, b) =>
        ROLE_ORDER[a.item.status.role] - ROLE_ORDER[b.item.status.role] ||
        Number(b.system) - Number(a.system) ||
        (a.name < b.name ? -1 : a.name > b.name ? 1 : 0),
    )
    .map((x) => x.item);
}

/** The success line, or null when data is partial (never claim "nothing" then). */
export function nothingLine(proxy: ProxyStatus | null, apps: AppSummary[] | null): string | null {
  if (!proxy || !apps) return null;
  const { total, running } = appCounts(apps);
  // Only claim "running" when it is true for every application.
  if (running !== total) return null;
  const appsPart =
    total === 0 ? "No applications are deployed yet" : total === 1 ? "The 1 application is running" : `All ${total} applications are running`;
  const proxyPart = proxy.last_attempt === null ? "the first route sync is pending" : "routes are in sync";
  return `Nothing needs attention. ${appsPart} and ${proxyPart}.`;
}
