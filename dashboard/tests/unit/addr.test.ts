import { describe, expect, it } from "vitest";
import { isLoopbackHostHeader, parseControllerURL, parseListenAddr } from "@/lib/server/addr";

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

describe("isLoopbackHostHeader", () => {
  it.each(["localhost", "localhost:3000", "127.0.0.1:8443", "[::1]", "[::1]:3000", "LocalHost:1"])("accepts %s", (h) => {
    expect(isLoopbackHostHeader(h)).toBe(true);
  });
  it.each([null, "", "evil.com", "localhost.evil.com", "127.0.0.1.nip.io", "127.0.0.1:0", "127.0.0.1:abc", "[::1]x", "[::1", "0.0.0.0:3000"])("rejects %s", (h) => {
    expect(isLoopbackHostHeader(h)).toBe(false);
  });
});
