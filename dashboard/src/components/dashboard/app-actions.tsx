"use client";

import { Play, RotateCw, Square, Trash2 } from "lucide-react";
import { useRouter } from "next/navigation";
import { useState } from "react";
import { Alert } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import type { LifecycleReadinessResponse, LifecycleResponse } from "@/lib/api/types";
import { apiFetch } from "@/lib/client/api";

type Action = "start" | "stop" | "restart" | "delete";

// Actions that interrupt service or remove the container need the
// app name typed in (ADR-0012, BFF API).
const NEEDS_CONFIRM: Record<Action, boolean> = { start: false, restart: false, stop: true, delete: true };

const labels: Record<Action, string> = { start: "Start", stop: "Stop", restart: "Restart", delete: "Delete" };

type Outcome = { ok: true; text: string; warn: string | null } | { ok: false; text: string };

function describe(action: Action, body: LifecycleResponse | LifecycleReadinessResponse): Outcome {
  const done = { start: "Started", stop: "Stopped", restart: "Restarted", delete: "Deleted" }[action];
  const warns: string[] = [];
  if (body.proxy_sync === "failed" || body.proxy_sync === "deferred") warns.push(`Proxy sync ${body.proxy_sync}; it will be retried automatically.`);
  if (body.proxy_sync === "unavailable") warns.push("Proxy sync unavailable.");
  if ("readiness" in body && body.readiness !== "ready") {
    warns.push(`Readiness: ${body.readiness}${body.readiness_reason ? ` (${body.readiness_reason})` : ""}.`);
  }
  return { ok: true, text: done, warn: warns.length ? warns.join(" ") : null };
}

export function AppActions({ name, running }: { name: string; running: boolean }) {
  const router = useRouter();
  const [pending, setPending] = useState<Action | null>(null);
  const [confirming, setConfirming] = useState<Action | null>(null);
  const [typed, setTyped] = useState("");
  const [outcome, setOutcome] = useState<Outcome | null>(null);

  async function run(action: Action) {
    setPending(action);
    setOutcome(null);
    setConfirming(null);
    setTyped("");
    try {
      const path = action === "delete" ? `/api/apps/${encodeURIComponent(name)}` : `/api/apps/${encodeURIComponent(name)}/${action}`;
      const res = await apiFetch(path, { method: action === "delete" ? "DELETE" : "POST" });
      const body = (await res.json().catch(() => ({ error: `Request failed (${res.status})` }))) as LifecycleResponse | { error: string };
      if (!res.ok || "error" in body) {
        setOutcome({ ok: false, text: "error" in body ? body.error : `Request failed (${res.status})` });
      } else {
        setOutcome(describe(action, body));
        if (action === "delete") {
          router.push("/apps");
          router.refresh();
          return;
        }
      }
    } catch {
      setOutcome({ ok: false, text: "The dashboard server is unreachable." });
    } finally {
      setPending(null);
      router.refresh();
    }
  }

  const available: Action[] = running ? ["restart", "stop"] : ["start", "delete"];
  const icons = { start: Play, stop: Square, restart: RotateCw, delete: Trash2 };

  return (
    <div className="space-y-3" data-testid="app-actions">
      <div className="flex flex-wrap gap-2">
        {available.map((a) => {
          const Icon = icons[a];
          return (
            <Button
              key={a}
              variant={a === "delete" || a === "stop" ? "outline" : "secondary"}
              size="sm"
              disabled={pending !== null}
              onClick={() => (NEEDS_CONFIRM[a] ? (setConfirming(a), setTyped("")) : run(a))}
            >
              <Icon className="size-4" aria-hidden />
              {pending === a ? `${labels[a]}…` : labels[a]}
            </Button>
          );
        })}
      </div>
      {confirming && (
        <div className="space-y-2 rounded-md border p-3" data-testid="confirm-panel">
          <p className="text-sm">
            {confirming === "delete" ? "Delete the container. Volumes are kept." : "Stop the application. It stops serving traffic."} Type <code className="font-mono">{name}</code> to confirm.
          </p>
          <div className="flex gap-2">
            <Input aria-label="Confirm application name" value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" autoFocus />
            <Button variant="destructive" size="sm" disabled={typed !== name} onClick={() => run(confirming)}>
              {labels[confirming]}
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setConfirming(null)}>
              Cancel
            </Button>
          </div>
        </div>
      )}
      {outcome && (
        <Alert variant={outcome.ok ? (outcome.warn ? "warning" : "default") : "destructive"} data-testid="action-result">
          <p className="font-medium">{outcome.text}</p>
          {outcome.ok && outcome.warn && <p className="mt-1 text-muted-foreground">{outcome.warn}</p>}
        </Alert>
      )}
    </div>
  );
}
