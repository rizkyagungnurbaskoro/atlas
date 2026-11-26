// Return path after sign-in (ADR-0012, section 13: "Redirect after
// login accepts only same-origin relative paths"). The value comes from
// the URL, so it is untrusted: anything that is not a plain absolute
// path on this origin is dropped.

const MAX_LENGTH = 512;
// Path characters only: no scheme, authority, backslash, query, fragment,
// whitespace or control characters.
const SAFE_PATH = /^\/[A-Za-z0-9._~%/-]*$/;

/**
 * Returns `raw` when it is a same-origin relative path that is safe to
 * navigate to after sign-in, else null. Rejects "//host", "/\host",
 * "\\host", "javascript:", absolute URLs, encoded slashes or backslashes
 * that a browser could turn into an authority, and the login and API
 * routes themselves.
 */
export function safeNextPath(raw: string | null | undefined): string | null {
  if (typeof raw !== "string" || raw.length === 0 || raw.length > MAX_LENGTH) return null;
  if (!SAFE_PATH.test(raw)) return null;
  if (raw.startsWith("//")) return null;
  // Encoded "/" or "\" could be decoded into "//" or "/\" by a later step.
  if (/%(?:2f|5c)/i.test(raw)) return null;
  // Percent escapes must be well-formed.
  try {
    decodeURIComponent(raw);
  } catch {
    return null;
  }
  const base = "http://atlas.invalid";
  let url: URL;
  try {
    url = new URL(raw, base);
  } catch {
    return null;
  }
  if (url.origin !== base) return null;
  if (url.pathname === "/login" || url.pathname.startsWith("/login/")) return null;
  if (url.pathname === "/api" || url.pathname.startsWith("/api/")) return null;
  // The normalized path (dot segments resolved), never the raw input,
  // and checked again after normalization.
  if (url.pathname.startsWith("//")) return null;
  return url.pathname;
}

/** The login URL to send the browser to when its session has ended. */
export function expiredLoginURL(currentPath: string): string {
  const next = safeNextPath(currentPath);
  return next && next !== "/" ? `/login?reason=expired&next=${encodeURIComponent(next)}` : "/login?reason=expired";
}
