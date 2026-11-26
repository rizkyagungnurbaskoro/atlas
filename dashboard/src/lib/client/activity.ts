"use client";

// Background polling must not keep an unattended session alive
// (ADR-0012, section 6: 30 minute idle expiry). Polls run only while
// the tab is visible and the operator interacted within POLL_IDLE_MS.

export const POLL_IDLE_MS = 10 * 60 * 1000;

let lastActivity = Date.now();
let installed = false;

function install(): void {
  if (installed || typeof window === "undefined") return;
  installed = true;
  const mark = () => {
    lastActivity = Date.now();
  };
  for (const ev of ["pointerdown", "keydown", "wheel", "touchstart"] as const) {
    window.addEventListener(ev, mark, { passive: true, capture: true });
  }
}

/** True when a background poll may run now. */
export function shouldPoll(now = Date.now()): boolean {
  install();
  return document.visibilityState === "visible" && now - lastActivity < POLL_IDLE_MS;
}

export function markActivity(): void {
  lastActivity = Date.now();
}
