"use client";

import { Circle, CircleCheck, CircleDashed, CircleHelp, CircleX, LoaderCircle, type LucideIcon } from "lucide-react";
import Link from "next/link";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { proxySyncFromMessage } from "@/lib/status";
import { previewRows, stageRows, STATE_LABELS, type StageRow, type StageState, type StreamKind } from "@/lib/stream-stages";
import { cn } from "@/lib/utils";
import { OperationAdvice } from "./operation-advice";
import { StatusIndicator } from "./status-indicator";
import type { StreamRun } from "./use-stream";

const STATE_ICON: Record<StageState, LucideIcon> = {
  pending: Circle,
  active: LoaderCircle,
  done: CircleCheck,
  failed: CircleX,
  skipped: CircleDashed,
  unknown: CircleHelp,
};
const STATE_TEXT: Record<StageState, string> = {
  pending: "text-muted-foreground",
  active: "text-info-foreground",
  done: "text-success-foreground",
  failed: "text-destructive-foreground",
  skipped: "text-muted-foreground",
  unknown: "text-warning-foreground",
};

function announceFor(prev: Map<string, StageState>, rows: StageRow[]): string | null {
  const changed = rows.filter((r) => prev.get(r.stage) !== r.state && r.state !== "pending" && r.state !== "skipped");
  return changed.length ? changed.map((r) => `${r.label}: ${STATE_LABELS[r.state]}`).join(". ") : null;
}

/** Replaces the default outcome block content (redeploy outcomes). */
export interface OutcomeView {
  tone: "success" | "warning" | "destructive";
  /** Polite live-region text; omit when the content has role="alert". */
  announce?: string;
  content: ReactNode;
  "data-testid"?: string;
  "data-outcome"?: string;
}

/**
 * Deploy/redeploy progress: an outcome block, then one row per stage in
 * the API order with its latest message (expandable), and the raw event
 * list. One polite live region announces stage changes and the outcome.
 */
