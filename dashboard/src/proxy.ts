import { NextResponse, type NextRequest } from "next/server";
import { classifyHost, dashboardHost, hostPort } from "@/lib/server/addr";

// Adds security headers and a per-request CSP nonce, and refuses
// non-loopback Host headers (DNS rebinding). Authentication is NOT done
// here: every route handler and page checks the session itself.

function escapeHTML(s: string): string {
  return s.replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);
}

export function buildCSP(nonce: string, dev: boolean): string {
  return [
    "default-src 'self'",
    `script-src 'self' 'nonce-${nonce}' 'strict-dynamic'${dev ? " 'unsafe-eval'" : ""}`,
    `style-src 'self' 'nonce-${nonce}'`,
    "style-src-attr 'unsafe-inline'",
    "img-src 'self' data:",
    "font-src 'self'",
    `connect-src 'self'${dev ? " ws:" : ""}`,
    "object-src 'none'",
    "base-uri 'none'",
    "form-action 'self'",
    "frame-ancestors 'none'",
  ].join("; ");
}

export function proxy(request: NextRequest) {
  const host = request.headers.get("host");
  const expected = dashboardHost();
  const kind = classifyHost(host, expected);
  if (kind === "loopback" && (request.method === "GET" || request.method === "HEAD") && !request.nextUrl.pathname.startsWith("/api/")) {
    // Bare 127.0.0.1/localhost: point the browser to the dashboard host,
    // where the session cookie is isolated from app ports. A page with a
    // link, not a redirect: Next.js rewrites a Location on its own
    // origin to a relative path, which would loop on the wrong host.
    // Path only, never the query, and HTML-escaped.
    const port = hostPort(host ?? "");
    const target = escapeHTML(`http://${expected}${port ? `:${port}` : ""}${request.nextUrl.pathname}`);
    const body = `<!doctype html><meta charset="utf-8"><title>Atlas</title><p>The Atlas dashboard is served at <a href="${target}">${target}</a>.</p>`;
    return new NextResponse(body, {
      status: 421,
      headers: {
        "Content-Type": "text/html; charset=utf-8",
        "Cache-Control": "no-store",
        "Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'",
        "X-Content-Type-Options": "nosniff",
        "Referrer-Policy": "no-referrer",
      },
    });
  }
  if (kind !== "dashboard") {
    return new NextResponse(JSON.stringify({ error: "forbidden" }), {
      status: 403,
      headers: { "Content-Type": "application/json", "Cache-Control": "no-store" },
    });
  }
  const nonce = Buffer.from(crypto.getRandomValues(new Uint8Array(16))).toString("base64");
  const csp = buildCSP(nonce, process.env.NODE_ENV === "development");

  const requestHeaders = new Headers(request.headers);
  requestHeaders.set("x-nonce", nonce);
  requestHeaders.set("Content-Security-Policy", csp);
  const response = NextResponse.next({ request: { headers: requestHeaders } });
  response.headers.set("Content-Security-Policy", csp);
  response.headers.set("X-Content-Type-Options", "nosniff");
  response.headers.set("Referrer-Policy", "no-referrer");
  response.headers.set("X-Frame-Options", "DENY");
  response.headers.set("Cross-Origin-Opener-Policy", "same-origin");
  response.headers.set("Cross-Origin-Resource-Policy", "same-origin");
  response.headers.set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()");
  if (!request.nextUrl.pathname.startsWith("/_next/static")) {
    response.headers.set("Cache-Control", "no-store");
  }
  return response;
}

export const config = {
  matcher: ["/((?!_next/static|_next/image|favicon.ico).*)"],
};
