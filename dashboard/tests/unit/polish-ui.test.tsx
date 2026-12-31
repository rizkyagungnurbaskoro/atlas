// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { LogViewer } from "@/components/dashboard/log-viewer";
import { OperationAdvice } from "@/components/dashboard/operation-advice";
import { ProxyCard } from "@/components/dashboard/proxy-card";
import { StatusIndicator } from "@/components/dashboard/status-indicator";
import type { ProxyStatus } from "@/lib/api/types";

// Vitest runs with globals: false; opt in to React act() for RTL render/fireEvent.
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const baseProxy: ProxyStatus = {
  syncing: false,
  last_trigger: "periodic",
  last_attempt: "2026-11-26T10:00:35Z",
  last_success: "2026-11-26T10:00:05Z",
  consecutive_failures: 0,
  last_error_class: "",
  routes: 2,
  skipped: 0,
  skipped_routes: [],
};
const NOW = Date.parse("2026-11-26T10:12:05Z");

describe("LogViewer toggle state (P1-3)", () => {
  it("pairs aria-pressed with the check icon and keeps the three toggles in row 1", () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({ ok: true, status: 200, json: async () => ({ app: "hello", logs: "line 1\n" }) })),
    );
    render(<LogViewer name="hello" />);

    const toolbar = screen.getByRole("toolbar", { name: "Log display" });
    const toggles = within(toolbar).getByTestId("log-toggles");
    expect(toggles.className).toContain("flex-nowrap");

    for (const name of ["Follow", "Wrap", "Timestamps"]) {
      const btn = within(toggles).getByRole("button", { name });
      expect(btn.getAttribute("aria-pressed")).toBe("true");
      expect(btn.querySelector('svg[data-icon="check"]')).not.toBeNull();
      fireEvent.click(btn);
      expect(btn.getAttribute("aria-pressed")).toBe("false");
      expect(btn.querySelector('svg[data-icon="check"]')).toBeNull();
      fireEvent.click(btn);
      expect(btn.getAttribute("aria-pressed")).toBe("true");
      expect(btn.querySelector('svg[data-icon="check"]')).not.toBeNull();
    }

    // Pause keeps its own icon outside the segmented toggles group.
    const pause = within(toolbar).getByRole("button", { name: "Pause" });
    expect(toggles.contains(pause)).toBe(false);
    expect(pause.querySelector("svg")).not.toBeNull();
  });
});

describe("ProxyCard copy and roles (P1-2)", () => {
  it("renders the unmanaged title, verbatim next step, code commands and copy buttons", () => {
    render(<ProxyCard status={{ ...baseProxy, last_error_class: "proxy_unmanaged", consecutive_failures: 2 }} apps={null} now={NOW} />);
    expect(screen.getByTestId("proxy-card").getAttribute("data-status")).toBe("destructive");
    expect(screen.getByTestId("proxy-title").textContent).toBe("atlas-proxy was not created by Atlas");
    expect(screen.getByTestId("proxy-next").textContent).toBe(
      'Check it with docker inspect atlas-proxy. Do not remove it until you know what it is. To replace a hand-made Atlas proxy, see docs/runtime.md, "Replacing an unlabeled proxy".',
    );
    expect(screen.getByTestId("proxy-next").querySelector("code")?.textContent).toBe("docker inspect atlas-proxy");
    expect(screen.getByRole("button", { name: "Copy command: docker inspect atlas-proxy" })).toBeTruthy();
    expect(screen.getByTestId("proxy-failures").textContent).toBe("Failed 2 times in a row. Last success 10:00:05 UTC (12 min ago).");
    expect(screen.getByTestId("proxy-card").textContent).not.toContain("rm -f");
  });

  it("moves timeout from warning to destructive at 3 failures and reports null last_success", () => {
    const { rerender } = render(<ProxyCard status={{ ...baseProxy, last_error_class: "timeout", consecutive_failures: 1 }} apps={null} now={NOW} />);
    expect(screen.getByTestId("proxy-card").getAttribute("data-status")).toBe("warning");
    expect(screen.getByTestId("proxy-status").textContent).toBe("sync failing, retrying");

    rerender(<ProxyCard status={{ ...baseProxy, last_error_class: "timeout", consecutive_failures: 3, last_success: null }} apps={null} now={NOW} />);
    expect(screen.getByTestId("proxy-card").getAttribute("data-status")).toBe("destructive");
    expect(screen.getByTestId("proxy-status").textContent).toBe("degraded");
    expect(screen.getByTestId("proxy-failures").textContent).toBe("Failed 3 times in a row. No successful sync since the controller started.");
  });
});

describe("readiness badge and advice (P2-2)", () => {
  it("maps short badge text with raw fallback for unknown reasons", () => {
    const { rerender } = render(<StatusIndicator domain="readiness" value="not_ready" reason="oom_killed" data-testid="readiness-badge" />);
    const badge = screen.getByTestId("readiness-badge");
    expect(badge.textContent).toBe("not ready · out of memory");
    expect(badge.getAttribute("data-status")).toBe("warning");

    rerender(<StatusIndicator domain="readiness" value="not_ready" reason="x" data-testid="readiness-badge" />);
    expect(screen.getByTestId("readiness-badge").textContent).toBe("not ready · x");
  });

  it("pairs meaning and next step once, plus the deployed report-not-gate line and proxy next step", () => {
    const { container } = render(<OperationAdvice readiness="not_ready" reason="oom_killed" proxySync="deferred" deployed="hello is deployed" />);
    const text = container.textContent ?? "";
    expect(text).toContain("It was killed for exceeding its memory limit. Redeploy with more Memory (MiB).");
    expect(text).toContain("hello is deployed; readiness is a report, not a gate.");
    expect(text.match(/readiness is a report, not a gate\./g)).toHaveLength(1);
    expect(text).toContain("Routes update at the next sync, within 30 seconds.");
  });

  it("renders nothing extra when readiness is ready and proxy sync is fine", () => {
    const { container } = render(<OperationAdvice readiness="ready" proxySync="synced" deployed="hello is deployed" />);
    expect(container.textContent).toBe("");
  });
});
