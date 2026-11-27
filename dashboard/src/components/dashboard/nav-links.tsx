"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";
import { cn } from "@/lib/utils";

const ITEMS = [
  { href: "/", label: "Overview" },
  { href: "/apps", label: "Applications" },
  { href: "/deploy", label: "Deploy" },
] as const;

/** Header navigation; the current page has aria-current="page". */
export function NavLinks() {
  const pathname = usePathname();
  return (
    <nav aria-label="Main" className="min-w-0">
      <ul className="flex flex-wrap gap-x-3 text-sm sm:gap-x-4">
        {ITEMS.map((it) => {
          const exact = pathname === it.href;
          const section = exact || (it.href !== "/" && pathname.startsWith(`${it.href}/`));
          return (
            <li key={it.href}>
              <Link
                href={it.href}
                aria-current={exact ? "page" : undefined}
                className={cn(
                  "inline-flex min-h-11 items-center underline-offset-[6px] hover:text-foreground sm:min-h-9",
                  section ? "font-medium text-foreground underline decoration-accent decoration-2" : "text-muted-foreground",
                )}
              >
                {it.label}
              </Link>
            </li>
          );
        })}
      </ul>
    </nav>
  );
}
