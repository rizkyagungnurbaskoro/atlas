import type { DeploySpec } from "@/lib/api/types";

// Builds a DeploySpec from form input. These checks only give early
// feedback; the controller is the authoritative validator (docs/spec.md).

export interface EnvRow {
  key: string;
  value: string;
  /** The value was cleared after a submit; it must be entered again. */
  cleared?: boolean;
}
export interface VolumeRow {
  name: string;
  container_path: string;
  read_only: boolean;
}
export interface DeployForm {
  name: string;
  image: string;
  host_port: string;
  container_port: string;
  memory_mb: string;
  cpus: string;
  env: EnvRow[];
  volumes: VolumeRow[];
  readiness_path: string;
  readiness_timeout: string;
}

export const emptyForm = (): DeployForm => ({
  name: "",
  image: "",
  host_port: "",
  container_port: "80",
  memory_mb: "256",
  cpus: "0.5",
  env: [],
  volumes: [],
  readiness_path: "",
  readiness_timeout: "",
});

export type BuildResult = { ok: true; spec: DeploySpec } | { ok: false; errors: Partial<Record<string, string>> };

const NAME = /^[a-z][a-z0-9-]{0,39}$/;
const ENV_KEY = /^[A-Za-z_][A-Za-z0-9_]*$/;

function int(s: string): number | null {
  return /^\d+$/.test(s.trim()) ? Number(s.trim()) : null;
}

export function buildSpec(f: DeployForm): BuildResult {
  const errors: Partial<Record<string, string>> = {};
  const name = f.name.trim();
  if (!NAME.test(name)) errors.name = "1-40 lowercase letters, digits or hyphens, starting with a letter";
  else if (name === "atlas-proxy" || name === "atlas-network") errors.name = "This name is reserved by Atlas";
  else if (name.length >= 12 && /^[0-9a-f]+$/.test(name)) {
    errors.name = "Names of 12 or more hex digits are read as container IDs; add a letter outside a-f or a hyphen";
  }

  if (f.image.trim() === "" || /\s/.test(f.image.trim())) errors.image = "Enter an image reference without spaces";

  const hostPort = int(f.host_port);
  if (hostPort === null || hostPort < 1 || hostPort > 65535) errors.host_port = "1-65535";
  const containerPort = int(f.container_port);
  if (containerPort === null || containerPort < 1 || containerPort > 65535) errors.container_port = "1-65535";
  const memory = int(f.memory_mb);
  if (memory === null || memory < 64 || memory > 4096) errors.memory_mb = "64-4096 MiB";
  const cpus = Number(f.cpus);
  if (f.cpus.trim() === "" || !Number.isFinite(cpus) || cpus < 0.1 || cpus > 4) errors.cpus = "0.1-4.0";

  const env: Record<string, string> = Object.create(null) as Record<string, string>;
  f.env.forEach((row, i) => {
    if (row.key === "" && row.value === "") return;
    if (!ENV_KEY.test(row.key)) errors[`env.${i}`] = "Letters, digits and _, not starting with a digit";
    else if (Object.hasOwn(env, row.key)) errors[`env.${i}`] = "Duplicate variable";
    else if (row.cleared && row.value === "") errors[`env.${i}`] = "Enter the value again or remove the variable";
    else if (row.value.includes("\u0000")) errors[`env.${i}`] = "Value contains a NUL byte";
    else env[row.key] = row.value;
  });

  // Error keys use the form row index, so blank rows are skipped, not removed first.
  const volumes: NonNullable<DeploySpec["volumes"]> = [];
  f.volumes.forEach((row, i) => {
    if (row.name === "" && row.container_path === "") return;
    const v = { name: row.name.trim(), container_path: row.container_path.trim(), read_only: row.read_only };
    if (v.name === "" || !v.container_path.startsWith("/")) errors[`volumes.${i}`] = "Name and an absolute container path are required";
    volumes.push(v);
  });

  let readiness: DeploySpec["readiness"];
  const path = f.readiness_path.trim();
  const timeoutRaw = f.readiness_timeout.trim();
  if (path !== "" || timeoutRaw !== "") {
    const timeout = timeoutRaw === "" ? 0 : int(timeoutRaw);
    if (path !== "" && !path.startsWith("/")) errors.readiness_path = "Must start with /";
    if (timeout === null || timeout > 120) errors.readiness_timeout = "0-120 seconds (0 = default 30)";
    readiness = { ...(path ? { path } : {}), timeout_seconds: timeout ?? 0 };
  }

  if (Object.keys(errors).length > 0) return { ok: false, errors };
  const spec: DeploySpec = {
    name,
    image: f.image.trim(),
    host_port: hostPort!,
    container_port: containerPort!,
    memory_mb: memory!,
    cpus,
    ...(Object.keys(env).length ? { env: { ...env } } : {}),
    ...(volumes.length ? { volumes } : {}),
    ...(readiness ? { readiness } : {}),
  };
  return { ok: true, spec };
}
