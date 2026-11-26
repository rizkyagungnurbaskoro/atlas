import {
  Check,
  CircleCheck,
  CircleHelp,
  CircleStop,
  CircleX,
  Clock,
  HeartCrack,
  HeartPulse,
  History,
  LoaderCircle,
  TriangleAlert,
  Unplug,
  type LucideIcon,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { statusFor, type StatusIcon, type StatusInput, type StatusRole } from "@/lib/status";

const ICONS: Record<StatusIcon, LucideIcon> = {
  check: Check,
  "circle-check": CircleCheck,
  "circle-stop": CircleStop,
  "circle-x": CircleX,
  "circle-help": CircleHelp,
  loader: LoaderCircle,
  "heart-pulse": HeartPulse,
  "heart-crack": HeartCrack,
  "triangle-alert": TriangleAlert,
  clock: Clock,
  unplug: Unplug,
  history: History,
};

// Text uses the *-foreground token; the badge background is a 12% tint.
const BADGE: Record<StatusRole, string> = {
  success: "bg-success/12 text-success-foreground",
  warning: "bg-warning/12 text-warning-foreground",
  destructive: "bg-destructive/12 text-destructive-foreground",
  info: "bg-info/12 text-info-foreground",
  neutral: "bg-muted text-muted-foreground",
};
const LINE: Record<StatusRole, string> = {
  success: "text-success-foreground",
  warning: "text-warning-foreground",
  destructive: "text-destructive-foreground",
  info: "text-info-foreground",
  neutral: "text-muted-foreground",
};

export interface StatusIndicatorProps extends StatusInput {
  /** sm: a badge; md: an icon and label on a line. */
  size?: "sm" | "md";
  /** Overrides the mapped label (the role and icon stay). */
  label?: string;
  className?: string;
  "data-testid"?: string;
}

/** Icon + text label for a status; never color alone. Exposes data-status=<role>. */
export function StatusIndicator({ size = "sm", label, className, "data-testid": testId, ...input }: StatusIndicatorProps) {
  const s = statusFor(input);
  const Icon = ICONS[s.icon];
  return (
    <span
      data-status={s.role}
      data-testid={testId}
      className={cn(
        "inline-flex max-w-full items-center gap-1.5 font-medium",
        size === "sm" ? cn("rounded-sm px-2 py-0.5 text-xs", BADGE[s.role]) : cn("text-sm", LINE[s.role]),
        className,
      )}
    >
      <Icon className={cn("shrink-0", size === "sm" ? "size-3.5" : "size-4")} aria-hidden />
      <span className="min-w-0 break-words">{label ?? s.label}</span>
    </span>
  );
}
