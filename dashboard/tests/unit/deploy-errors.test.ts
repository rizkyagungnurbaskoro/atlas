import { describe, expect, it } from "vitest";
import { fieldForControllerMessage } from "@/lib/deploy-errors";
import { emptyForm, type DeployForm } from "@/lib/deploy-form";

const form: DeployForm = {
  ...emptyForm(),
  name: "hello",
  image: "nginx",
  host_port: "8081",
  env: [
    { key: "OK", value: "" },
    { key: "BAD-KEY", value: "" },
  ],
  volumes: [
    { name: "", container_path: "", read_only: false },
    { name: "data", container_path: "/data", read_only: false },
    { name: "proc", container_path: "/proc", read_only: false },
    { name: "dup", container_path: "/data", read_only: false },
  ],
};

// Messages exactly as docs/spec.md and internal/docker/validation.go write them.
describe("fieldForControllerMessage", () => {
  it.each([
    ["invalid application name: use 1-40 lowercase letters, numbers, or hyphens; start with a letter", "name"],
    ["invalid application name: atlas-proxy is reserved by Atlas", "name"],
    ["Docker image cannot be empty", "image"],
    ["Docker image contains invalid whitespace", "image"],
    ["host port must be between 1 and 65535", "host_port"],
    ["host_port is reserved by Atlas: it is the controller's or the proxy's port; choose another host port", "host_port"],
    ["container port must be between 1 and 65535", "container_port"],
    ["memory must be between 64 and 4096 MiB", "memory_mb"],
    ["CPUs must be between 0.1 and 4.0", "cpus"],
    ['invalid environment variable name: "BAD-KEY"', "env.1"],
    ['environment variable "OK" contains a null byte', "env.0"],
    ['invalid volume name: "data"', "volumes.1"],
    ['volume "data" requires an absolute container path', "volumes.1"],
    ['invalid container path for volume "data"', "volumes.1"],
    ['volume "proc" cannot mount to reserved path "/proc"', "volumes.2"],
    ['duplicate volume container path: "/data"', "volumes.3"],
    ["invalid readiness path: must start with / and use at most 256 URL path or query characters (no spaces, control characters, or #)", "readiness_path"],
    ["readiness timeout must be between 1 and 120 seconds (0 selects the default)", "readiness_timeout"],
  ])("%s -> %s", (message, field) => {
    expect(fieldForControllerMessage(message, form)).toBe(field);
  });

  it.each([
    "invalid JSON request",
    "request must contain one JSON object",
    "Application operation in progress",
    'invalid environment variable name: "NOT_IN_FORM"',
    'invalid volume name: "missing"',
    "invalid environment variable name: not-quoted",
    "something new from a later controller",
  ])("leaves %s to the summary", (message) => {
    expect(fieldForControllerMessage(message, form)).toBeNull();
  });
});
