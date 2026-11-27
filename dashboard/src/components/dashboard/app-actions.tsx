"use client";

import { Play, RotateCw, Square, Trash2, Upload } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useRef, useState, useTransition } from "react";
import { Button, buttonVariants } from "@/components/ui/button";
import type { LifecycleReadinessResponse, LifecycleResponse } from "@/lib/api/types";
import { apiFetch, SessionExpired } from "@/lib/client/api";
import { baseAppName, isPreviousVersion } from "@/lib/format";
import { cn } from "@/lib/utils";
import { ConfirmAction } from "./confirm-action";
import { OperationAdvice } from "./operation-advice";
import { StatusIndicator } from "./status-indicator";

export type Action = "start" | "stop" | "restart" | "delete";

const VERB: Record<Action, string> = { start: "Start", stop: "Stop", restart: "Restart", delete: "Delete" };
const PENDING: Record<Action, string> = { start: "Starting…", stop: "Stopping…", restart: "Restarting…", delete: "Deleting…" };
const DONE: Record<Action, string> = { start: "Started", stop: "Stopped", restart: "Restarted", delete: "Deleted" };

type Outcome =
  | { kind: "success"; action: Action; body: LifecycleResponse | LifecycleReadinessResponse }
  | { kind: "error"; action: Action; status: number; message: string }
  | { kind: "unknown"; action: Action };

/** Which actions the detail page offers (design-system.md; ux-audit.md item 3). */
export function availableActions(running: boolean, name: string, baseExists: boolean): Action[] {
  if (running) return ["restart", "stop"];
  // A previous version cannot start while the current version exists:
  // the Controller refuses two versions (409).
  if (isPreviousVersion(name) && baseExists) return ["delete"];
  return ["start", "delete"];
}

function consequence(action: Action, name: string): string {
  if (action === "delete" && isPreviousVersion(name)) {
    return `Delete the previous version of ${baseAppName(name)}. You can no longer roll back to it. Volumes are kept.`;
  }
  if (action === "delete") return `Delete ${name}. The container is removed; volumes are kept.`;
  if (action === "stop") return `Stop ${name}. It stops serving traffic until you start it again.`;
  return "It stops serving for a few seconds.";
}

/**
 * Lifecycle actions for one app. Results name the app; a network error or
 * 504 after sending is reported as outcome unknown, never as a failure,
 * and the page is refreshed at once so the current state shows.
 */
