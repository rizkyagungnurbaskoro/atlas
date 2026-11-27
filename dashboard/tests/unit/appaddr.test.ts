import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { appURL } from "@/lib/appurl";
import { baseDomainError, loadAppAddressing, proxyPort } from "@/lib/server/appaddr";
import { loadConfig } from "@/lib/server/config";

// The same vectors internal/appaddr's TestSharedVectors runs.
const vectors = JSON.parse(readFileSync(fileURLToPath(new URL("../../../internal/appaddr/testdata/addr_vectors.json", import.meta.url)), "utf8")) as {
  base_domain: { accept: string[]; reject: string[] };
  proxy_addr: { accept: [string, number][]; reject: string[] };
  app_url: [string, string, number, string][];
};

describe("shared vectors with internal/appaddr", () => {
  it.each(vectors.base_domain.accept)("base domain accepts %j", (v) => expect(baseDomainError(v)).toBeNull());
  it.each(vectors.base_domain.reject)("base domain rejects %j", (v) => expect(baseDomainError(v)).not.toBeNull());
  it.each(vectors.proxy_addr.accept)("proxy addr accepts %j", (v, port) => expect(proxyPort(v)).toBe(port));
  it.each(vectors.proxy_addr.reject)("proxy addr rejects %j", (v) => expect(() => proxyPort(v)).toThrow());
  it.each(vectors.app_url)("appURL(%s, %s, %d)", (name, base, port, want) => expect(appURL(name, { baseDomain: base, proxyPort: port })).toBe(want));
});

describe("appURL", () => {
  it("gives no URL for names that are not routed", () => {
    for (const n of ["hello_previous", "Hello", "", "a".repeat(41), "a.b"]) expect(appURL(n, { baseDomain: "localhost", proxyPort: 8080 })).toBeNull();
  });
});

describe("loadAppAddressing", () => {
  it("defaults to localhost and the default proxy port", () => {
    expect(loadAppAddressing({})).toEqual({ baseDomain: "localhost", proxyPort: 8080 });
  });
  it("reads custom values", () => {
    expect(loadAppAddressing({ ATLAS_BASE_DOMAIN: "apps.home.arpa", ATLAS_PROXY_ADDR: "[::1]:80" })).toEqual({ baseDomain: "apps.home.arpa", proxyPort: 80 });
  });
  it("treats a set but empty value as invalid, never as the default", () => {
    expect(() => loadAppAddressing({ ATLAS_BASE_DOMAIN: "" })).toThrow(/ATLAS_BASE_DOMAIN/);
    expect(() => loadAppAddressing({ ATLAS_PROXY_ADDR: "" })).toThrow(/ATLAS_PROXY_ADDR/);
  });
  it("fails closed without echoing the value", () => {
    expect(() => loadAppAddressing({ ATLAS_BASE_DOMAIN: "secret-marker.invalid" })).toThrow(/^(?!.*secret-marker).*ATLAS_BASE_DOMAIN/);
    expect(() => loadAppAddressing({ ATLAS_PROXY_ADDR: "10.9.8.7:8080" })).toThrow(/^(?!.*10\.9\.8\.7).*ATLAS_PROXY_ADDR/);
  });
  it("is part of the dashboard configuration and refuses to start when invalid", () => {
    const base = { ATLAS_API_TOKEN: "a".repeat(64), ATLAS_DASHBOARD_PASSWORD_HASH: "scrypt$N=16384,r=8,p=1$AAAAAAAAAAAAAAAAAAAAAA==$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" };
    expect(loadConfig(base).addressing).toEqual({ baseDomain: "localhost", proxyPort: 8080 });
    expect(loadConfig({ ...base, ATLAS_BASE_DOMAIN: "apps.test", ATLAS_PROXY_ADDR: "127.0.0.1:18080" }).addressing).toEqual({ baseDomain: "apps.test", proxyPort: 18080 });
    expect(() => loadConfig({ ...base, ATLAS_PROXY_ADDR: "0.0.0.0:8080" })).toThrow(/ATLAS_PROXY_ADDR/);
  });
});
