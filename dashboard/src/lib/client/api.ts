"use client";

// Browser-side client for the dashboard's own /api routes. Never talks
// to the controller. Adds the session's CSRF token to unsafe requests.

import { expiredLoginURL } from "@/lib/next-path";

let csrfToken: string | null = null;

async function loadCsrfToken(): Promise<string> {
  const res = await fetch("/api/session", { credentials: "same-origin", cache: "no-store" });
  if (res.status === 401) {
    // Navigate on the next task, after callers have handled the error
    // (and a stream has left its in-flight state), so no beforeunload
    // prompt interrupts the sign-in redirect.
    const target = expiredLoginURL(window.location.pathname);
    window.setTimeout(() => window.location.assign(target), 0);
    throw new SessionExpired();
  }
  if (!res.ok) throw new Error("session check failed");
  const body = (await res.json()) as { csrf_token: string };
  csrfToken = body.csrf_token;
  return csrfToken;
}

export class SessionExpired extends Error {
  constructor() {
    super("session expired");
  }
}

export async function apiFetch(path: string, init: RequestInit = {}): Promise<Response> {
  const method = (init.method ?? "GET").toUpperCase();
  const unsafe = method !== "GET" && method !== "HEAD";
  const send = async () => {
    const headers = new Headers(init.headers);
    if (unsafe) headers.set("X-CSRF-Token", csrfToken ?? (await loadCsrfToken()));
    return fetch(path, { ...init, headers, credentials: "same-origin", cache: "no-store" });
  };
  let res = await send();
  if (res.status === 403 && unsafe && csrfToken !== null && init.body == null) {
    // The session may have been replaced from another tab: refresh the
    // token once. Requests with a body are not replayed (their stream
    // may be consumed); the caller shows the error instead.
    csrfToken = null;
    res = await send();
  }
  if (res.status === 401) {
    csrfToken = null;
    // Back to this page after sign-in: the path only (never the query,
    // which is where form input could be), validated as same-origin.
    window.location.assign(expiredLoginURL(window.location.pathname));
    throw new SessionExpired();
  }
  return res;
}
