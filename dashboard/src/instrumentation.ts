// Fails fast on invalid configuration or a non-loopback bind, before
// the server accepts requests (ADR-0012, section 3).
export async function register(): Promise<void> {
  if (process.env.NEXT_RUNTIME === "nodejs") {
    const { checkStartup } = await import("./startup-check");
    checkStartup();
  }
}
