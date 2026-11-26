import { describe, expect, it } from "vitest";
import { classifyHost, dashboardHost, DEFAULT_DASHBOARD_HOST, parseControllerURL, parseListenAddr, validDashboardHost } from "@/lib/server/addr";

describe("parseListenAddr", () => {
  it.each([
    ["127.0.0.1:3000", "127.0.0.1", 3000],
    ["localhost:3000", "127.0.0.1", 3000],
    ["LOCALHOST:1", "127.0.0.1", 1],
    ["[::1]:65535", "::1", 65535],
  ])("accepts %s", (v, host, port) => {
    expect(parseListenAddr(v)).toEqual({ host, port });
  });

  it.each(["0.0.0.0:3000", "192.168.1.2:3000", ":3000", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:+80", "[::]:3000", "::1:3000", "example.com:80", "127.0.0.2:3000", "[::1]3000"])(
    "rejects %s",
    (v) => {
      expect(() => parseListenAddr(v)).toThrow();
    },
  );

  it("does not echo the rejected value", () => {
    expect(() => parseListenAddr("secret-host:1")).toThrow(/^(?!.*secret-host)/);
  });
});

describe("parseControllerURL", () => {
  it("normalizes localhost", () => {
    expect(parseControllerURL("http://localhost:9000").origin).toBe("http://127.0.0.1:9000");
    expect(parseControllerURL("http://[::1]:9000/").origin).toBe("http://[::1]:9000");
  });
  it.each(["https://127.0.0.1:9000", "http://127.0.0.1", "http://user:pw@127.0.0.1:9000", "http://127.0.0.1:9000/x", "http://127.0.0.1:9000?a", "http://10.0.0.1:9000", "http://127.0.0.1:9000#f"])(
    "rejects %s",
    (v) => {
      expect(() => parseControllerURL(v)).toThrow();
    },
  );
});

describe("dashboard host", () => {
  it("accepts names with an underscore label under .localhost only", () => {
    for (const ok of ["atlas_dashboard.localhost", "my_atlas.localhost", "_a.localhost"]) expect(validDashboardHost(ok), ok).toBe(true);
    for (const bad of ["dashboard.localhost", "atlas-dashboard.localhost", "a_b.c.localhost", "atlas_dashboard.example.com", "Atlas_Dashboard.localhost", "atlas_dashboard.localhost.", "localhost", ""]) {
      expect(validDashboardHost(bad), bad).toBe(false);
    }
    expect(dashboardHost({})).toBe(DEFAULT_DASHBOARD_HOST);
    expect(() => dashboardHost({ ATLAS_DASHBOARD_HOST: "dashboard.localhost" })).toThrow();
  });

  it("classifies Host headers", () => {
    const h = DEFAULT_DASHBOARD_HOST;
    expect(classifyHost(`${h}:3000`, h)).toBe("dashboard");
    expect(classifyHost(h, h)).toBe("dashboard");
    expect(classifyHost("ATLAS_DASHBOARD.LOCALHOST:8443", h)).toBe("dashboard");
    for (const l of ["127.0.0.1:3000", "localhost:3000", "[::1]:3000", "localhost"]) expect(classifyHost(l, h), l).toBe("loopback");
    for (const o of [null, "", "evil.example", `${h}.evil.example`, `x${h}`, `${h}:0`, `${h}:abc`, "127.0.0.1:99999", "[::1", "hello.localhost:8080"]) {
      expect(classifyHost(o, h), String(o)).toBe("other");
    }
  });
});
