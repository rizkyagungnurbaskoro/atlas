import { CircleX } from "lucide-react";
import { RetryButton } from "./retry-button";

// One fixed next step per BFF/Controller status (never derived from input).
const HINTS: Record<number, string> = {
  502: "Check that atlas-controller is running on loopback and that ATLAS_API_TOKEN matches.",
  504: "The controller did not answer in time. Retry in a moment.",
  404: "No Atlas application has this name.",
  403: "This container is not managed by Atlas.",
  500: "Check the controller logs, then retry.",
};

export function hintForStatus(status: number): string | undefined {
  return HINTS[status];
}

/**
 * What failed (title), the Controller or BFF message verbatim (cause), one
 * next step, and Retry. `retry` is "refresh" from server components, or a
 * reset function from an error boundary.
 */
export function ErrorState({
  title,
  cause,
  status,
  next,
  retry,
  "data-testid": testId = "controller-error",
}: {
  title: string;
  cause: string;
  status?: number;
  next?: string;
  retry?: "refresh" | (() => void);
  "data-testid"?: string;
}) {
  const hint = next ?? (status !== undefined ? hintForStatus(status) : undefined);
  return (
    <div role="alert" className="rounded-lg border border-destructive/60 bg-card px-4 py-3 text-sm" data-testid={testId}>
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div className="min-w-0 space-y-1">
          <p className="flex items-center gap-2 font-medium text-destructive-foreground">
            <CircleX className="size-4 shrink-0" aria-hidden />
            {title}
          </p>
          <p className="break-words">{cause}</p>
          {hint && <p className="text-muted-foreground">{hint}</p>}
        </div>
        {retry && <RetryButton onRetry={retry === "refresh" ? undefined : retry} />}
      </div>
    </div>
  );
}
