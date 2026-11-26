import type { ReactNode } from "react";

/**
 * Page title (the one h1), a status row, actions right-aligned (they wrap
 * under the title below sm) and an "Updated Xs ago" slot. Always renders
 * the h1, also when the page's data failed to load.
 */
export function PageHeader({
  title,
  breadcrumb,
  status,
  actions,
  updated,
}: {
  title: ReactNode;
  breadcrumb?: ReactNode;
  status?: ReactNode;
  actions?: ReactNode;
  updated?: ReactNode;
}) {
  return (
    <div className="space-y-2">
      {breadcrumb}
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div className="min-w-0 space-y-2">
          <h1 className="text-xl font-semibold break-words">{title}</h1>
          {status && <div className="flex flex-wrap items-center gap-2">{status}</div>}
        </div>
        {(actions || updated) && (
          <div className="flex min-w-0 flex-col gap-2 sm:items-end">
            {actions}
            {updated}
          </div>
        )}
      </div>
    </div>
  );
}
