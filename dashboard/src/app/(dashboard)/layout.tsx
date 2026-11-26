import Link from "next/link";
import { LogoutButton } from "@/components/dashboard/logout-button";
import { NavLinks } from "@/components/dashboard/nav-links";
import { requireSession } from "@/lib/server/auth";

export const dynamic = "force-dynamic";

export default async function DashboardLayout({ children }: { children: React.ReactNode }) {
  await requireSession();
  return (
    <div className="min-h-screen">
      <a
        href="#main"
        className="sr-only rounded-md bg-background px-3 py-2 text-sm font-medium focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:border"
      >
        Skip to content
      </a>
      <header className="border-b">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-x-3 px-4 py-1 sm:h-14 sm:flex-nowrap sm:gap-x-6 sm:px-6 sm:py-0">
          <Link href="/" className="inline-flex min-h-11 items-center font-semibold tracking-tight sm:min-h-9">
            Atlas
          </Link>
          <NavLinks />
          <div className="ml-auto">
            <LogoutButton />
          </div>
        </div>
      </header>
      <main id="main" tabIndex={-1} className="mx-auto max-w-6xl space-y-6 px-4 py-6 sm:px-6">
        {children}
      </main>
    </div>
  );
}
