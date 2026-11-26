import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import { CopyButton } from "./copy-button";

export interface KeyValueItem {
  label: string;
  value: ReactNode;
  mono?: boolean;
  /** Text to copy; adds a copy button. */
  copy?: string;
}

/** A <dl>: two columns from sm, stacked below. Empty values render "—". */
export function KeyValueList({ items, className }: { items: KeyValueItem[]; className?: string }) {
  return (
    <dl className={cn("grid gap-x-6 gap-y-1 text-sm sm:grid-cols-[max-content_minmax(0,1fr)] sm:gap-y-2", className)}>
      {items.map((it) => {
        const empty = it.value === null || it.value === undefined || it.value === "";
        return (
          <div key={it.label} className="contents [&:not(:first-child)>dt]:max-sm:mt-2">
            <dt className="text-muted-foreground">{it.label}</dt>
            <dd className={cn("flex min-w-0 items-center gap-1", it.mono && "font-mono text-xs tabular-nums")}>
              {empty ? (
                <><span aria-hidden>—</span><span className="sr-only">none</span></>
              ) : (
                <span className="min-w-0 break-words [overflow-wrap:anywhere]">{it.value}</span>
              )}
              {it.copy && <CopyButton value={it.copy} label={`Copy ${it.label.toLowerCase()}`} />}
            </dd>
          </div>
        );
      })}
    </dl>
  );
}
