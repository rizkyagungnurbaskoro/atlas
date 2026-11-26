import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import type { ProxyStatus } from "@/lib/api/types";
import { formatTime } from "@/lib/format";

const errorText: Record<string, string> = {
  docker_unavailable: "Docker Engine is unavailable",
  proxy_missing: "atlas-proxy container is missing; run atlas init",
  proxy_unmanaged: "atlas-proxy is not managed by Atlas",
  proxy_unavailable: "atlas-proxy is not running",
  timeout: "Proxy sync timed out",
  sync_failed: "Nginx rejected the configuration; the previous one was kept",
};

export function proxyState(p: ProxyStatus): { label: string; tone: "success" | "warning" | "destructive" } {
  if (p.last_attempt === null) return { label: "pending first sync", tone: "warning" };
  if (p.consecutive_failures > 0) return { label: "degraded", tone: "destructive" };
  return { label: "in sync", tone: "success" };
}

export function ProxyCard({ status }: { status: ProxyStatus }) {
  const state = proxyState(status);
  return (
    <Card data-testid="proxy-card">
      <CardHeader>
        <CardTitle>Proxy routing</CardTitle>
        <div className="flex items-center gap-2">
          <Badge variant={state.tone}>{state.label}</Badge>
          {status.syncing && <Badge variant="outline">syncing</Badge>}
        </div>
      </CardHeader>
      <CardContent>
        <dl className="grid grid-cols-2 gap-x-4 gap-y-2 text-sm">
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
          <p className="mt-3 text-sm text-destructive">{errorText[status.last_error_class] ?? status.last_error_class}</p>
        )}
        {status.skipped > 0 && (
          <div className="mt-3 text-sm">
            <p className="text-muted-foreground">Skipped routes ({status.skipped})</p>
            <ul className="mt-1 space-y-0.5 font-mono text-xs">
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
