import { describe, expect, it } from "vitest";
import { hashPassword, parsePasswordHash, verifyPassword } from "@/lib/server/password";

const fast = { N: 16384, r: 8, p: 1 } as const;

describe("password hashing", () => {
  it("round-trips and rejects a wrong password", async () => {
    const h = parsePasswordHash(await hashPassword("correct horse battery", fast));
    expect(h).not.toBeNull();
    expect(await verifyPassword("correct horse battery", h!)).toBe(true);
    expect(await verifyPassword("correct horse batterz", h!)).toBe(false);
  });

  it.each([
    "",
    "bcrypt$foo",
    "scrypt$N=1000,r=8,p=1$AAAAAAAAAAAAAAAAAAAAAA==$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
    "scrypt$N=16384,r=8,p=1$AAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
    "scrypt$N=16384,r=8,p=1$AAAAAAAAAAAAAAAAAAAAAA==$AAAA",
    "scrypt$N=16385,r=8,p=1$AAAAAAAAAAAAAAAAAAAAAA==$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
  ])("rejects malformed hash %#", (v) => {
    expect(parsePasswordHash(v)).toBeNull();
  });
});
