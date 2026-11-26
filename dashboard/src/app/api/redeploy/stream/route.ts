import { streamHandler } from "@/lib/server/routes";

export const dynamic = "force-dynamic";
export const POST = streamHandler("/redeploy/stream");
