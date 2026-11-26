import type { ReactNode } from "react";

export function EmptyState({ title, body, action, "data-testid": testId }: { title: string; body?: ReactNode; action?: ReactNode; "data-testid"?: string }) {
  return (
    <div className="rounded-lg border border-dashed px-4 py-8 text-center sm:px-6" data-testid={testId}>
      <h2 className="text-base font-medium">{title}</h2>
      {body && <p className="mt-1 text-sm text-muted-foreground">{body}</p>}
      {action && <div className="mt-4 flex justify-center">{action}</div>}
    </div>
  );
}
