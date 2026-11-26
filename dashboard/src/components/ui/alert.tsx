import { cva, type VariantProps } from "class-variance-authority";
import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

const alertVariants = cva("relative w-full min-w-0 rounded-lg border bg-card px-4 py-3 text-sm", {
  variants: {
    variant: {
      default: "",
      success: "border-success/60",
      info: "border-info/60",
      warning: "border-warning/80",
      destructive: "border-destructive/60",
    },
  },
  defaultVariants: { variant: "default" },
});

/**
 * Results and notices. role="status" (polite) by default; only the
 * destructive variant interrupts with role="alert". Text inside uses
 * StatusIndicator or *-foreground tokens.
 */
export function Alert({ className, variant, role, ...props }: ComponentProps<"div"> & VariantProps<typeof alertVariants>) {
  return <div role={role ?? (variant === "destructive" ? "alert" : "status")} className={cn(alertVariants({ variant }), className)} {...props} />;
}
