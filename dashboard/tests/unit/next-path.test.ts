import { describe, expect, it } from "vitest";
import { expiredLoginURL, safeNextPath } from "@/lib/next-path";

describe("safeNextPath", () => {
  it.each(["/", "/apps", "/apps/hello", "/apps/hello_previous", "/deploy", "/apps/hello-api"])("accepts %s", (p) => {
    expect(safeNextPath(p)).toBe(p);
  });

  it.each([
    ["empty", ""],
    ["null", null],
    ["undefined", undefined],
    ["protocol-relative", "//evil.example"],
    ["protocol-relative path", "//evil.example/apps"],
    ["backslash authority", "/\\evil.example"],
    ["double backslash", "\\\\evil.example"],
    ["single backslash", "\\evil.example"],
    ["absolute http URL", "http://evil.example/"],
    ["absolute https URL", "https://evil.example"],
    ["javascript scheme", "javascript:alert(1)"],
    ["data scheme", "data:text/html,x"],
    ["scheme-less host", "evil.example"],
    ["relative path", "apps"],
    ["encoded slash", "/%2F%2Fevil.example"],
    ["encoded backslash", "/%5Cevil.example"],
    ["query", "/apps?x=1"],
    ["fragment", "/apps#x"],
    ["tab", "/\t/evil.example"],
    ["newline", "/apps\n"],
    ["space", "/apps hello"],
    ["userinfo", "/@evil.example"],
    ["colon", "/a:b"],
    ["bad escape", "/%zz"],
    ["login loop", "/login"],
    ["api route", "/api/apps"],
    ["too long", `/${"a".repeat(600)}`],
  ])("rejects %s", (_name, p) => {
    expect(safeNextPath(p as string | null | undefined)).toBeNull();
  });

  it("is never fooled into another origin", () => {
    for (const p of ["/..//evil.example", "/./%2e%2e/x", "/apps/../../x"]) {
      const out = safeNextPath(p);
      if (out !== null) expect(new URL(out, "http://atlas.test").origin).toBe("http://atlas.test");
    }
  });
});

describe("expiredLoginURL", () => {
  it("keeps a safe path as next", () => {
    expect(expiredLoginURL("/apps/hello")).toBe("/login?reason=expired&next=%2Fapps%2Fhello");
  });
  it("drops an unsafe or root path", () => {
    expect(expiredLoginURL("//evil.example")).toBe("/login?reason=expired");
    expect(expiredLoginURL("/")).toBe("/login?reason=expired");
  });
});
