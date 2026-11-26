"use client";

// Browser-side client for the dashboard's own /api routes. Never talks
// to the controller. Adds the session's CSRF token to unsafe requests.

let csrfToken: string | null = null;

async function loadCsrfToken(): Promise<string> {
  const res = await fetch("/api/session", { credentials: "same-origin", cache: "no-store" });
  if (res.status === 401) throw new SessionExpired();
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
  const headers = new Headers(init.headers);
  if (method !== "GET" && method !== "HEAD") {
    headers.set("X-CSRF-Token", csrfToken ?? (await loadCsrfToken()));
  }
  const res = await fetch(path, { ...init, headers, credentials: "same-origin", cache: "no-store" });
  if (res.status === 401) {
    csrfToken = null;
    // eslint-disable-next-line @next/next/no-location-assign-relative-destination
    window.location.assign("/login");
    throw new SessionExpired();
  }
  return res;
}
