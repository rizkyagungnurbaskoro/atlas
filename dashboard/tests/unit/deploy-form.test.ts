import { describe, expect, it } from "vitest";
import { buildSpec, emptyForm } from "@/lib/deploy-form";

const valid = { ...emptyForm(), name: "hello", image: "nginx:1.30-alpine", host_port: "8081", container_port: "80" };

describe("buildSpec", () => {
  it("builds a minimal spec", () => {
    expect(buildSpec(valid)).toEqual({
      ok: true,
      spec: { name: "hello", image: "nginx:1.30-alpine", host_port: 8081, container_port: 80, memory_mb: 256, cpus: 0.5 },
    });
  });

  it("includes env, volumes and readiness", () => {
    const r = buildSpec({
      ...valid,
      env: [{ key: "DB_URL", value: "postgres://x" }, { key: "", value: "" }],
      volumes: [{ name: "hello-data", container_path: "/data", read_only: false }],
      readiness_path: "/healthz",
      readiness_timeout: "60",
    });
    expect(r.ok && r.spec).toMatchObject({
      env: { DB_URL: "postgres://x" },
      volumes: [{ name: "hello-data", container_path: "/data", read_only: false }],
      readiness: { path: "/healthz", timeout_seconds: 60 },
    });
  });

  it.each([
    ["name", { name: "Hello" }],
    ["name", { name: "atlas-proxy" }],
    ["image", { image: "nginx latest" }],
    ["host_port", { host_port: "70000" }],
    ["memory_mb", { memory_mb: "32" }],
    ["cpus", { cpus: "8" }],
    ["readiness_path", { readiness_path: "healthz" }],
    ["readiness_timeout", { readiness_timeout: "500" }],
  ])("flags %s", (field, patch) => {
    const r = buildSpec({ ...valid, ...patch });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors[field]).toBeDefined();
  });

  it("accepts env keys that name Object prototype members", () => {
    const r = buildSpec({ ...valid, env: [{ key: "constructor", value: "a" }, { key: "toString", value: "b" }, { key: "__proto__", value: "c" }] });
    expect(r.ok).toBe(true);
    if (r.ok) expect(Object.keys(r.spec.env!)).toEqual(["constructor", "toString", "__proto__"]);
  });

  it("refuses names that the controller would read as container IDs", () => {
    const r = buildSpec({ ...valid, name: "deadbeefcafe" });
    expect(r.ok).toBe(false);
    expect(buildSpec({ ...valid, name: "deadbeefcaf" }).ok).toBe(true);
  });

  it("flags bad and duplicate env keys", () => {
    const r = buildSpec({ ...valid, env: [{ key: "1BAD", value: "x" }, { key: "A", value: "1" }, { key: "A", value: "2" }] });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.errors["env.0"]).toBeDefined();
      expect(r.errors["env.2"]).toMatch(/Duplicate/);
    }
  });

  it("keys volume errors by form row, skipping blank rows", () => {
    const r = buildSpec({
      ...valid,
      volumes: [
        { name: "", container_path: "", read_only: false },
        { name: "data", container_path: "relative", read_only: false },
      ],
    });
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.errors["volumes.1"]).toBeDefined();
      expect(r.errors["volumes.0"]).toBeUndefined();
    }
  });
});

describe("cleared env values", () => {
  it("a row whose value was cleared after a submit must be re-entered or removed", () => {
    const r = buildSpec({ ...valid, env: [{ key: "TOKEN", value: "", cleared: true }] });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors["env.0"]).toMatch(/Enter the value again/);
    expect(buildSpec({ ...valid, env: [{ key: "TOKEN", value: "new", cleared: true }] }).ok).toBe(true);
    // A never-filled empty value is still allowed (an explicit empty variable).
    expect(buildSpec({ ...valid, env: [{ key: "EMPTY", value: "" }] }).ok).toBe(true);
  });
});
