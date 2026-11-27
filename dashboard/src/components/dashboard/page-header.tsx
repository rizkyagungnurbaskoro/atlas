import type { ReactNode } from "react";
import { cn } from "@/lib/utils";

/**
 * Page title (the one h1) with actions right-aligned (they wrap under the
 * title below sm), then a status row with "Updated Xs ago" right-aligned
 * from sm. Always renders the h1, also when the page's data failed to
 * load. `mono` is for identifiers (an app name).
 */
export function PageHeader({
  title,
  breadcrumb,
  status,
  actions,
  updated,
  mono = false,
}: {
  title: ReactNode;
  breadcrumb?: ReactNode;
  status?: ReactNode;
  actions?: ReactNode;
  updated?: ReactNode;
  mono?: boolean;
}) {
  return (
    <div className="space-y-2">
      {breadcrumb}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <h1 className={cn("min-w-0 text-xl font-semibold tracking-tight break-words", mono && "font-mono")}>{title}</h1>
        {actions && <div className="flex min-w-0 flex-col gap-2 sm:items-end">{actions}</div>}
        {/* Without a status row, "Updated" sits on the title row. */}
        {!actions && !status && updated && <div className="sm:pt-1.5">{updated}</div>}
      </div>
      {(status || (updated && actions)) && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          {status && <div className="flex min-w-0 flex-wrap items-center gap-2">{status}</div>}
          {updated && (actions || status) && <div className="sm:ml-auto">{updated}</div>}
        </div>
      )}
    </div>
  );
}
