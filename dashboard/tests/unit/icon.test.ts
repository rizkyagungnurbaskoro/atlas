import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// The favicon sits on light and dark browser tabs: an opaque tile keeps the
// mark visible on both, and it stays self-contained for CSP img-src 'self'.
const svg = readFileSync(fileURLToPath(new URL("../../src/app/icon.svg", import.meta.url)), "utf8");

describe("favicon", () => {
  it("draws the mark in white on an opaque petrol tile", () => {
    expect(svg).toMatch(/<rect[^>]*width="20"[^>]*height="20"[^>]*fill="#007378"/);
    expect(svg).toMatch(/stroke="#ffffff"/);
  });
  it("references nothing external", () => {
    expect(svg).not.toMatch(/href|url\(|<script|<image/i);
  });
});
