/** Docker names carry a leading "/". */
export function appName(dockerName: string): string {
  return dockerName.startsWith("/") ? dockerName.slice(1) : dockerName;
}

export function isPreviousVersion(name: string): boolean {
  return name.endsWith("_previous");
}

export type Tone = "success" | "warning" | "destructive" | "default";

export function stateTone(state: string): Tone {
  switch (state) {
    case "running":
      return "success";
    case "restarting":
    case "paused":
    case "created":
      return "warning";
    case "exited":
    case "dead":
      return "destructive";
    default:
      return "default";
  }
}

export function formatTime(value: string | null | undefined): string {
  if (!value) return "never";
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? "unknown" : d.toISOString().replace("T", " ").replace(/\.\d+Z$/, " UTC");
}
