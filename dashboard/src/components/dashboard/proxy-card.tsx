import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import type { ProxyStatus } from "@/lib/api/types";
import { formatTime } from "@/lib/format";
import { proxyStatusValue } from "@/lib/status";
import { StatusIndicator } from "./status-indicator";

const errorText: Record<string, string> = {
  docker_unavailable: "Docker Engine is unavailable",
  proxy_missing: "atlas-proxy container is missing; run atlas init",
  proxy_unmanaged: "atlas-proxy is not managed by Atlas",
  proxy_unavailable: "atlas-proxy is not running",
  timeout: "Proxy sync timed out",
  sync_failed: "Nginx rejected the configuration; the previous one was kept",
};

export function ProxyCard({ status }: { status: ProxyStatus }) {
  return (
    <Card data-testid="proxy-card">
      <CardHeader>
        <CardTitle>Proxy routing</CardTitle>
        <div className="flex flex-wrap items-center gap-2">
          <StatusIndicator domain="proxy" value={proxyStatusValue(status)} />
          {status.syncing && <StatusIndicator domain="state" value="restarting" label="syncing" />}
        </div>
      </CardHeader>
      <CardContent>
        <dl className="grid grid-cols-2 gap-x-4 gap-y-2 text-sm tabular-nums">
          <dt className="text-muted-foreground">Routes</dt>
          <dd>{status.routes}</dd>
          <dt className="text-muted-foreground">Last success</dt>
          <dd>{formatTime(status.last_success)}</dd>
          <dt className="text-muted-foreground">Last attempt</dt>
          <dd>
            {formatTime(status.last_attempt)}
            {status.last_trigger ? ` (${status.last_trigger})` : ""}
          </dd>
          <dt className="text-muted-foreground">Consecutive failures</dt>
          <dd>{status.consecutive_failures}</dd>
        </dl>
        {status.last_error_class && (
          <p className="mt-3 text-sm text-destructive-foreground">{errorText[status.last_error_class] ?? status.last_error_class}</p>
        )}
        {status.skipped > 0 && (
          <div className="mt-3 text-sm">
            <p className="text-muted-foreground">Skipped routes ({status.skipped})</p>
            <ul className="mt-1 space-y-0.5 font-mono text-xs break-words">
              {status.skipped_routes.map((r) => (
                <li key={r.container}>
                  {r.container}: {r.reason}
                </li>
              ))}
            </ul>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
