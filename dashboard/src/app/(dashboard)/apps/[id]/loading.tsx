export default function Loading() {
  return (
    <div aria-busy="true" data-testid="page-loading" className="space-y-6">
      <p role="status" className="text-sm text-muted-foreground">
        Loading application…
      </p>
      <div aria-hidden className="space-y-3">
        <div className="h-4 w-40 rounded-md bg-muted" />
        <div className="h-7 w-56 rounded-md bg-muted" />
        <div className="h-40 rounded-lg border bg-muted/40" />
        <div className="h-64 rounded-lg border bg-muted/40" />
      </div>
    </div>
  );
}
