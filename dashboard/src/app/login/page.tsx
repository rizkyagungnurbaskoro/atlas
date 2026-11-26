import { redirect } from "next/navigation";
import { currentSession } from "@/lib/server/auth";
import { LoginForm } from "./login-form";

export const dynamic = "force-dynamic";

export default async function LoginPage() {
  if (await currentSession()) redirect("/");
  return (
    <main className="flex min-h-screen items-center justify-center p-4">
      <div className="w-full max-w-sm space-y-6">
        <div className="space-y-1 text-center">
          <h1 className="text-2xl font-semibold tracking-tight">Atlas</h1>
          <p className="text-sm text-muted-foreground">Sign in to the operator dashboard</p>
        </div>
        <LoginForm />
      </div>
    </main>
  );
}
