import { describe, expect, it } from "vitest";
import { sanitizeLogText } from "@/lib/logtext";

describe("sanitizeLogText", () => {
  it("strips ANSI colors, OSC sequences and control characters", () => {
    expect(sanitizeLogText("\u001b[31mred\u001b[0m ok")).toBe("red ok");
    expect(sanitizeLogText("\u001b]0;title\u0007after")).toBe("after");
    expect(sanitizeLogText("a\u0000b\u0008c\u007fd")).toBe("abcd");
    expect(sanitizeLogText("x‮evil")).toBe("xevil");
  });
  it("keeps newlines and tabs, normalizes CRLF", () => {
    expect(sanitizeLogText("a\tb\r\nc\n")).toBe("a\tb\nc\n");
  });
  it("leaves markup as plain text (React escapes it)", () => {
    expect(sanitizeLogText("<script>alert(1)</script>")).toBe("<script>alert(1)</script>");
  });
});
