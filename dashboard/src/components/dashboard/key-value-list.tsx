import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { CopyButton } from "./copy-button";

export interface KeyValueItem {
  label: string;
  value: ReactNode;
  mono?: boolean;
  /** Text to copy; adds a copy button. May differ from the shown value (a full ID). */
  copy?: string;
  /** Tooltip with the full value when the shown value is shortened. */
  title?: string;
}

function Value({ it }: { it: KeyValueItem }) {
  const empty = it.value === null || it.value === undefined || it.value === "";
  return (
    <>
      {empty ? (
        <>
          <span aria-hidden>—</span>
          <span className="sr-only">none</span>
        </>
      ) : (
        <span className="min-w-0 break-words [overflow-wrap:anywhere]" title={it.title}>
          {it.value}
        </span>
      )}
      {it.copy && (
        <span className="self-center">
          <CopyButton value={it.copy} label={`Copy ${it.label.toLowerCase()}`} />
        </span>
      )}
    </>
  );
}

/** A <dl>: two columns from sm, stacked below. Empty values render "—". */
export function KeyValueList({ items, className }: { items: KeyValueItem[]; className?: string }) {
  return (
    <dl className={cn("grid gap-x-6 gap-y-1 text-sm sm:grid-cols-[max-content_minmax(0,1fr)] sm:items-baseline sm:gap-y-2", className)}>
      {items.map((it) => (
        <div key={it.label} className="contents [&:not(:first-child)>dt]:max-sm:mt-2">
          <dt className="text-muted-foreground">{it.label}</dt>
          <dd className={cn("flex min-w-0 items-baseline gap-1", it.mono && "font-mono text-xs tabular-nums")}>
            <Value it={it} />
          </dd>
        </div>
      ))}
    </dl>
  );
}

/** A <dl> of label-over-value cells: one column, two from sm, four from lg. */
export function DetailGrid({ items, className }: { items: KeyValueItem[]; className?: string }) {
  return (
    <dl className={cn("grid gap-x-6 gap-y-3 text-sm sm:grid-cols-2 lg:grid-cols-4", className)}>
      {items.map((it) => (
        <div key={it.label} className="min-w-0 space-y-0.5">
          <dt className="text-xs text-muted-foreground">{it.label}</dt>
          <dd className={cn("flex min-h-8 min-w-0 items-center gap-1", it.mono && "font-mono text-xs tabular-nums")}>
            <Value it={it} />
          </dd>
        </div>
      ))}
    </dl>
  );
}
