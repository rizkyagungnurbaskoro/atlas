import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import type { AppSummary, ProxyStatus } from "@/lib/api/types";
import { PROXY_ANCHOR } from "@/lib/attention";
import { attemptLine, failureLine, proxyView, skippedCopy, skippedName, type CopySegment } from "@/lib/proxy-copy";
import { CopyButton } from "./copy-button";
import { StatusIndicator } from "./status-indicator";

/** Text with inline commands as <code> (copy buttons are listed separately, see CommandList). */
export function CommandText({ segments, className }: { segments: CopySegment[]; className?: string }) {
  return (
    <p className={className}>
      {segments.map((s, i) =>
        "code" in s ? (
          <code key={i} className="rounded-sm bg-muted px-1 py-0.5 font-mono text-xs break-all">
            {s.code}
          </code>
        ) : (
          <span key={i}>{s.text}</span>
        ),
      )}
    </p>
  );
}

/** Each command of the next step once, with a copy button. */
export function CommandList({ segments }: { segments: CopySegment[] }) {
  const commands = [...new Set(segments.flatMap((s) => ("code" in s ? [s.code] : [])))];
  if (commands.length === 0) return null;
  return (
    <ul className="space-y-1" aria-label="Commands" data-testid="proxy-commands">
      {commands.map((c) => (
        <li key={c} className="flex min-w-0 items-center justify-between gap-2 rounded-md border bg-muted/40 py-0.5 pr-0.5 pl-2">
          <code className="min-w-0 font-mono text-xs break-all">{c}</code>
          <CopyButton value={c} label={`Copy command: ${c}`} />
        </li>
      ))}
    </ul>
  );
}

/**
 * Global proxy routing state: what it means, what to do, and when it
 * last synced (docs/design/polish-v0.2.1.md, P1-2). `now` is the server
 * render time, for "12 min ago".
 */
export function ProxyCard({ status, apps, now }: { status: ProxyStatus; apps: AppSummary[] | null; now: number }) {
  const v = proxyView(status);
  const failure = failureLine(status, now);
  const attempt = attemptLine(status, now);
  return (
    <Card data-testid="proxy-card" data-status={v.status.role} data-proxy-state={v.key} id={PROXY_ANCHOR.slice(1)}>
      <CardHeader className="flex-row flex-wrap items-center justify-between gap-2">
        <CardTitle>Proxy routing</CardTitle>
        <div className="flex flex-wrap items-center gap-2">
          <StatusIndicator status={v.status} data-testid="proxy-status" />
          {status.syncing && <StatusIndicator status={{ label: "syncing", role: "info", icon: "loader" }} />}
        </div>
      </CardHeader>
      <CardContent className="space-y-3 text-sm">
        <div className="space-y-1">
          <p className="font-medium" data-testid="proxy-title">
            {v.title}
          </p>
          <p className="text-muted-foreground">{v.meaning}</p>
          {v.next.length > 0 && (
            <div className="space-y-2">
              <div data-testid="proxy-next">
                <CommandText segments={v.next} />
              </div>
              <CommandList segments={v.next} />
            </div>
          )}
        </div>
        {(failure || attempt) && (
          <div className="space-y-0.5 text-muted-foreground tabular-nums">
            {failure && <p data-testid="proxy-failures">{failure}</p>}
            {attempt && <p>{attempt}</p>}
          </div>
        )}
        {status.skipped > 0 && (
          <div data-testid="proxy-skipped">
            <p className="font-medium">
              Skipped routes ({status.skipped})
            </p>
            <ul className="mt-1 space-y-1">
              {status.skipped_routes.map((r) => {
                const c = skippedCopy(r.reason);
                return (
                  <li key={`${r.container}:${r.reason}`} className="break-words">
                    <span className="font-mono text-xs">{skippedName(r.container, apps)}</span>: {c.copy} <span className="text-muted-foreground">{c.next}</span>
                  </li>
                );
              })}
            </ul>
          </div>
        )}
        <p className="text-xs text-muted-foreground">Status is kept in memory and resets when the controller restarts.</p>
      </CardContent>
    </Card>
  );
}