export function AppActions({
  name,
  state,
  running,
  baseExists = false,
}: {
  name: string;
  /** Current container state from inspect; null when inspect failed. */
  state: string | null;
  running: boolean;
  baseExists?: boolean;
}) {
  const router = useRouter();
  const [pending, setPending] = useState<Action | null>(null);
  const [outcome, setOutcome] = useState<Outcome | null>(null);
  const [refreshing, startRefresh] = useTransition();
  const result = useRef<HTMLDivElement>(null);

  // Focus stays on the trigger if it still exists; otherwise (the action
  // changed which buttons show) it moves to the result.
  useEffect(() => {
    if (!outcome || pending || refreshing) return;
    const active = document.activeElement;
    if (!active || active === document.body) result.current?.focus();
  }, [outcome, pending, refreshing]);

  async function run(action: Action) {
    setPending(action);
    setOutcome(null);
    let next: Outcome;
    try {
      const path = action === "delete" ? `/api/apps/${encodeURIComponent(name)}` : `/api/apps/${encodeURIComponent(name)}/${action}`;
      const res = await apiFetch(path, { method: action === "delete" ? "DELETE" : "POST" });
      const body = (await res.json().catch(() => null)) as LifecycleResponse | { error?: string } | null;
      if (res.ok && body && !("error" in body)) {
        next = { kind: "success", action, body: body as LifecycleResponse };
      } else if (res.status === 504 || body === null) {
        // Sent, but no Controller answer: it may have acted.
        next = { kind: "unknown", action };
      } else {
        next = { kind: "error", action, status: res.status, message: (body as { error?: string }).error ?? `Request failed (${res.status})` };
      }
    } catch (e) {
      if (e instanceof SessionExpired) return; // apiFetch is navigating to sign-in
      next = { kind: "unknown", action };
    }
    setPending(null);
    if (next.kind === "success" && action === "delete") {
      router.push(`/apps?deleted=${encodeURIComponent(name)}`);
      return;
    }
    setOutcome(next);
    startRefresh(() => router.refresh());
  }

  const actions = state === null ? [] : availableActions(running, name, baseExists);
  const busy = pending !== null;
  const icons = { start: Play, stop: Square, restart: RotateCw, delete: Trash2 };

  return (
    <div className="flex min-w-0 flex-col gap-3 sm:items-end" data-testid="app-actions">
      {actions.length > 0 && (
        <div className="flex flex-wrap gap-2 sm:justify-end">
          {!isPreviousVersion(name) && (
            <Link
              href={`/apps/${encodeURIComponent(name)}/redeploy`}
              className={buttonVariants({ variant: "secondary", size: "sm" })}
              data-testid="redeploy-link"
            >
              <Upload className="size-4" aria-hidden />
              Redeploy
            </Link>
          )}
          {actions.map((a) => {
            const Icon = icons[a];
            const icon = <Icon className="size-4" aria-hidden />;
            if (a === "start") {
              return (
                <Button key={a} variant="secondary" size="sm" disabled={busy} onClick={() => void run(a)}>
                  {icon}
                  {pending === a ? PENDING[a] : VERB[a]}
                </Button>
              );
            }
            return (
              <ConfirmAction
                key={a}
                level={a === "restart" ? "inline" : "typed"}
                verb={VERB[a]}
                target={name}
                consequence={consequence(a, name)}
                cancelLabel={a === "restart" ? "Keep running" : "Cancel"}
                icon={icon}
                disabled={busy}
                pending={pending === a}
                pendingLabel={PENDING[a]}
                triggerVariant={a === "restart" ? "secondary" : "destructive-outline"}
                onConfirm={() => void run(a)}
              />
            );
          })}
        </div>
      )}
      {outcome && (
        <div
          ref={result}
          tabIndex={-1}
          role={outcome.kind === "error" ? "alert" : "status"}
          data-testid="action-result"
          data-outcome={outcome.kind}
          className={cn(
            "w-full max-w-md space-y-1 rounded-lg border bg-card px-3 py-2 text-sm sm:text-right",
            outcome.kind === "error" && "border-destructive/60",
            outcome.kind === "unknown" && "border-warning/80",
          )}
        >
          <OutcomeText outcome={outcome} name={name} state={state} refreshing={refreshing} />
        </div>
      )}
    </div>
  );
}

function OutcomeText({ outcome, name, state, refreshing }: { outcome: Outcome; name: string; state: string | null; refreshing: boolean }) {
  if (outcome.kind === "unknown") {
    return (
      <>
        <p className="flex flex-wrap items-center gap-2 sm:justify-end">
          <StatusIndicator domain="outcome" value="unknown" />
          <span>
            The result of {VERB[outcome.action]} is unknown. Current state:{" "}
            {refreshing ? "checking…" : state === null ? "unavailable (the application may have been removed)" : ""}
          </span>
          {!refreshing && state !== null && <StatusIndicator domain="state" value={state} />}
        </p>
        <p className="text-muted-foreground">Check the state before you retry; a retry asks for confirmation again.</p>
      </>
    );
  }
  if (outcome.kind === "error") {
    const busy = outcome.status === 409 && outcome.message === "Application operation in progress";
    return (
      <>
        <p className="font-medium text-destructive-foreground">
          {VERB[outcome.action]} {name} failed: {outcome.message}
        </p>
        {busy && <p className="text-muted-foreground">Another operation is running for {name}. Wait for it to finish, then retry.</p>}
      </>
    );
  }
  const body = outcome.body;
  const readiness = "readiness" in body ? (body as LifecycleReadinessResponse) : null;
  return (
    <>
      <p className="font-medium">
        {DONE[outcome.action]} {name}
      </p>
      {/* Readiness (start, restart) and proxy sync on every result (design-system.md, D3). */}
      <p className="flex flex-wrap gap-2 sm:justify-end">
        {readiness && <StatusIndicator domain="readiness" value={readiness.readiness} reason={readiness.readiness_reason || undefined} data-testid="result-readiness" />}
        <StatusIndicator domain="proxy-sync" value={body.proxy_sync} data-testid="result-proxy" />
      </p>
      <OperationAdvice readiness={readiness?.readiness} reason={readiness?.readiness_reason} proxySync={body.proxy_sync} />
    </>
  );
}
