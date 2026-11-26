import { describe, expect, it } from "vitest";
import { finalOutcome, MAX_LINE_BYTES, readNDJSON } from "@/lib/ndjson";

function streamOf(chunks: string[]): ReadableStream<Uint8Array> {
  const enc = new TextEncoder();
  return new ReadableStream({
    start(c) {
      for (const ch of chunks) c.enqueue(enc.encode(ch));
      c.close();
    },
  });
}

async function collect(chunks: string[]) {
  const out = [];
  for await (const i of readNDJSON(streamOf(chunks))) out.push(i);
  return out;
}

const ev = (type: string, message: string) => JSON.stringify({ type, stage: "deployment", message });

describe("readNDJSON", () => {
  it("parses events split across chunks", async () => {
    const s = ev("progress", "Deployment accepted") + "\n" + ev("success", "Application deployed successfully") + "\n";
    const items = await collect([s.slice(0, 10), s.slice(10, 50), s.slice(50)]);
    expect(items.map((i) => i.kind === "event" && i.event.message)).toEqual(["Deployment accepted", "Application deployed successfully"]);
  });

  it("handles a final line without newline and blank lines", async () => {
    const items = await collect(["\n\n" + ev("progress", "a") + "\n", ev("error", "Deployment failed")]);
    expect(items).toHaveLength(2);
  });

  it("reports invalid lines instead of throwing", async () => {
    const items = await collect(["not json\n", '{"type":"weird","message":"x"}\n', "[1,2]\n", ev("progress", "ok") + "\n"]);
    expect(items.map((i) => i.kind)).toEqual(["invalid", "invalid", "invalid", "event"]);
  });

  it("skips an oversized line once and resumes", async () => {
    const huge = "x".repeat(MAX_LINE_BYTES + 10);
    const items = await collect([huge.slice(0, 40000), huge.slice(40000) + "\n" + ev("progress", "after") + "\n"]);
    expect(items.map((i) => i.kind)).toEqual(["invalid", "event"]);
  });
});

describe("readNDJSON byte cap", () => {
  it("counts UTF-8 bytes, not UTF-16 units", async () => {
    const big = JSON.stringify({ type: "progress", stage: "x", message: "é".repeat(MAX_LINE_BYTES / 2 + 10) });
    const items = await collect([big + "\n" + ev("progress", "after") + "\n"]);
    expect(items.map((i) => i.kind)).toEqual(["invalid", "event"]);
  });
});

describe("finalOutcome", () => {
  const p = { type: "progress" as const, stage: "image", message: "x" };
  it("is running until the stream ends, then unknown without a final event", () => {
    expect(finalOutcome([p], false)).toEqual({ state: "running" });
    expect(finalOutcome([p], true)).toEqual({ state: "unknown" });
  });
  it("reports the final event", () => {
    const err = { type: "error" as const, stage: "rollback", message: "Redeploy failed; the previous version was restored", rollback: "restored" as const };
    expect(finalOutcome([p, err], true)).toEqual({ state: "error", event: err });
  });
});
