import { proxySyncNext, readinessAdvice } from "@/lib/status";
import { cn } from "@/lib/utils";

/**
 * One sentence of meaning and the next step for a readiness result, and
 * the next step for a proxy sync that did not update routes
 * (polish-v0.2.1.md, P2-2 and P2-5). `deployed` adds, once, that the app
 * is deployed either way: readiness is a report, not a gate.
 */
export function OperationAdvice({
  readiness,
  reason,
  proxySync,
  deployed,
  className,
}: {
  readiness?: string | null;
  reason?: string | null;
  proxySync?: string | null;
  /** e.g. "hello is deployed" */
  deployed?: string;
  className?: string;
}) {
  const advice = readinessAdvice(readiness ?? undefined, reason || undefined);
  const proxyNext = proxySyncNext(proxySync);
  if (!advice && !proxyNext) return null;
  return (
    <div className={cn("space-y-1 text-muted-foreground", className)} data-testid="operation-advice">
      {advice && (
        <p>
          {advice.meaning} {advice.next}
          {deployed && <> {deployed}; readiness is a report, not a gate.</>}
        </p>
      )}
      {proxyNext && <p>{proxyNext}</p>}
    </div>
  );
}
