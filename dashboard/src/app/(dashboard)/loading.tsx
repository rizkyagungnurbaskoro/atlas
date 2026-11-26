// Shown while a dashboard page's server reads run (GET /apps may take
// long). A skeleton in the final layout, no spinner.
export default function Loading() {
  return (
    <div aria-busy="true" data-testid="page-loading" className="space-y-6">
      <p role="status" className="text-sm text-muted-foreground">
        Loading…
      </p>
      <div aria-hidden className="space-y-3">
        <div className="h-7 w-48 rounded-md bg-muted" />
        <div className="grid gap-4 md:grid-cols-3">
          <div className="h-32 rounded-lg border bg-muted/40" />
          <div className="h-32 rounded-lg border bg-muted/40" />
          <div className="h-32 rounded-lg border bg-muted/40" />
        </div>
      </div>
    </div>
  );
}
