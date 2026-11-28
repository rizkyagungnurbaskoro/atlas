import { cn } from "@/lib/utils";

/**
 * The "horizon" mark (design-system.md, v0.2.1 identity): an apex on a
 * base line. Inline SVG in currentColor, so it follows the text color and
 * stays visible in forced colors. Always decorative: the visible
 * "atlas" text next to it is the accessible name.
 */
export function AtlasMark({ size = 20, className }: { size?: number; className?: string }) {
  return (
    <svg
      data-atlas-mark=""
      viewBox="0 0 20 20"
      width={size}
      height={size}
      aria-hidden="true"
      focusable="false"
      fill="none"
      stroke="currentColor"
      strokeWidth={2}
      className={cn("shrink-0", className)}
    >
      <path d="M3.5 15 10 4.5 16.5 15" strokeLinejoin="miter" strokeLinecap="square" />
      <path d="M2 17.5h16" />
    </svg>
  );
}
