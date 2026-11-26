"use client";

import { useRouter } from "next/navigation";
import { useRef, useState, type FormEvent } from "react";
import { errorId, FieldError } from "@/components/dashboard/field";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { safeNextPath } from "@/lib/next-path";

export function LoginForm({ next }: { next: string | null }) {
  const router = useRouter();
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const input = useRef<HTMLInputElement>(null);

  async function onSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = e.currentTarget;
    const password = (new FormData(form).get("password") as string | null) ?? "";
    setPending(true);
    setError(null);
    let failure: string | null = null;
    try {
      const res = await fetch("/api/auth/login", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ password }),
        credentials: "same-origin",
      });
      if (res.status === 204) {
        form.reset();
        // Validated again here: the prop came from the URL.
        router.replace(safeNextPath(next) ?? "/");
        router.refresh();
        return;
      }
      if (res.status === 429) {
        const wait = res.headers.get("Retry-After");
        failure = `Too many attempts. Try again in ${wait ?? "a few"} seconds.`;
      } else if (res.status === 401) {
        failure = "Incorrect password.";
      } else {
        failure = "Sign-in failed. Check the dashboard logs.";
      }
    } catch {
      failure = "The dashboard server is unreachable.";
    } finally {
      setPending(false);
    }
    setError(failure);
    input.current?.focus();
    input.current?.select();
  }

  return (
    <form onSubmit={onSubmit} className="space-y-4" noValidate>
      <div className="space-y-2">
        <Label htmlFor="password">Password</Label>
        <Input
          ref={input}
          id="password"
          name="password"
          type="password"
          autoComplete="current-password"
          required
          autoFocus
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? errorId("password") : undefined}
        />
        {error && (
          <div role="alert">
            <FieldError id={errorId("password")}>{error}</FieldError>
          </div>
        )}
      </div>
      <Button type="submit" className="w-full" disabled={pending}>
        {pending ? "Signing in…" : "Sign in"}
      </Button>
      <p className="text-center text-xs text-muted-foreground">Supported browsers: Chromium and Firefox.</p>
    </form>
  );
}
