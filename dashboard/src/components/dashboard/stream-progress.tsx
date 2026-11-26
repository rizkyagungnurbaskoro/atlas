"use client";

import { CheckCircle2, CircleAlert, CircleHelp, Loader2 } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { DeploySpec, StreamEvent } from "@/lib/api/types";
import { apiFetch } from "@/lib/client/api";
import { finalOutcome, readNDJSON, type StreamOutcome } from "@/lib/ndjson";

export type StreamPath = "/api/deploy/stream" | "/api/redeploy/stream";

export interface StreamRun {
  events: StreamEvent[];
  outcome: StreamOutcome;
  requestError: string | null;
  invalidLines: number;
}

/** Runs a deploy/redeploy stream and exposes its live state. */
export function useStream() {
  const [run, setRun] = useState<StreamRun | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const running = run?.outcome.state === "running";

  useEffect(() => {
    if (!running) return;
    // Leaving the page closes the stream and cancels the operation.
    const warn = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [running]);

  // Deliberately no abort on unmount: an in-app navigation keeps the
  // document (and this fetch) alive, so the operation continues and is
  // not canceled behind the operator's back. Only an explicit Cancel or
  // closing/reloading the page (which the beforeunload guard warns
  // about) ends the stream.

  const start = useCallback(async (path: StreamPath, spec: DeploySpec) => {
    const ac = new AbortController();
    abortRef.current = ac;
    const events: StreamEvent[] = [];
    let invalidLines = 0;
    setRun({ events: [], outcome: { state: "running" }, requestError: null, invalidLines: 0 });
    let res: Response;
    try {
      res = await apiFetch(path, {
        method: "POST",
        headers: { "Content-Type": "application/json", Accept: "application/x-ndjson" },
        body: JSON.stringify(spec),
        signal: ac.signal,
      });
    } catch {
      const msg = ac.signal.aborted ? "Canceled before the controller answered." : "The dashboard server is unreachable.";
      setRun({ events, outcome: { state: "unknown" }, requestError: msg, invalidLines });
      return;
    }
    if (!res.ok || !res.body) {
      let msg = `Request failed (${res.status})`;
      try {
        msg = ((await res.json()) as { error?: string }).error ?? msg;
      } catch {
        /* keep the status message */
      }
      // Rejected before the stream started: nothing changed.
      setRun({ events, outcome: { state: "error", event: { type: "error", stage: "request", message: msg } }, requestError: msg, invalidLines });
      return;
    }
    try {
      for await (const item of readNDJSON(res.body)) {
        if (item.kind === "invalid") invalidLines++;
        else events.push(item.event);
        setRun({ events: [...events], outcome: finalOutcome(events, false), requestError: null, invalidLines });
      }
    } catch {
      /* connection lost: the outcome below is unknown unless a final event arrived */
    }
    setRun({ events: [...events], outcome: finalOutcome(events, true), requestError: null, invalidLines });
  }, []);

  const cancel = useCallback(() => abortRef.current?.abort(), []);
  return { run, running, start, cancel };
}

export function StreamProgress({ run, onCancel, cancelLabel }: { run: StreamRun; onCancel?: () => void; cancelLabel?: string }) {
  const { outcome } = run;
  return (
    <div className="space-y-3" data-testid="stream-progress">
      {outcome.state === "running" && (
        <div className="flex items-center justify-between gap-3">
          <p className="flex items-center gap-2 text-sm">
            <Loader2 className="size-4 animate-spin" aria-hidden /> In progress. Closing or reloading this tab cancels the operation.
          </p>
          {onCancel && (
            <Button variant="outline" size="sm" onClick={onCancel}>
              {cancelLabel ?? "Cancel"}
            </Button>
          )}
        </div>
      )}
      {outcome.state === "success" && (
        <Alert data-testid="stream-success">
          <p className="flex items-center gap-2 font-medium text-success">
            <CheckCircle2 className="size-4" aria-hidden /> {outcome.event.message}
          </p>
          {outcome.event.readiness && (
            <p className="mt-1 text-muted-foreground">
              Readiness: {outcome.event.readiness}
              {outcome.event.readiness_reason ? ` (${outcome.event.readiness_reason})` : ""}
            </p>
          )}
        </Alert>
      )}
      {outcome.state === "error" && (
        <Alert variant="destructive" data-testid="stream-error">
          <p className="flex items-center gap-2 font-medium">
            <CircleAlert className="size-4" aria-hidden /> {outcome.event.message}
          </p>
          {outcome.event.rollback === "restored" && <p className="mt-1">The previous version was restored.</p>}
          {outcome.event.rollback === "failed" && <p className="mt-1">Manual action needed: roll back from the application page.</p>}
        </Alert>
      )}
      {outcome.state === "unknown" && (
        <Alert variant="warning" data-testid="stream-unknown">
          <p className="flex items-center gap-2 font-medium">
            <CircleHelp className="size-4" aria-hidden /> The stream ended without a result. The outcome is unknown; check the application list.
          </p>
          {run.requestError && <p className="mt-1 text-muted-foreground">{run.requestError}</p>}
        </Alert>
      )}
      {run.events.length > 0 && (
        <ol className="max-h-96 space-y-1 overflow-y-auto rounded-md border bg-muted/40 p-3 font-mono text-xs" data-testid="stream-events">
          {run.events.map((e, i) => (
            <li key={i} className="flex gap-2">
              <Badge variant={e.type === "error" ? "destructive" : e.type === "success" ? "success" : "outline"} className="shrink-0">
                {e.stage}
              </Badge>
              <span className="break-all">{e.message}</span>
            </li>
          ))}
        </ol>
      )}
      {run.invalidLines > 0 && <p className="text-xs text-muted-foreground">{run.invalidLines} unreadable stream line(s) skipped.</p>}
    </div>
  );
}