export function StreamTimeline({
  run,
  kind = "deploy",
  name,
  onCancel,
  cancelLabel,
  cancelAction,
  successActions,
  outcomeView,
}: {
  run: StreamRun;
  kind?: StreamKind;
  /** The app name, for the outcome text. */
  name?: string;
  onCancel?: () => void;
  cancelLabel?: string;
  /** Replaces the Cancel button (for example a ConfirmAction). */
  cancelAction?: ReactNode;
  successActions?: ReactNode;
  outcomeView?: OutcomeView | null;
}) {
  const { outcome } = run;
  const rows = useMemo(() => stageRows(run.events, kind, outcome), [run.events, kind, outcome]);
  const prevStates = useRef(new Map<string, StageState>());
  const [announcement, setAnnouncement] = useState("");
  const outcomeRef = useRef<HTMLDivElement>(null);

  const proxyMessages = rows.find((r) => r.stage === "proxy")?.messages ?? [];
  const proxySync = proxyMessages.length ? proxySyncFromMessage(proxyMessages[proxyMessages.length - 1]!) : null;
  const ended = outcome.state !== "running";
  const rejected = run.requestStatus !== null && outcome.state === "error";

  useEffect(() => {
    const text = announceFor(prevStates.current, rows);
    prevStates.current = new Map(rows.map((r) => [r.stage, r.state]));
    let final = "";
    if (outcomeView) final = outcomeView.announce ?? "";
    else if (outcome.state === "success") final = `Succeeded: ${outcome.event.message}`;
    // Errors are announced by their role="alert" block, not here.
    else if (outcome.state === "unknown") final = "The outcome is unknown.";
    const msg = [text, final].filter(Boolean).join(". ");
    if (msg) setAnnouncement(msg);
    // outcomeView is recreated on every render; its announce text is what matters.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [rows, outcome, outcomeView?.announce]);

  // Move focus to the final result so it is not missed (the progress
  // column sits below the form on small screens).
  useEffect(() => {
    if (ended && !rejected) outcomeRef.current?.focus();
  }, [ended, rejected]);

  return (
    <div className="min-w-0 space-y-3" data-testid="stream-progress">
      <p aria-live="polite" aria-atomic="true" className="sr-only" data-testid="stream-live">
        {announcement}
      </p>

      {outcome.state === "running" && (
        <div className="flex flex-wrap items-center justify-between gap-3">
          <p className="flex items-center gap-2 text-sm">
            <LoaderCircle className="size-4 shrink-0 motion-safe:animate-spin" aria-hidden />
            In progress. Closing or reloading this tab cancels the operation.
          </p>
          {cancelAction ??
            (onCancel && (
              <Button variant="outline" size="sm" onClick={onCancel}>
                {cancelLabel ?? "Cancel"}
              </Button>
            ))}
        </div>
      )}

      {ended && outcomeView && (
        <div
          ref={outcomeRef}
          tabIndex={-1}
          className={cn(
            "space-y-2 rounded-lg border bg-card px-4 py-3 text-sm",
            outcomeView.tone === "success" && "border-success/60",
            outcomeView.tone === "warning" && "border-warning/80",
            outcomeView.tone === "destructive" && "border-destructive/60",
          )}
          data-testid={outcomeView["data-testid"]}
          data-outcome={outcomeView["data-outcome"]}
        >
          {outcomeView.content}
        </div>
      )}

      {ended && !outcomeView && (
        <div
          ref={outcomeRef}
          tabIndex={-1}
          className={cn(
            "space-y-2 rounded-lg border bg-card px-4 py-3 text-sm",
            outcome.state === "success" && "border-success/60",
            outcome.state === "error" && "border-destructive/60",
            outcome.state === "unknown" && "border-warning/80",
          )}
          data-testid={outcome.state === "success" ? "stream-success" : outcome.state === "error" ? "stream-error" : "stream-unknown"}
        >
          {outcome.state === "success" && (
            <>
              <p className="flex items-center gap-2 font-medium text-success-foreground">
                <CircleCheck className="size-4 shrink-0" aria-hidden />
                {outcome.event.message}
              </p>
              <div className="flex flex-wrap gap-2">
                {outcome.event.readiness && (
                  <StatusIndicator domain="readiness" value={outcome.event.readiness} reason={outcome.event.readiness_reason || undefined} data-testid="outcome-readiness" />
                )}
                {proxySync && <StatusIndicator domain="proxy-sync" value={proxySync} data-testid="outcome-proxy" />}
              </div>
              <OperationAdvice
                readiness={outcome.event.readiness}
                reason={outcome.event.readiness_reason}
                proxySync={proxySync}
                deployed={name ? `${name} is deployed` : "The app is deployed"}
              />
              {successActions}
            </>
          )}
          {outcome.state === "error" && (
            <div role="alert">
              <p className="flex items-center gap-2 font-medium text-destructive-foreground">
                <CircleX className="size-4 shrink-0" aria-hidden />
                {outcome.event.message}
              </p>
              {rejected && <p className="mt-1 text-muted-foreground">The request was refused; nothing changed.</p>}
              {outcome.event.rollback === "restored" && <p className="mt-1">The previous version was restored.</p>}
              {outcome.event.rollback === "failed" && <p className="mt-1">Manual action needed: roll back from the application page.</p>}
            </div>
          )}
          {outcome.state === "unknown" && (
            <>
              <p className="flex flex-wrap items-center gap-2">
                <StatusIndicator domain="outcome" value="unknown" />
                <span>The stream ended without a result; the operation may or may not have completed.</span>
              </p>
              {run.requestError && <p className="text-muted-foreground">{run.requestError}</p>}
              <Link href="/apps" className="inline-block underline underline-offset-4">
                Open application list
              </Link>
            </>
          )}
        </div>
      )}

      {!rejected && (run.events.length > 0 || outcome.state === "running") && <StageList rows={rows} />}

      {run.events.length > 0 && (
        <details className="text-xs">
          <summary className="cursor-pointer text-muted-foreground">Show raw events ({run.events.length})</summary>
          <ol className="mt-2 max-h-96 space-y-1 overflow-y-auto rounded-md border bg-muted/40 p-3 font-mono" data-testid="stream-raw">
            {run.events.map((e, i) => (
              <li key={i} className="break-words">
                <span className="text-muted-foreground">
                  [{e.type}
                  {e.stage ? ` ${e.stage}` : ""}]
                </span>{" "}
                {e.message}
              </li>
            ))}
          </ol>
        </details>
      )}
      {run.invalidLines > 0 && <p className="text-xs text-muted-foreground">{run.invalidLines} unreadable stream line(s) skipped.</p>}
    </div>
  );
}

/** One row per stage: icon, label, state and the latest message (expandable). */
export function StageList({ rows, "aria-labelledby": labelledBy }: { rows: StageRow[]; "aria-labelledby"?: string }) {
  return (
    <ol className="divide-y rounded-md border bg-card" aria-label={labelledBy ? undefined : "Stages"} aria-labelledby={labelledBy} data-testid="stream-events">
      {rows.map((r) => {
        const Icon = STATE_ICON[r.state];
        const latest = r.messages[r.messages.length - 1];
        return (
          <li key={r.stage} className="flex min-w-0 gap-3 px-3 py-2 text-sm" data-stage={r.stage} data-state={r.state}>
            <Icon className={cn("mt-0.5 size-4 shrink-0", STATE_TEXT[r.state], r.state === "active" && "motion-safe:animate-spin")} aria-hidden />
            <div className="min-w-0 flex-1">
              <p>
                <span className="font-medium">{r.label}</span> <span className={cn("text-xs", STATE_TEXT[r.state])}>{STATE_LABELS[r.state]}</span>
              </p>
              {latest && r.messages.length === 1 && <p className="font-mono text-xs break-words text-muted-foreground">{latest}</p>}
              {latest && r.messages.length > 1 && (
                <details>
                  <summary className="cursor-pointer font-mono text-xs break-words text-muted-foreground">{latest}</summary>
                  <ol className="mt-1 space-y-0.5 font-mono text-xs break-words text-muted-foreground">
                    {r.messages.map((m, i) => (
                      <li key={i}>{m}</li>
                    ))}
                  </ol>
                </details>
              )}
            </div>
          </li>
        );
      })}
    </ol>
  );
}

/** Before submit: the stages a deploy or redeploy goes through, all pending. */
export function StagePreview({ kind }: { kind: StreamKind }) {
  const id = `stage-preview-${kind}`;
  return (
    <div className="space-y-2" data-testid="stage-preview">
      <p id={id} className="text-sm text-muted-foreground">
        What happens when you {kind}
      </p>
      <StageList rows={previewRows(kind)} aria-labelledby={id} />
    </div>
  );
}

/**
 * Below lg the progress column sits under the form: on submit, move focus
 * to its heading (tabindex=-1) so it scrolls into view and is announced.
 */
export function focusProgressOnSmallScreens(heading: HTMLElement | null) {
  if (!heading || window.matchMedia("(min-width: 1024px)").matches) return;
  heading.focus();
  heading.scrollIntoView({ block: "start" });
}
