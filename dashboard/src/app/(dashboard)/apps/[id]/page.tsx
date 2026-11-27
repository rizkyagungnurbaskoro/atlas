import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { AppActions } from "@/components/dashboard/app-actions";
import { AutoRefresh } from "@/components/dashboard/auto-refresh";
import { ErrorState } from "@/components/dashboard/error-state";
import { DetailGrid } from "@/components/dashboard/key-value-list";
import { LogViewer } from "@/components/dashboard/log-viewer";
import { AppLink } from "@/components/dashboard/app-link";
import { PageHeader } from "@/components/dashboard/page-header";
import { StatusIndicator } from "@/components/dashboard/status-indicator";
import { RollbackPanel } from "@/components/dashboard/rollback-panel";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { appName, baseAppName, isPreviousVersion, renderTime } from "@/lib/format";
import { requireSession } from "@/lib/server/auth";
import { appAddressing } from "@/lib/server/config";
import { validAppId } from "@/lib/server/bff";
import { getApp, listApps } from "@/lib/server/data";

export const dynamic = "force-dynamic";

type Props = { params: Promise<{ id: string }> };

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { id } = await params;
  return { title: validAppId(id) ? id : "Not found" };
}

export default async function AppDetailPage({ params }: Props) {
  await requireSession();
  const { id } = await params;
  if (!validAppId(id)) notFound();
  const previous = isPreviousVersion(id);
  const base = baseAppName(id);
  // A previous version needs to know whether its app exists (Start is
  // refused while both versions exist); an app whether it has a previous
  // version (manual rollback, design-system.md D3).
  const [app, list] = await Promise.all([getApp(id), listApps()]);
  const renderedAt = renderTime();
  const names = list.ok ? list.data.map((a) => appName(a.name)) : null;
  const baseExists = names ? names.includes(base) : previous;
  const rollbackAvailable = previous ? app.ok : names !== null && names.includes(`${base}_previous`);
  // Docker's status text ("Up 5 minutes") is only in the list, not in inspect.
  const dockerStatus = list.ok ? (list.data.find((a) => appName(a.name) === id)?.status ?? null) : null;

  return (
    <>
      <PageHeader
        breadcrumb={
          <nav aria-label="Breadcrumb" className="text-sm text-muted-foreground">
            <ol className="flex flex-wrap gap-1">
              <li>
                <Link href="/apps" className="underline-offset-4 hover:underline">
                  Applications
                </Link>
                <span aria-hidden> /</span>
              </li>
              <li aria-current="page" className="break-words">
                {id}
              </li>
            </ol>
          </nav>
        }
        title={id}
        mono
        status={
          app.ok ? (
            <>
              <StatusIndicator domain="state" value={app.data.state} exitCode={app.data.running ? undefined : app.data.exit_code} data-testid="app-state" />
              {app.data.health && <StatusIndicator domain="health" value={app.data.health} />}
              {previous && <StatusIndicator domain="previous" value="previous version" />}
              {dockerStatus && (
                <span className="text-xs text-muted-foreground" data-testid="docker-status">
                  {dockerStatus}
                </span>
              )}
            </>
          ) : undefined
        }
        actions={<AppActions name={id} state={app.ok ? app.data.state : null} running={app.ok && app.data.running} baseExists={baseExists} />}
        updated={<AutoRefresh renderedAt={renderedAt} />}
      />
      {app.ok && <AppLink name={id} addressing={appAddressing()} running={app.data.running} />}

      {previous ? (
        <RollbackPanel
          name={base}
          available={rollbackAvailable}
          bannerTestId="previous-banner"
          banner={
            <>
              <p className="font-medium">
                Previous version of{" "}
                <Link href={`/apps/${encodeURIComponent(base)}`} className="font-mono text-accent-foreground underline underline-offset-4">
                  {base}
                </Link>
                , kept by an incomplete redeploy.
              </p>
              <p className="mt-1 text-muted-foreground">Roll back to restore it as {base}. Deleting it removes the version you could roll back to.</p>
            </>
          }
        />
      ) : (
        <RollbackPanel
          name={base}
          available={rollbackAvailable}
          banner={
            <>
              <p className="font-medium">Incomplete redeploy.</p>
              <p className="mt-1 text-muted-foreground">
                The previous version{" "}
                <Link href={`/apps/${encodeURIComponent(`${base}_previous`)}`} className="font-mono text-accent-foreground underline underline-offset-4">
                  {base}_previous
                </Link>{" "}
                is kept. Roll back to restore it, or delete it to keep the current version.
              </p>
            </>
          }
        />
      )}

      {!app.ok ? (
        <ErrorState title={`Could not load ${id}`} cause={app.error} status={app.status} retry={app.status === 404 ? undefined : "refresh"} />
      ) : (
        <>
          <Card data-testid="app-detail">
            <CardHeader>
              <CardTitle>Details</CardTitle>
            </CardHeader>
            <CardContent>
              <DetailGrid
                items={[
                  { label: "Image", value: app.data.image, mono: true, copy: app.data.image },
                  { label: "Container ID", value: app.data.id.slice(0, 12), mono: true, copy: app.data.id, title: app.data.id },
                  { label: "Restarts", value: String(app.data.restart_count), mono: true },
                  app.data.running
                    ? { label: "Health", value: app.data.health ?? "no health check" }
                    : { label: "Last exit code", value: String(app.data.exit_code), mono: true },
                ]}
              />
            </CardContent>
          </Card>
          <Card id="logs">
            <CardHeader>
              <CardTitle>Logs</CardTitle>
            </CardHeader>
            <CardContent>
              <LogViewer name={id} />
            </CardContent>
          </Card>
        </>
      )}
    </>
  );
}
