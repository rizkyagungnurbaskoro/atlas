import Link from "next/link";
import { EmptyState } from "@/components/dashboard/empty-state";
import { buttonVariants } from "@/components/ui/button";

export default function NotFound() {
  return (
    <>
      <h1 className="text-xl font-semibold">Not found</h1>
      <EmptyState
        title="There is no page here"
        body="Application names use lowercase letters, digits and hyphens."
        action={
          <Link href="/apps" className={buttonVariants({ variant: "outline", size: "sm" })}>
            Open application list
          </Link>
        }
      />
    </>
  );
}
