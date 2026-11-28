import { ExternalLink } from "lucide-react";
import { appURL, type AppAddressing } from "@/lib/appurl";

/**
 * The URL an app is routed at through the proxy (ADR-0007), or nothing
 * for names that are not routed (<name>_previous). Opens in a new tab
 * without a referrer or an opener.
 */
export function AppLink({ name, addressing, running = true }: { name: string; addressing: AppAddressing; running?: boolean }) {
  const url = appURL(name, addressing);
  if (!url) return null;
  return (
    <p className="text-sm" data-testid="app-url">
      <a href={url} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 font-mono text-accent-foreground underline underline-offset-4">
        {url.replace(/^http:\/\//, "")}
        <ExternalLink className="size-3.5" aria-hidden />
        <span className="sr-only"> (opens in a new tab)</span>
      </a>
      {!running && <span className="ml-2 text-muted-foreground">not running; the proxy answers 404 until it starts</span>}
    </p>
  );
}
