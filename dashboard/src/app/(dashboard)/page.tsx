import Link from "next/link";
import { AutoRefresh } from "@/components/dashboard/auto-refresh";
import { ControllerErrorAlert } from "@/components/dashboard/controller-error";
import { ProxyCard } from "@/components/dashboard/proxy-card";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { appName, isPreviousVersion } from "@/lib/format";
import { requireSession } from "@/lib/server/auth";
import { getHealth, getProxyStatus, listApps } from "@/lib/server/data";

export const dynamic = "force-dynamic";

export default async function OverviewPage() {
  await requireSession();
  const [health, proxy, apps] = await Promise.all([getHealth(), getProxyStatus(), listApps()]);

  const counts = apps.ok
    ? {
        total: apps.data.filter((a) => !isPreviousVersion(appName(a.name))).length,
        running: apps.data.filter((a) => a.state === "running" && !isPreviousVersion(appName(a.name))).length,
        previous: apps.data.filter((a) => isPreviousVersion(appName(a.name))).length,
      }
    : null;

  return (
    <>
      <AutoRefresh />
      <div className="flex items-center justify-between">
        <h1 className="text-xl font-semibold">Overview</h1>
        <Badge variant={health.ok ? "success" : "destructive"} data-testid="controller-status">
          controller {health.ok ? "online" : "offline"}
        </Badge>
      </div>

      {!health.ok && <ControllerErrorAlert status={health.status} error={health.error} />}

      <div className="grid gap-4 md:grid-cols-3">
        <Card>
          <CardHeader>
            <CardTitle>Applications</CardTitle>
          </CardHeader>
          <CardContent>
            {counts ? (
              <p className="text-3xl font-semibold" data-testid="app-count">
                {counts.total}
              </p>
            ) : (
              <p className="text-sm text-destructive">unavailable</p>
            )}
            <Link href="/apps" className="text-sm text-muted-foreground underline-offset-4 hover:underline">
              View all
            </Link>
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>Running</CardTitle>
          </CardHeader>
          <CardContent>
            <p className="text-3xl font-semibold" data-testid="running-count">
              {counts ? counts.running : "—"}
            </p>
            {counts && counts.previous > 0 && (
              <p className="mt-1 text-sm text-warning" data-testid="previous-warning">
                {counts.previous} incomplete redeploy{counts.previous === 1 ? "" : "s"} (previous version kept)
              </p>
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
              <p className="text-sm text-destructive">{proxy.error}</p>
            </CardContent>
          </Card>
        )}
      </div>
    </>
  );
}
