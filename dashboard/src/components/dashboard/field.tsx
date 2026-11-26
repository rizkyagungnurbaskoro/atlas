"use client";

import { CircleAlert } from "lucide-react";
import { forwardRef, type ComponentProps, type ReactNode } from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";

/** Joins the ids that describe a control; undefined when there are none. */
export function describedBy(...ids: (string | false | null | undefined)[]): string | undefined {
  const list = ids.filter(Boolean);
  return list.length ? list.join(" ") : undefined;
}

export const errorId = (id: string) => `${id}-error`;
export const hintId = (id: string) => `${id}-hint`;

/** Field error text, prefixed with an icon. */
export function FieldError({ id, children }: { id: string; children: ReactNode }) {
  return (
    <p id={id} className="flex items-start gap-1 text-xs text-destructive-foreground">
      <CircleAlert className="mt-px size-3.5 shrink-0" aria-hidden />
      <span>{children}</span>
    </p>
  );
}

/**
 * Visible label, hint and error. The input is described by hint + error
 * and is aria-invalid while an error shows (design-system.md, Field).
 */
export function Field({
  id,
  label,
  hint,
  error,
  required,
  className,
  ...props
}: { id: string; label: string; hint?: ReactNode; error?: string | undefined; required?: boolean } & ComponentProps<"input">) {
  return (
    <div className={cn("min-w-0 space-y-1.5", className)}>
      <Label htmlFor={id}>
        {label}
        {required && <span className="text-muted-foreground"> (required)</span>}
      </Label>
      <Input
        id={id}
        name={id}
        required={required}
        aria-invalid={error ? true : undefined}
        aria-describedby={describedBy(hint ? hintId(id) : undefined, error ? errorId(id) : undefined)}
        {...props}
      />
      {hint && (
        <p id={hintId(id)} className="text-xs text-muted-foreground">
          {hint}
        </p>
      )}
      {error && <FieldError id={errorId(id)}>{error}</FieldError>}
    </div>
  );
}

export interface SummaryItem {
  /** id of the control to focus. */
  target: string | null;
  label: string;
  message: string;
}

/**
 * Form-level summary (role="alert"); the form focuses it after a failed
 * submit. Each item links to its control.
 */
export const ErrorSummary = forwardRef<HTMLDivElement, { title: string; items: SummaryItem[]; children?: ReactNode }>(function ErrorSummary(
  { title, items, children },
  ref,
) {
  return (
    <div ref={ref} tabIndex={-1} role="alert" aria-labelledby="error-summary-title" className="rounded-lg border border-destructive/60 bg-card px-4 py-3 text-sm" data-testid="error-summary">
      <h2 id="error-summary-title" className="flex items-center gap-2 font-medium text-destructive-foreground">
        <CircleAlert className="size-4 shrink-0" aria-hidden />
        {title}
      </h2>
      <ul className="mt-2 list-disc space-y-1 pl-5">
        {items.map((it, i) => (
          <li key={i} className="break-words">
            {it.target ? (
              <a
                href={`#${it.target}`}
                className="underline underline-offset-4"
                onClick={(e) => {
                  const el = document.getElementById(it.target!);
                  if (!el) return;
                  e.preventDefault();
                  el.focus();
                  el.scrollIntoView({ block: "center" });
                }}
              >
                {it.label}: {it.message}
              </a>
            ) : (
              <span>{it.message}</span>
            )}
          </li>
        ))}
      </ul>
      {children}
    </div>
  );
});
