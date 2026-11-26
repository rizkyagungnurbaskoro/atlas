"use client";

import { useRouter } from "next/navigation";
import { useEffect } from "react";
import { shouldPoll } from "@/lib/client/activity";

/**
 * Re-renders the server components periodically while the tab is
 * visible and the operator is active, so an unattended tab lets the
 * session expire.
 */
export function AutoRefresh({ intervalMs = 10_000 }: { intervalMs?: number }) {
  const router = useRouter();
  useEffect(() => {
    shouldPoll();
    const id = window.setInterval(() => {
      if (shouldPoll()) router.refresh();
    }, intervalMs);
    return () => window.clearInterval(id);
  }, [router, intervalMs]);
  return null;
}
