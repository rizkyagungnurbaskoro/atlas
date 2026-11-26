"use client";

import { TriangleAlert } from "lucide-react";
import { useRouter } from "next/navigation";
import { useEffect, useState, useTransition } from "react";
import { Button } from "@/components/ui/button";
import { shouldPoll } from "@/lib/client/activity";
import { ago, clockTime } from "@/lib/format";

const TICK_MS = 5_000;

/**
 * Re-renders the server components periodically while the tab is
 * visible and the operator is active, so an unattended tab lets the
 * session expire (ADR-0012, section 6). Shows when the data was last
 * rendered (`renderedAt`, set by the server component on each render),
 * whether updates are paused, and a warning when the data is older than
 * three intervals. The text is not a live region: polling is never
 * announced.
 */
export function AutoRefresh({ intervalMs = 10_000, renderedAt }: { intervalMs?: number; renderedAt?: number }) {
  const router = useRouter();
  const [now, setNow] = useState<number | null>(null);
  const [paused, setPaused] = useState(false);
  const [retrying, startRetry] = useTransition();

  useEffect(() => {
    shouldPoll();
    const first = window.setTimeout(() => setNow(Date.now()), 0);
    const poll = window.setInterval(() => {
      const ok = shouldPoll();
      setPaused(!ok);
      if (ok) router.refresh();
    }, intervalMs);
    const tick = window.setInterval(() => {
      setNow(Date.now());
      setPaused(!shouldPoll());
    }, TICK_MS);
    return () => {
      window.clearTimeout(first);
      window.clearInterval(poll);
      window.clearInterval(tick);
    };
  }, [router, intervalMs]);

  if (renderedAt === undefined) return null;
  const stale = now !== null && now - renderedAt > 3 * intervalMs;

  return (
    <p className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground tabular-nums sm:justify-end" data-testid="updated">
      {stale && !paused ? (
        <>
          <span className="inline-flex items-center gap-1 text-warning-foreground">
            <TriangleAlert className="size-3.5" aria-hidden />
            Data may be out of date: last updated <time dateTime={new Date(renderedAt).toISOString()}>{clockTime(renderedAt)}</time>
          </span>
          <Button variant="outline" size="sm" className="h-7 px-2 text-xs" aria-disabled={retrying || undefined} onClick={() => !retrying && startRetry(() => router.refresh())}>
            {retrying ? "Retrying…" : "Retry"}
          </Button>
        </>
      ) : (
        <span>
          Updated <time dateTime={new Date(renderedAt).toISOString()}>{now === null ? "just now" : ago(renderedAt, now)}</time>
          {paused && " · Updates paused while you are away"}
        </span>
      )}
    </p>
  );
}
