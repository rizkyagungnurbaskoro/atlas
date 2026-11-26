import { requireSession } from "@/lib/server/auth";
import { DeployFormView } from "./deploy-form";

export const dynamic = "force-dynamic";

export default async function DeployPage() {
  await requireSession();
  return (
    <>
      <h1 className="text-xl font-semibold">Deploy an application</h1>
      <DeployFormView />
    </>
  );
}
