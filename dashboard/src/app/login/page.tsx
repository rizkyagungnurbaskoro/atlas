import type { Metadata } from "next";
import { redirect } from "next/navigation";
import { AtlasMark } from "@/components/dashboard/atlas-mark";
import { Alert } from "@/components/ui/alert";
import { Card } from "@/components/ui/card";
import { safeNextPath } from "@/lib/next-path";
import { currentSession } from "@/lib/server/auth";
import { LoginForm } from "./login-form";

export const dynamic = "force-dynamic";
export const metadata: Metadata = { title: "Sign in" };

export default async function LoginPage({ searchParams }: { searchParams: Promise<Record<string, string | string[] | undefined>> }) {
  const params = await searchParams;
  // Untrusted: only a same-origin relative path survives (ADR-0012 §13).
  const next = safeNextPath(typeof params.next === "string" ? params.next : null);
  const expired = params.reason === "expired";
  if (await currentSession()) redirect(next ?? "/");
  return (
    <main className="flex min-h-screen items-center justify-center p-4">
      <div className="w-full max-w-sm space-y-6">
        <div className="flex flex-col items-center gap-2 text-center">
          <AtlasMark size={32} className="text-accent" />
          <h1 className="text-xl font-semibold tracking-[-0.02em]">atlas</h1>
          <p className="text-sm text-muted-foreground">Sign in to the operator dashboard</p>
        </div>
        {expired && (
          <Alert variant="info" data-testid="session-expired">
            <p className="font-medium">Your session ended after 30 minutes of inactivity. Sign in to continue.</p>
            <p className="mt-1 text-muted-foreground">Form input that was not submitted, such as a deploy form, was not kept.</p>
          </Alert>
        )}
        <Card className="p-4 sm:p-6">
          <LoginForm next={next} />
        </Card>
      </div>
    </main>
  );
}
