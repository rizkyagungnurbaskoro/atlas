import { describe, expect, it } from "vitest";
import type { AppSummary, ProxyStatus } from "@/lib/api/types";
import { appCounts, attentionItems, nothingLine } from "@/lib/attention";

const app = (name: string, state: string, status = state, id = `${name}000000000000000`): AppSummary => ({ id, name: `/${name}`, image: "img", state, status });

const proxy = (over: Partial<ProxyStatus> = {}): ProxyStatus => ({
  syncing: false,
  last_trigger: "periodic",
  last_attempt: "2026-11-26T10:00:35Z",
  last_success: "2026-11-26T10:00:05Z",
  consecutive_failures: 0,
  last_error_class: "",
  routes: 1,
  skipped: 0,
  skipped_routes: [],
  ...over,
});

describe("attentionItems", () => {
  it("sorts by role, then system items, then by name (the acceptance fixture)", () => {
    const items = attentionItems(proxy({ consecutive_failures: 2, last_error_class: "docker_unavailable" }), [
      app("hello", "running"),
      app("worker", "exited", "Exited (0) 1 hour ago"),
      app("hello_previous", "exited"),
    ]);
    expect(items.map((i) => i.kind)).toEqual(["proxy", "previous", "stopped"]);
    expect(items[0]!.status.role).toBe("destructive");
    expect(items[1]).toMatchObject({ title: "Incomplete redeploy of hello", meaning: "hello_previous is kept; roll back or delete it.", link: { href: "/apps/hello", label: "Open hello" } });
    expect(items[2]).toMatchObject({ title: "worker is stopped", meaning: "Exited (0) 1 hour ago", link: { label: "Open worker" } });
  });

  it("orders destructive, warning, info, neutral and names apps", () => {
    const items = attentionItems(proxy(), [app("zed", "dead"), app("bee", "paused"), app("cat", "restarting"), app("ant", "dead"), app("dog", "created")]);
    expect(items.map((i) => [i.kind, i.title])).toEqual([
      ["dead", "ant is dead"],
      ["dead", "zed is dead"],
      ["restarting", "cat keeps restarting"],
      ["paused", "bee is paused"],
      ["stopped", "dog is stopped"],
    ]);
    expect(items[2]!.link).toEqual({ href: "/apps/cat#logs", label: "Open cat logs" });
  });

  it("collapses four or more stopped apps into one item", () => {
    const items = attentionItems(proxy(), ["d", "b", "a", "c"].map((n) => app(n, "exited")));
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({ kind: "stopped", title: "4 applications are stopped: a, b, c, d", link: { href: "/apps", label: "Open Applications" } });
    expect(attentionItems(proxy(), ["a", "b", "c"].map((n) => app(n, "exited")))).toHaveLength(3);
  });

  it("transient proxy errors are a warning until the third failure", () => {
    expect(attentionItems(proxy({ consecutive_failures: 1, last_error_class: "timeout" }), [])[0]!.status.role).toBe("warning");
    expect(attentionItems(proxy({ consecutive_failures: 3, last_error_class: "timeout" }), [])[0]!.status.role).toBe("destructive");
    expect(attentionItems(proxy({ last_attempt: null }), [])).toEqual([]);
  });

  it("names skipped routes by app (ID prefix), else by ID", () => {
    const items = attentionItems(
      proxy({ skipped: 2, skipped_routes: [{ container: "a1b2c3d4e5f6", reason: "duplicate hostname" }, { container: "ffffffffffff", reason: "invalid route port" }] }),
      [app("hello", "running", "Up", "a1b2c3d4e5f6a1b2c3d4e5f6")],
    );
    expect(items[0]!.title).toBe("2 apps have no route");
    expect(items[0]!.lines).toEqual([
      "hello: Another container claims the same hostname; all of them are skipped. Keep the one that serves the app; delete the others with Atlas after checking which is which.",
      "ffffffffffff: Its route port is not 1-65535. Fix the port and redeploy.",
    ]);
  });

  it("an orphan previous version links to itself", () => {
    expect(attentionItems(null, [app("old_previous", "exited")])[0]!.link).toEqual({ href: "/apps/old_previous", label: "Open old_previous" });
  });
});

describe("appCounts and nothingLine", () => {
  it("counts exclude previous versions", () => {
    expect(appCounts([app("a", "running"), app("b", "exited"), app("a_previous", "exited")])).toEqual({ total: 2, running: 1, notRunning: 1 });
  });

  it("never claims nothing with partial data", () => {
    expect(nothingLine(null, [])).toBeNull();
    expect(nothingLine(proxy(), null)).toBeNull();
    expect(nothingLine(proxy(), [app("a", "running"), app("b", "running"), app("c", "running")])).toBe(
      "Nothing needs attention. All 3 applications are running and routes are in sync.",
    );
    expect(nothingLine(proxy({ last_attempt: null }), [])).toBe("Nothing needs attention. No applications are deployed yet and the first route sync is pending.");
  });
});

describe("states the list does not name explicitly", () => {
  it("an unknown or future state is listed, never hidden", () => {
    const items = attentionItems(proxy(), [app("a", "removing"), app("b", "running")]);
    expect(items.map((i) => i.title)).toEqual(["a is removing"]);
    expect(items[0]!.status.role).toBe("warning");
  });

  it("nothing-line is withheld unless every application is running", () => {
    expect(nothingLine(proxy(), [app("a", "removing")])).toBeNull();
    expect(nothingLine(proxy(), [app("a", "running")])).toMatch(/The 1 application is running/);
  });

  it("an app with a _previous and a dead state gets both items", () => {
    const kinds = attentionItems(proxy(), [app("hello", "dead"), app("hello_previous", "exited")]).map((i) => i.kind).sort();
    expect(kinds).toEqual(["dead", "previous"]);
  });
});
