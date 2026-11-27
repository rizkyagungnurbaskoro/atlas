import type { Metadata } from "next";
import Link from "next/link";
import { notFound } from "next/navigation";
import { ErrorState } from "@/components/dashboard/error-state";
import { PageHeader } from "@/components/dashboard/page-header";
import { isPreviousVersion } from "@/lib/format";
import { requireSession } from "@/lib/server/auth";
import { validAppId } from "@/lib/server/bff";
import { appAddressing } from "@/lib/server/config";
import { getApp } from "@/lib/server/data";
import { RedeployView } from "./redeploy-view";

export const dynamic = "force-dynamic";

type Props = { params: Promise<{ id: string }> };

// A previous version is never redeployed: only its app is.
const redeployable = (id: string) => validAppId(id) && !isPreviousVersion(id);

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { id } = await params;
  return { title: redeployable(id) ? `Redeploy ${id}` : "Not found" };
}

export default async function RedeployPage({ params }: Props) {
  await requireSession();
  const { id } = await params;
  if (!redeployable(id)) notFound();
  const app = await getApp(id);
  const href = `/apps/${encodeURIComponent(id)}`;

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
              <li className="break-words">
                <Link href={href} className="underline-offset-4 hover:underline">
                  {id}
                </Link>
                <span aria-hidden> /</span>
              </li>
              <li aria-current="page">Redeploy</li>
            </ol>
          </nav>
        }
        title={`Redeploy ${id}`}
      />
      {app.ok ? (
        <RedeployView name={id} image={app.data.image} addressing={appAddressing()} />
      ) : (
        <ErrorState title={`Could not load ${id}`} cause={app.error} status={app.status} retry={app.status === 404 ? undefined : "refresh"} />
      )}
    </>
  );
}
