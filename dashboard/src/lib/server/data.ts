import "server-only";
import type { AppDetail, AppSummary, Health, ProxyStatus } from "@/lib/api/types";
import { ControllerError, readJSON } from "./bff";

// Reads for server components. Callers must hold a session
// (requireSession) before calling these.

export type Result<T> = { ok: true; data: T } | { ok: false; status: number; error: string };

async function wrap<T>(p: Promise<T>): Promise<Result<T>> {
  try {
    return { ok: true, data: await p };
  } catch (e) {
    if (e instanceof ControllerError) return { ok: false, status: e.status, error: e.message };
    return { ok: false, status: 500, error: "unexpected error" };
  }
}

export const getHealth = () => wrap(readJSON<Health>("/health", 5_000));
export const getProxyStatus = () => wrap(readJSON<ProxyStatus>("/proxy/status", 5_000));
export const listApps = () => wrap(readJSON<AppSummary[]>("/apps", 30_000));
export const getApp = (id: string) => wrap(readJSON<AppDetail>(`/apps/${id}`, 15_000));
