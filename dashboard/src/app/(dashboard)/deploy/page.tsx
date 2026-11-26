import type { Metadata } from "next";
import { PageHeader } from "@/components/dashboard/page-header";
import { requireSession } from "@/lib/server/auth";
import { DeployFormView } from "./deploy-form";

export const dynamic = "force-dynamic";
export const metadata: Metadata = { title: "Deploy" };

export default async function DeployPage() {
  await requireSession();
  return (
    <>
      <PageHeader title="Deploy an application" />
      <DeployFormView />
    </>
  );
}
