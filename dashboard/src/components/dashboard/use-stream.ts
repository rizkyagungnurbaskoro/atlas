"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import type { DeploySpec, StreamEvent } from "@/lib/api/types";
import { apiFetch, SessionExpired } from "@/lib/client/api";
import { finalOutcome, readNDJSON, type StreamOutcome } from "@/lib/ndjson";

export type StreamPath = "/api/deploy/stream" | "/api/redeploy/stream";

export interface StreamRun {
  events: StreamEvent[];
  outcome: StreamOutcome;
  /** Message when the request failed before or instead of a stream. */
  requestError: string | null;
  /** HTTP status of a request rejected before the stream started (for example 400). */
  requestStatus: number | null;
  invalidLines: number;
}

// Streams in flight in this document. The beforeunload guard is
// module-level so it outlives the component: after an in-app
// navigation the stream keeps running, and closing or reloading the tab
// (which cancels it) must still warn.
let inFlight = 0;
let guardInstalled = false;

function installUnloadGuard(): void {
  if (guardInstalled || typeof window === "undefined") return;
  guardInstalled = true;
  window.addEventListener("beforeunload", (e) => {
    if (inFlight > 0) e.preventDefault();
  });
}

export function streamsInFlight(): number {
  return inFlight;
}

type Update = (r: StreamRun) => StreamRun;

async function runStream(path: StreamPath, spec: DeploySpec, ac: AbortController, update: Update, clear: () => void): Promise<StreamRun | null> {
  const events: StreamEvent[] = [];
  let invalidLines = 0;
  const base = { requestError: null, requestStatus: null };
  update({ events: [], outcome: { state: "running" }, ...base, invalidLines: 0 });
  let res: Response;
  try {
    res = await apiFetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json", Accept: "application/x-ndjson" },
      body: JSON.stringify(spec),
      signal: ac.signal,
    });
  } catch (e) {
    if (e instanceof SessionExpired) {
      // apiFetch navigates to sign-in on the next task; leave the
      // running state first so the page does not stay "Deploying…".
      clear();
      return null;
    }
    const msg = ac.signal.aborted ? "Canceled before the controller answered." : "The dashboard server is unreachable.";
    return update({ events, outcome: { state: "unknown" }, requestError: msg, requestStatus: null, invalidLines });
  }
  if (!res.ok || !res.body) {
    let msg = `Request failed (${res.status})`;
    let hasBody = false;
    try {
      const body = (await res.json()) as { error?: string };
      if (typeof body.error === "string") {
        msg = body.error;
        hasBody = true;
      }
    } catch {
      /* keep the status message */
    }
    if (res.status === 504 || !hasBody) {
      // No Controller answer: it may have started the operation.
      return update({ events, outcome: { state: "unknown" }, requestError: msg, requestStatus: res.status, invalidLines });
    }
    // Rejected before the stream started: nothing changed.
    return update({
      events,
      outcome: { state: "error", event: { type: "error", stage: "request", message: msg } },
      requestError: msg,
      requestStatus: res.status,
      invalidLines,
    });
  }
  try {
    for await (const item of readNDJSON(res.body)) {
      if (item.kind === "invalid") invalidLines++;
      else events.push(item.event);
      update({ events: [...events], outcome: finalOutcome(events, false), ...base, invalidLines });
    }
  } catch {
    /* connection lost: the outcome below is unknown unless a final event arrived */
  }
  return update({ events: [...events], outcome: finalOutcome(events, true), ...base, invalidLines });
}

/** Runs a deploy/redeploy stream and exposes its live state. */
export function useStream() {
  const [run, setRun] = useState<StreamRun | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const running = run?.outcome.state === "running";

  useEffect(installUnloadGuard, []);

  // Deliberately no abort on unmount: an in-app navigation keeps the
  // document (and this fetch) alive, so the operation continues and is
  // not canceled behind the operator's back. Only an explicit Cancel or
  // closing/reloading the page (which the beforeunload guard warns
  // about) ends the stream.

  const start = useCallback(async (path: StreamPath, spec: DeploySpec): Promise<StreamRun | null> => {
    installUnloadGuard();
    const ac = new AbortController();
    abortRef.current = ac;
    const update: Update = (r) => {
      setRun(r);
      return r;
    };
    inFlight++;
    try {
      return await runStream(path, spec, ac, update, () => setRun(null));
    } finally {
      inFlight--;
    }
  }, []);

  const cancel = useCallback(() => abortRef.current?.abort(), []);
  const reset = useCallback(() => setRun(null), []);
  return { run, running, start, cancel, reset };
}
