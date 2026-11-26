"use client";

import { LogOut } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { apiFetch } from "@/lib/client/api";

/** Below sm only the icon shows; the accessible name stays "Sign out". */
export function LogoutButton() {
  const [pending, setPending] = useState(false);
  return (
    <Button
      variant="ghost"
      size="sm"
      className="max-sm:size-11 max-sm:px-0"
      disabled={pending}
      onClick={async () => {
        setPending(true);
        try {
          await apiFetch("/api/auth/logout", { method: "POST" });
        } finally {
          // Full navigation drops the client router cache of signed-in pages.
          // eslint-disable-next-line @next/next/no-location-assign-relative-destination
          window.location.assign("/login");
        }
      }}
    >
      <LogOut className="size-4" aria-hidden />
      <span className="max-sm:sr-only">{pending ? "Signing out…" : "Sign out"}</span>
    </Button>
  );
}
