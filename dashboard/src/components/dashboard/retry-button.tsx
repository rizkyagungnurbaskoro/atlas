"use client";

import { RotateCw } from "lucide-react";
import { useRouter } from "next/navigation";
import { useTransition } from "react";
import { Button } from "@/components/ui/button";

/**
 * Re-runs the page's server reads (router.refresh) or a given reset.
 * Uses aria-disabled while pending so the button keeps focus.
 */
export function RetryButton({ onRetry }: { onRetry?: () => void }) {
  const router = useRouter();
  const [pending, startTransition] = useTransition();
  return (
    <Button
      variant="outline"
      size="sm"
      aria-disabled={pending || undefined}
      onClick={() => {
        if (pending) return;
        startTransition(() => (onRetry ? onRetry() : router.refresh()));
      }}
    >
      <RotateCw className="size-4" aria-hidden />
      {pending ? "Retrying…" : "Retry"}
    </Button>
  );
}
