import type { Metadata } from "next";
import Link from "next/link";
import { AutoRefresh } from "@/components/dashboard/auto-refresh";
import { EmptyState } from "@/components/dashboard/empty-state";
import { ErrorState } from "@/components/dashboard/error-state";
import { PageHeader } from "@/components/dashboard/page-header";
import { RollbackNotices } from "@/components/dashboard/rollback-panel";
import { StatusIndicator } from "@/components/dashboard/status-indicator";
import { Alert } from "@/components/ui/alert";
import { buttonVariants } from "@/components/ui/button";
import { Table, TableBody, TableCaption, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { AppSummary } from "@/lib/api/types";
import { appName, groupApps, renderTime } from "@/lib/format";
import { requireSession } from "@/lib/server/auth";
import { validAppId } from "@/lib/server/bff";
import { listApps } from "@/lib/server/data";

export const dynamic = "force-dynamic";
export const metadata: Metadata = { title: "Applications" };

const appHref = (name: string) => `/apps/${encodeURIComponent(name)}`;

function PreviousNote({ base }: { base: string }) {
  return (
    <span className="text-xs text-muted-foreground">
      Incomplete redeploy.{" "}
      <Link href={appHref(base)} className="text-accent-foreground underline underline-offset-4">
        Open {base}
      </Link>
    </span>
  );
}

export default async function AppsPage({ searchParams }: { searchParams: Promise<Record<string, string | string[] | undefined>> }) {
  await requireSession();
  const [apps, params] = await Promise.all([listApps(), searchParams]);
  const renderedAt = renderTime();

  // "Deleted <name>" after a delete: only a valid app name, and only while
  // the list no longer contains it, so a crafted link cannot claim it.
  const deletedParam = typeof params.deleted === "string" ? params.deleted : null;
  const deleted =
    deletedParam && validAppId(deletedParam) && apps.ok && !apps.data.some((a) => appName(a.name) === deletedParam) ? deletedParam : null;

  const groups = apps.ok ? groupApps(apps.data) : [];
  // Rows in display order: each app, then its previous version.
  const rows: { app: AppSummary; previousOf: string | null }[] = groups.flatMap((g) => [
    ...(g.app ? [{ app: g.app, previousOf: null }] : []),
    ...(g.previous ? [{ app: g.previous, previousOf: g.name }] : []),
  ]);

  return (
    <>
      <PageHeader title="Applications" updated={<AutoRefresh renderedAt={renderedAt} />} />
      {deleted && (
        <Alert variant="success" data-testid="deleted-result">
          Deleted {deleted}. Volumes were kept.
        </Alert>
      )}
      {/* Always rendered here, so a rollback result survives the refresh that removes the row. */}
      <RollbackNotices names={groups.filter((g) => g.previous).map((g) => g.name)} />
      {!apps.ok ? (
        <ErrorState title="Could not list applications" cause={apps.error} status={apps.status} retry="refresh" />
      ) : rows.length === 0 ? (
        <EmptyState
          data-testid="apps-empty"
          title="No applications yet"
          body={
            <>
              Deploy your first app. It is routed at <span className="font-mono">&lt;name&gt;.&lt;base domain&gt;</span> on the proxy port.
            </>
          }
          action={
            <Link href="/deploy" className={buttonVariants({ size: "sm" })}>
              Deploy application
            </Link>
          }
        />
      ) : (
        <>
          {/* Below md: one list item per app (name and state, image, Docker status). */}
          <ul className="divide-y rounded-lg border bg-card md:hidden" data-testid="apps-list" aria-label="Applications">
            {rows.map(({ app, previousOf }) => {
              const name = appName(app.name);
              return (
                <li key={app.id} className={previousOf ? "space-y-1 bg-muted/40 py-2 pr-4 pl-8" : "space-y-1 px-4 py-2"}>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <Link href={appHref(name)} className="inline-flex min-h-11 min-w-0 items-center font-mono font-medium break-all underline-offset-4 hover:underline">
                      {name}
                    </Link>
                    <StatusIndicator domain="state" value={app.state} />
                  </div>
                  <p className="font-mono text-xs break-words text-muted-foreground">{app.image}</p>
                  <p className="text-xs text-muted-foreground">{app.status}</p>
                  {previousOf && (
                    <div className="flex flex-wrap items-center gap-2">
                      <StatusIndicator domain="previous" value="previous version" />
                      <PreviousNote base={previousOf} />
                    </div>
                  )}
                </li>
              );
            })}
          </ul>

          {/* From md: the table. Only the name is a link (no nested interactive rows). */}
          <div className="hidden rounded-lg border bg-card md:block">
            <Table data-testid="apps-table">
              <TableCaption className="sr-only">Applications managed by Atlas; a previous version is listed under its application.</TableCaption>
              <TableHeader>
                <TableRow className="hover:bg-transparent">
                  <TableHead>Name</TableHead>
                  <TableHead>State</TableHead>
                  <TableHead>Image</TableHead>
                  <TableHead className="text-right">Container</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {rows.map(({ app, previousOf }) => {
                  const name = appName(app.name);
                  return (
                    <TableRow key={app.id} className={previousOf ? "bg-muted/40" : undefined}>
                      <TableCell className={previousOf ? "pl-8" : undefined}>
                        <div className="flex flex-col gap-1">
                          <Link href={appHref(name)} className="font-mono font-medium break-all underline-offset-4 hover:underline">
                            {name}
                          </Link>
                          {previousOf && (
                            <div className="flex flex-wrap items-center gap-2">
                              <StatusIndicator domain="previous" value="previous version" />
                              <PreviousNote base={previousOf} />
                            </div>
                          )}
                        </div>
                      </TableCell>
                      <TableCell>
                        <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
                          <StatusIndicator domain="state" value={app.state} />
                          <span className="text-xs text-muted-foreground">{app.status}</span>
                        </span>
                      </TableCell>
                      <TableCell className="font-mono text-xs break-words">{app.image}</TableCell>
                      <TableCell className="text-right font-mono text-xs text-muted-foreground tabular-nums">{app.id.slice(0, 12)}</TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </div>
        </>
      )}
    </>
  );
}
