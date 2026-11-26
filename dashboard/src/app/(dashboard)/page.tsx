import type { Metadata } from "next";
import Link from "next/link";
import { AutoRefresh } from "@/components/dashboard/auto-refresh";
import { ErrorState } from "@/components/dashboard/error-state";
import { PageHeader } from "@/components/dashboard/page-header";
import { ProxyCard } from "@/components/dashboard/proxy-card";
import { StatusIndicator } from "@/components/dashboard/status-indicator";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { appName, baseAppName, isPreviousVersion, renderTime } from "@/lib/format";
import { requireSession } from "@/lib/server/auth";
import { getHealth, getProxyStatus, listApps } from "@/lib/server/data";

export const dynamic = "force-dynamic";
export const metadata: Metadata = { title: "Overview" };

function Count({ value, testId }: { value: number | null; testId: string }) {
  return (
    <p className="text-3xl font-semibold tabular-nums" data-testid={testId}>
      {value === null ? <><span aria-hidden>—</span><span className="sr-only">unavailable</span></> : value}
    </p>
  );
}

export default async function OverviewPage() {
  await requireSession();
  const [health, proxy, apps] = await Promise.all([getHealth(), getProxyStatus(), listApps()]);
  const renderedAt = renderTime();

  const names = apps.ok ? apps.data.map((a) => appName(a.name)) : [];
  const current = apps.ok ? apps.data.filter((a) => !isPreviousVersion(appName(a.name))) : [];
  const previous = names.filter(isPreviousVersion).map(baseAppName).sort();
  const counts = apps.ok ? { total: current.length, running: current.filter((a) => a.state === "running").length } : null;

  return (
    <>
      <PageHeader
        title="Overview"
        status={<StatusIndicator domain="controller" value={health.ok ? "online" : "unreachable"} data-testid="controller-status" />}
        updated={<AutoRefresh renderedAt={renderedAt} />}
      />

      {/* One error for the Controller; the cards then show "—". */}
      {!health.ok ? (
        <ErrorState title="The controller is unreachable" cause={health.error} status={health.status} retry="refresh" />
      ) : (
        !apps.ok && <ErrorState title="Could not list applications" cause={apps.error} status={apps.status} retry="refresh" />
      )}

      <div className="grid gap-4 md:grid-cols-3">
        <Card>
          <CardHeader>
            <CardTitle>Applications</CardTitle>
          </CardHeader>
          <CardContent className="space-y-1">
            <Count value={counts?.total ?? null} testId="app-count" />
            <Link href="/apps" className="text-sm text-muted-foreground underline underline-offset-4 hover:text-foreground">
              View all applications
            </Link>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>Running</CardTitle>
          </CardHeader>
          <CardContent className="space-y-2">
            <Count value={counts?.running ?? null} testId="running-count" />
            {previous.length > 0 && (
              <div className="space-y-1 text-sm" data-testid="previous-warning">
                <StatusIndicator domain="previous" value={`${previous.length} incomplete redeploy${previous.length === 1 ? "" : "s"}`} />
                <p className="text-muted-foreground">
                  Previous version kept for{" "}
                  {previous.map((n, i) => (
                    <span key={n}>
                      {i > 0 && ", "}
                      <Link href={`/apps/${encodeURIComponent(n)}`} className="text-foreground underline underline-offset-4">
                        {n}
                      </Link>
                    </span>
                  ))}
                  .
                </p>
              </div>
            )}
          </CardContent>
        </Card>
        {proxy.ok ? (
          <ProxyCard status={proxy.data} />
        ) : (
          <Card>
            <CardHeader>
              <CardTitle>Proxy routing</CardTitle>
            </CardHeader>
            <CardContent>
              {health.ok ? (
                <p className="text-sm text-destructive-foreground">{proxy.error}</p>
              ) : (
                <p className="text-sm text-muted-foreground">
                  <><span aria-hidden>—</span><span className="sr-only">unavailable</span></>
                </p>
              )}
            </CardContent>
          </Card>
        )}
      </div>
    </>
  );
}
