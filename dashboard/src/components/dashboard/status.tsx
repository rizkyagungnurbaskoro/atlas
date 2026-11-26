import { Badge } from "@/components/ui/badge";
import { stateTone } from "@/lib/format";

export function StateBadge({ state }: { state: string }) {
  return <Badge variant={stateTone(state)}>{state}</Badge>;
}

export function HealthBadge({ health }: { health?: string | undefined }) {
  if (!health) return <span className="text-muted-foreground">—</span>;
  const v = health === "healthy" ? "success" : health === "unhealthy" ? "destructive" : "warning";
  return <Badge variant={v}>{health}</Badge>;
}
