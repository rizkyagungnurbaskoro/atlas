// Controller types, generated from api/openapi.json (npm run gen:api).
import type { components } from "./schema";

type S = components["schemas"];
export type AppSummary = S["AppSummary"];
export type AppDetail = S["AppDetail"];
export type ProxyStatus = S["ProxyStatus"];
export type Health = S["Health"];
export type AppLogs = S["AppLogs"];
export type DeploySpec = S["DeploySpec"];
export type StreamEvent = S["StreamEvent"];
export type LifecycleResponse = S["LifecycleResponse"];
export type LifecycleReadinessResponse = S["LifecycleReadinessResponse"];
export type RollbackResponse = S["RollbackResponse"];
export type ApiError = S["Error"];
