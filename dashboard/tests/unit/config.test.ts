import { describe, expect, it } from "vitest";
import { loadConfig } from "@/lib/server/config";

const hash = "scrypt$N=16384,r=8,p=1$AAAAAAAAAAAAAAAAAAAAAA==$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=";
const token = "a".repeat(64);

describe("loadConfig", () => {
  it("loads defaults", () => {
    const c = loadConfig({ ATLAS_API_TOKEN: token, ATLAS_DASHBOARD_PASSWORD_HASH: hash });
    expect(c.controllerOrigin).toBe("http://127.0.0.1:9000");
    expect(c.apiToken).toBe(token);
  });

  it("requires a token unless auth is disabled", () => {
    expect(() => loadConfig({ ATLAS_DASHBOARD_PASSWORD_HASH: hash })).toThrow(/ATLAS_API_TOKEN is not set/);
    expect(loadConfig({ ATLAS_API_AUTH: "disabled", ATLAS_DASHBOARD_PASSWORD_HASH: hash }).apiToken).toBeNull();
    expect(() => loadConfig({ ATLAS_API_AUTH: "disabled", ATLAS_API_TOKEN: token, ATLAS_DASHBOARD_PASSWORD_HASH: hash })).toThrow();
    expect(() => loadConfig({ ATLAS_API_AUTH: "off", ATLAS_DASHBOARD_PASSWORD_HASH: hash })).toThrow();
  });

  it("rejects invalid tokens without echoing them", () => {
    const bad = "short-secret-value";
    expect(() => loadConfig({ ATLAS_API_TOKEN: bad, ATLAS_DASHBOARD_PASSWORD_HASH: hash })).toThrow(/^(?!.*short-secret-value)/);
    expect(() => loadConfig({ ATLAS_API_TOKEN: token + "\n", ATLAS_DASHBOARD_PASSWORD_HASH: hash })).toThrow();
  });

  it("refuses non-loopback controllers and missing password hash", () => {
    expect(() => loadConfig({ ATLAS_API_TOKEN: token, ATLAS_DASHBOARD_PASSWORD_HASH: hash, ATLAS_CONTROLLER_URL: "http://10.1.1.1:9000" })).toThrow(
      /ATLAS_CONTROLLER_URL/,
    );
    expect(() => loadConfig({ ATLAS_API_TOKEN: token })).toThrow(/PASSWORD_HASH/);
    expect(() => loadConfig({ ATLAS_API_TOKEN: token, ATLAS_DASHBOARD_PASSWORD_HASH: "plaintext" })).toThrow(/PASSWORD_HASH/);
  });
});
