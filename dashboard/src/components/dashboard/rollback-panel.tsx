"use client";

import { History } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useRef, useState, useTransition, type ReactNode } from "react";
import { Alert } from "@/components/ui/alert";
import { apiFetch, SessionExpired } from "@/lib/client/api";
import { classifyRollback, type RollbackResult } from "@/lib/redeploy";
import { cn } from "@/lib/utils";
import { ConfirmAction } from "./confirm-action";
import { ErrorState } from "./error-state";
import { OperationAdvice } from "./operation-advice";
import { StatusIndicator } from "./status-indicator";

export const ROLLBACK_CONSEQUENCE = (name: string) =>
  `Removes the current ${name} container if it is a newer Atlas version, then restores the previous version. Volumes are kept.`;

const MANUAL_NEXT = "Resolve it on the host with the Docker CLI; Atlas changed nothing.";

/**
 * Manual rollback of <name> (design-system.md, D3 "Manual rollback"):
 * an optional warning banner with a typed-name "Roll back <name>"
 * ConfirmAction, and the result. Render it at a stable position: the
 * result stays after the refresh that removes <name>_previous (and with
 * it the banner).
 */
export function RollbackPanel({
  name,
  available,
  banner,
  bannerTestId = "rollback-banner",
  inline = false,
  onDone,
}: {
  /** The app name (never <name>_previous). */
  name: string;
  /** Whether <name>_previous exists, so a rollback is offered. */
  available: boolean;
  /** Banner text; without it only the action and result render (inline use). */
  banner?: ReactNode;
  bannerTestId?: string;
  /** Inline: the action sits inside another outcome block, primary styled. */
  inline?: boolean;
  onDone?: (name: string, result: RollbackResult) => void;
}) {
  const router = useRouter();
  const [pending, setPending] = useState(false);
  const [result, setResult] = useState<RollbackResult | null>(null);
  const [refreshing, startRefresh] = useTransition();
  const resultRef = useRef<HTMLDivElement>(null);

  // Focus stays on the trigger if it still exists; otherwise the result.
  useEffect(() => {
    if (!result || pending || refreshing) return;
    const active = document.activeElement;
    if (!active || active === document.body) resultRef.current?.focus();
  }, [result, pending, refreshing]);

  async function rollBack() {
    setPending(true);
    setResult(null);
    let next: RollbackResult;
    try {
      const res = await apiFetch(`/api/apps/${encodeURIComponent(name)}/rollback`, { method: "POST" });
      const body: unknown = await res.json().catch(() => null);
      next = classifyRollback(res.status, body);
    } catch (e) {
      if (e instanceof SessionExpired) return; // apiFetch is navigating to sign-in
      next = { kind: "unknown" };
    }
    setPending(false);
    setResult(next);
    onDone?.(name, next);
    startRefresh(() => router.refresh());
  }

  const offer = available && result?.kind !== "rolled_back";
  const action = offer && (
    <ConfirmAction
      level="typed"
      verb="Roll back"
      target={name}
      triggerLabel={`Roll back ${name}`}
      consequence={ROLLBACK_CONSEQUENCE(name)}
      icon={<History className="size-4" aria-hidden />}
      disabled={pending}
      pending={pending}
      pendingLabel={`Rolling back ${name}…`}
      triggerVariant={inline ? "default" : "outline"}
      onConfirm={() => void rollBack()}
    />
  );

  return (
    <div className="min-w-0 space-y-3" data-testid={`rollback-${name}`}>
      {offer && banner !== undefined && (
        <Alert variant="warning" data-testid={bannerTestId}>
          <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
            <div className="min-w-0">{banner}</div>
            <div className="shrink-0">{action}</div>
          </div>
        </Alert>
      )}
      {offer && banner === undefined && <div>{action}</div>}
      {result && (
        <div ref={resultRef} tabIndex={-1} data-testid="rollback-result" data-outcome={result.kind} className="outline-none focus-visible:ring-2 focus-visible:ring-ring">
          <RollbackResultView name={name} result={result} />
        </div>
      )}
    </div>
  );
}

function RollbackResultView({ name, result }: { name: string; result: RollbackResult }) {
  switch (result.kind) {
    case "rolled_back":
      return (
        <div role="status" className={cn("space-y-2 rounded-lg border border-success/60 bg-card px-4 py-3 text-sm")}>
          <p className="font-medium">Rolled back {name}</p>
          <p className="flex flex-wrap gap-2">
            <StatusIndicator domain="readiness" value={result.body.readiness} reason={result.body.readiness_reason || undefined} data-testid="rollback-readiness" />
            <StatusIndicator domain="proxy-sync" value={result.body.proxy_sync} data-testid="rollback-proxy" />
          </p>
          <OperationAdvice readiness={result.body.readiness} reason={result.body.readiness_reason} proxySync={result.body.proxy_sync} />
          <Link href={`/apps/${encodeURIComponent(name)}`} className="inline-block text-accent-foreground underline underline-offset-4">
            Open {name}
          </Link>
        </div>
      );
    case "nothing":
      return (
        <div role="status" className="space-y-1 rounded-lg border bg-card px-4 py-3 text-sm">
          <p className="font-medium">Nothing to roll back</p>
          <p className="text-muted-foreground">{result.message}</p>
        </div>
      );
    case "manual":
      return <ErrorState title={`Could not roll back ${name}`} cause={result.message} next={MANUAL_NEXT} data-testid="rollback-error" />;
    case "busy":
      return (
        <ErrorState
          title={`Could not roll back ${name}`}
          cause={result.message}
          next={`Another operation is running for ${name}. Wait for it to finish, then retry.`}
          data-testid="rollback-error"
        />
      );
    case "error":
      return <ErrorState title={`Could not roll back ${name}`} cause={result.message} status={result.status} data-testid="rollback-error" />;
    case "unknown":
      return (
        <div role="status" className="space-y-1 rounded-lg border border-warning/80 bg-card px-4 py-3 text-sm">
          <p className="flex flex-wrap items-center gap-2">
            <StatusIndicator domain="outcome" value="unknown" />
            <span>The result of Roll back {name} is unknown.</span>
          </p>
          <p className="text-muted-foreground">Check the state before you retry; a retry asks for confirmation again.</p>
        </div>
      );
  }
}

/**
 * Rollback banners for the applications list, one per app that has a
 * previous version. Rendered at a stable position so a result survives
 * the refresh that removes the app's previous version.
 */
export function RollbackNotices({ names }: { names: string[] }) {
  const [done, setDone] = useState<string[]>([]);
  const all = [...names, ...done.filter((n) => !names.includes(n))];
  if (all.length === 0) return null;
  return (
    <div className="space-y-3" data-testid="rollback-notices">
      {all.map((n) => (
        <RollbackPanel
          key={n}
          name={n}
          available={names.includes(n)}
          onDone={(name) => setDone((d) => (d.includes(name) ? d : [...d, name]))}
          banner={
            <p>
              <span className="font-medium">Incomplete redeploy of {n}.</span> A previous version (<span className="font-mono">{n}_previous</span>) is kept.
            </p>
          }
        />
      ))}
    </div>
  );
}
