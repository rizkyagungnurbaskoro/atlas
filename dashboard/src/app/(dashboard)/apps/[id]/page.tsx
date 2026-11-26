import Link from "next/link";
import { notFound } from "next/navigation";
import { AppActions } from "@/components/dashboard/app-actions";
import { AutoRefresh } from "@/components/dashboard/auto-refresh";
import { ControllerErrorAlert } from "@/components/dashboard/controller-error";
import { LogsPanel } from "@/components/dashboard/logs-panel";
import { HealthBadge, StateBadge } from "@/components/dashboard/status";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { appName } from "@/lib/format";
import { requireSession } from "@/lib/server/auth";
import { validAppId } from "@/lib/server/bff";
import { getApp } from "@/lib/server/data";

export const dynamic = "force-dynamic";

export default async function AppDetailPage({ params }: { params: Promise<{ id: string }> }) {
  await requireSession();
  const { id } = await params;
  if (!validAppId(id)) notFound();
  const app = await getApp(id);

  return (
    <>
      <AutoRefresh />
      <div className="text-sm text-muted-foreground">
        <Link href="/apps" className="hover:underline">
          Applications
        </Link>{" "}
        / {id}
      </div>
      {!app.ok ? (
        <ControllerErrorAlert status={app.status} error={app.error} />
      ) : (
        <Card data-testid="app-detail">
          <CardHeader>
            <h1 className="text-xl font-semibold">{appName(app.data.name)}</h1>
            <div className="flex gap-2">
              <StateBadge state={app.data.state} />
            </div>
            <div className="pt-2">
              <AppActions name={id} running={app.data.running} />
            </div>
          </CardHeader>
          <CardContent>
            <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-2 text-sm">
              <dt className="text-muted-foreground">Image</dt>
              <dd className="font-mono text-xs">{app.data.image}</dd>
              <dt className="text-muted-foreground">Container ID</dt>
              <dd className="break-all font-mono text-xs">{app.data.id}</dd>
              <dt className="text-muted-foreground">Running</dt>
              <dd>{app.data.running ? "yes" : "no"}</dd>
              <dt className="text-muted-foreground">Health check</dt>
              <dd>
                <HealthBadge health={app.data.health} />
              </dd>
              <dt className="text-muted-foreground">Restart count</dt>
              <dd>{app.data.restart_count}</dd>
              <dt className="text-muted-foreground">Last exit code</dt>
              <dd>{app.data.exit_code}</dd>
            </dl>
          </CardContent>
        </Card>
      )}
      {app.ok && (
        <Card>
          <CardHeader>
            <CardTitle>Logs</CardTitle>
          </CardHeader>
          <CardContent>
            <LogsPanel name={id} />
          </CardContent>
        </Card>
      )}
    </>
  );
}
