"use client";

import { ErrorState } from "@/components/dashboard/error-state";

// Unexpected render errors in the dashboard segment. The message is
// generic: server error details are not sent to the browser.
export default function DashboardError({ reset }: { error: Error & { digest?: string }; reset: () => void }) {
  return (
    <>
      <h1 className="text-xl font-semibold">Something went wrong</h1>
      <ErrorState
        title="This page could not be shown"
        cause="An unexpected error occurred while rendering the page."
        next="Retry; if it keeps failing, check the dashboard logs."
        retry={reset}
        data-testid="page-error"
      />
    </>
  );
}
