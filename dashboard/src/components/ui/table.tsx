import type { ComponentProps } from "react";
import { cn } from "@/lib/utils";

/** Scrolls inside its own box, never the page. Callers add a TableCaption. */
export function Table({ className, ...props }: ComponentProps<"table">) {
  return (
    <div className="w-full overflow-x-auto">
      <table className={cn("w-full caption-bottom text-sm", className)} {...props} />
    </div>
  );
}
export const TableCaption = ({ className, ...p }: ComponentProps<"caption">) => <caption className={cn("mt-3 text-xs text-muted-foreground", className)} {...p} />;
export const TableHeader = ({ className, ...p }: ComponentProps<"thead">) => <thead className={cn("[&_tr]:border-b", className)} {...p} />;
export const TableBody = ({ className, ...p }: ComponentProps<"tbody">) => <tbody className={cn("[&_tr:last-child]:border-0", className)} {...p} />;
export const TableRow = ({ className, ...p }: ComponentProps<"tr">) => <tr className={cn("border-b hover:bg-muted/50", className)} {...p} />;
export const TableHead = ({ className, ...p }: ComponentProps<"th">) => (
  <th scope="col" className={cn("h-10 px-3 text-left align-middle font-medium text-muted-foreground", className)} {...p} />
);
export const TableCell = ({ className, ...p }: ComponentProps<"td">) => <td className={cn("px-3 py-2.5 align-middle", className)} {...p} />;
