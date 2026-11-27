/** Docker names carry a leading "/". */
export function appName(dockerName: string): string {
  return dockerName.startsWith("/") ? dockerName.slice(1) : dockerName;
}

const PREVIOUS_SUFFIX = "_previous";

export function isPreviousVersion(name: string): boolean {
  return name.endsWith(PREVIOUS_SUFFIX);
}

/** "hello_previous" -> "hello"; other names unchanged. */
export function baseAppName(name: string): string {
  return isPreviousVersion(name) ? name.slice(0, -PREVIOUS_SUFFIX.length) : name;
}

export function formatTime(value: string | null | undefined): string {
  if (!value) return "never";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "unknown" : d.toISOString().replace("T", " ").replace(/\.\d+Z$/, " UTC");
}

/**
 * "10:00:05 UTC" on the same UTC day as `now`, else "2026-11-26 10:00:05 UTC".
 * "never" for null, "unknown" for an unparsable value.
 */
export function utcClock(value: string | null | undefined, now: number): string {
  if (!value) return "never";
  const d = new Date(value);
  if (Number.isNaN(d.getTime())) return "unknown";
  const iso = d.toISOString();
  const sameDay = iso.slice(0, 10) === new Date(now).toISOString().slice(0, 10);
  return `${sameDay ? iso.slice(11, 19) : `${iso.slice(0, 10)} ${iso.slice(11, 19)}`} UTC`;
}

/** "just now", "40s ago", "12 min ago", "3 h ago", "2 days ago". */
export function relativeAge(ms: number, now: number): string {
  const s = Math.max(0, Math.round((now - ms) / 1000));
  if (s < 5) return "just now";
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h} h ago`;
  const d = Math.floor(h / 24);
  return `${d} day${d === 1 ? "" : "s"} ago`;
}

/** "1 application", "3 applications". */
export function plural(n: number, one: string, many = `${one}s`): string {
  return `${n} ${n === 1 ? one : many}`;
}

/**
 * When a server component rendered its data, for "Updated Xs ago". Every
 * dashboard page is rendered per request (force-dynamic).
 */
export function renderTime(): number {
  return Date.now();
}

/** Local wall-clock time, 24h, for "last updated" texts. */
export function clockTime(ms: number): string {
  return new Date(ms).toLocaleTimeString("en-GB", { hour12: false });
}

/** "4s ago", "3 min ago". */
export function ago(ms: number, now: number): string {
  const s = Math.max(0, Math.round((now - ms) / 1000));
  if (s < 5) return "just now";
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} min ago`;
  return `at ${clockTime(ms)}`;
}

export interface AppGroup<T> {
  name: string;
  app: T | null;
  previous: T | null;
}

/**
 * Groups an app list so a "<name>_previous" container sits directly
 * under "<name>" (sorted by base name, then by full name, so "hello-api"
 * never lands between "hello" and "hello_previous").
 */
export function groupApps<T extends { name: string }>(apps: T[]): AppGroup<T>[] {
  const groups = new Map<string, AppGroup<T>>();
  for (const a of apps) {
    const name = appName(a.name);
    const base = baseAppName(name);
    const g = groups.get(base) ?? { name: base, app: null, previous: null };
    if (isPreviousVersion(name)) g.previous = a;
    else g.app = a;
    groups.set(base, g);
  }
  return [...groups.values()].sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
}
