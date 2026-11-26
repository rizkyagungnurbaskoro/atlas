import { json } from "@/lib/server/guard";

export const dynamic = "force-dynamic";

// Unknown /api/* paths answer JSON, never the HTML 404 page.
const notFound = () => json(404, { error: "not found" });
export { notFound as GET, notFound as POST, notFound as PUT, notFound as PATCH, notFound as DELETE };
