import Link from "next/link";
import { AutoRefresh } from "@/components/dashboard/auto-refresh";
import { ControllerErrorAlert } from "@/components/dashboard/controller-error";
import { StateBadge } from "@/components/dashboard/status";
import { Badge } from "@/components/ui/badge";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { appName, isPreviousVersion } from "@/lib/format";
import { requireSession } from "@/lib/server/auth";
import { listApps } from "@/lib/server/data";

export const dynamic = "force-dynamic";

export default async function AppsPage() {
  await requireSession();
  const apps = await listApps();

  return (
    <>
      <AutoRefresh />
      <h1 className="text-xl font-semibold">Applications</h1>
      {!apps.ok ? (
        <ControllerErrorAlert status={apps.status} error={apps.error} />
      ) : apps.data.length === 0 ? (
        <p className="text-sm text-muted-foreground" data-testid="apps-empty">
          No applications yet. <Link href="/deploy" className="underline underline-offset-4">Deploy one</Link>.
        </p>
      ) : (
        <Table data-testid="apps-table">
          <TableHeader>
            <TableRow>
              <TableHead>Name</TableHead>
              <TableHead>Image</TableHead>
              <TableHead>State</TableHead>
              <TableHead>Status</TableHead>
              <TableHead>Container</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {[...apps.data]
              .sort((a, b) => appName(a.name).localeCompare(appName(b.name)))
              .map((a) => {
                const name = appName(a.name);
                return (
                  <TableRow key={a.id}>
                    <TableCell className="font-medium">
                      <Link href={`/apps/${encodeURIComponent(name)}`} className="underline-offset-4 hover:underline">
                        {name}
                      </Link>
                      {isPreviousVersion(name) && (
                        <Badge variant="warning" className="ml-2">
                          previous version
                        </Badge>
                      )}
                    </TableCell>
                    <TableCell className="font-mono text-xs">{a.image}</TableCell>
                    <TableCell>
                      <StateBadge state={a.state} />
                    </TableCell>
                    <TableCell className="text-muted-foreground">{a.status}</TableCell>
                    <TableCell className="font-mono text-xs text-muted-foreground">{a.id.slice(0, 12)}</TableCell>
                  </TableRow>
                );
              })}
          </TableBody>
        </Table>
      )}
    </>
  );
}
