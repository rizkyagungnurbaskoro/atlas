import { cva, type VariantProps } from "class-variance-authority";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

// Status text always uses the *-foreground token on a 12% tint of the
// fill. For a status, render StatusIndicator rather than a bare Badge.
const badgeVariants = cva("inline-flex items-center gap-1 rounded-sm border border-transparent px-2 py-0.5 text-xs font-medium whitespace-nowrap", {
  variants: {
    variant: {
      default: "bg-secondary text-secondary-foreground",
      neutral: "bg-muted text-muted-foreground",
      success: "bg-success/12 text-success-foreground",
      warning: "bg-warning/12 text-warning-foreground",
      destructive: "bg-destructive/12 text-destructive-foreground",
      info: "bg-info/12 text-info-foreground",
      outline: "border-border text-foreground",
    },
  },
  defaultVariants: { variant: "default" },
});

export function Badge({ className, variant, ...props }: ComponentProps<"span"> & VariantProps<typeof badgeVariants>) {
  return <span className={cn(badgeVariants({ variant }), className)} {...props} />;
}
