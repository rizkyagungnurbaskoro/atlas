import Link from "next/link";
import { AtlasMark } from "@/components/dashboard/atlas-mark";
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
        className="sr-only rounded-md bg-card px-3 py-2 text-sm font-medium focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:border"
      >
        Skip to content
      </a>
      {/* The 2px accent rule is the "horizon line" (design-system.md, v0.2.1 identity). */}
      <header className="border-t-2 border-b border-t-accent bg-card">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center gap-x-3 px-4 py-0.5 sm:h-12 sm:flex-nowrap sm:gap-x-6 sm:px-6 sm:py-0">
          <Link href="/" className="inline-flex min-h-11 items-center gap-2 rounded-sm text-[15px] font-semibold tracking-[-0.02em] text-foreground sm:min-h-9">
            <AtlasMark className="text-accent" />
            atlas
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
