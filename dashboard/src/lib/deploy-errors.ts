import type { DeployForm } from "@/lib/deploy-form";

// Maps a Controller 400 validation message (docs/spec.md, "Fields"; and
// docs/api.md, POST /deploy) to the deploy form field it is about. The
// Controller stays the authoritative validator; this only decides where
// its message is shown. Unknown messages map to null (summary only).

/** Form error keys, as used by buildSpec: a field name, "env.<i>" or "volumes.<i>". */
export type FieldKey = keyof Omit<DeployForm, "env" | "volumes"> | `env.${number}` | `volumes.${number}`;

// Go formats names with %q: a JSON-compatible double-quoted string for
// the characters these rules allow.
function quoted(message: string, prefix: string, suffix = ""): string | null {
  if (!message.startsWith(prefix)) return null;
  let rest = message.slice(prefix.length);
  if (suffix) {
    const at = rest.lastIndexOf(suffix);
    if (at < 0) return null;
    rest = rest.slice(0, at);
  }
  try {
    const v: unknown = JSON.parse(rest);
    return typeof v === "string" ? v : null;
  } catch {
    return null;
  }
}

function envRow(form: DeployForm, key: string | null): FieldKey | null {
  if (key === null) return null;
  const i = form.env.findIndex((r) => r.key === key);
  return i >= 0 ? `env.${i}` : null;
}

function volumeRowByName(form: DeployForm, name: string | null): FieldKey | null {
  if (name === null) return null;
  const i = form.volumes.findIndex((v) => v.name.trim() === name);
  return i >= 0 ? `volumes.${i}` : null;
}

export function fieldForControllerMessage(message: string, form: DeployForm): FieldKey | null {
  const m = message.trim();
  if (m.startsWith("invalid application name")) return "name";
  if (m.startsWith("Docker image ")) return "image";
  if (m.startsWith("host port ") || m.startsWith("host_port is reserved")) return "host_port";
  if (m.startsWith("container port ")) return "container_port";
  if (m.startsWith("memory must be")) return "memory_mb";
  if (m.startsWith("CPUs must be")) return "cpus";
  if (m.startsWith("invalid environment variable name: ")) return envRow(form, quoted(m, "invalid environment variable name: "));
  if (m.startsWith("environment variable ")) return envRow(form, quoted(m, "environment variable ", " contains a null byte"));
  if (m.startsWith("invalid volume name: ")) return volumeRowByName(form, quoted(m, "invalid volume name: "));
  if (m.startsWith("invalid container path for volume ")) return volumeRowByName(form, quoted(m, "invalid container path for volume "));
  if (m.startsWith("volume ") && m.includes(" requires an absolute container path")) {
    return volumeRowByName(form, quoted(m, "volume ", " requires an absolute container path"));
  }
  if (m.startsWith("volume ") && m.includes(" cannot mount to reserved path ")) {
    return volumeRowByName(form, quoted(m, "volume ", m.slice(m.lastIndexOf(" cannot mount to reserved path "))));
  }
  if (m.startsWith("duplicate volume container path: ")) {
    const p = quoted(m, "duplicate volume container path: ");
    if (p === null) return null;
    // The second row with that path is the duplicate.
    const rows = form.volumes.map((v, i) => [v.container_path.trim(), i] as const).filter(([path]) => path === p);
    const last = rows.at(-1);
    return last ? `volumes.${last[1]}` : null;
  }
  if (m.startsWith("invalid readiness path")) return "readiness_path";
  if (m.startsWith("readiness timeout ")) return "readiness_timeout";
  return null;
}
