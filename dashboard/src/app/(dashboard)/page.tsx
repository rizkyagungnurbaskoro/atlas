import type { Metadata } from "next";
import Link from "next/link";
import type { ReactNode } from "react";
import { AutoRefresh } from "@/components/dashboard/auto-refresh";
import { ErrorState } from "@/components/dashboard/error-state";
import { PageHeader } from "@/components/dashboard/page-header";
import { ProxyCard } from "@/components/dashboard/proxy-card";
import { StatusIndicator } from "@/components/dashboard/status-indicator";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { appCounts, attentionItems, currentApps, nothingLine } from "@/lib/attention";
import { plural, renderTime, utcClock } from "@/lib/format";
import { proxyView } from "@/lib/proxy-copy";
import { requireSession } from "@/lib/server/auth";
import { getHealth, getProxyStatus, listApps } from "@/lib/server/data";

export const dynamic = "force-dynamic";
export const metadata: Metadata = { title: "Overview" };

// At most this many apps in the overview's compact list.
const COMPACT_APPS = 8;

const link = "text-accent-foreground underline underline-offset-4";

function Unavailable() {
  return (
    <>
      <span aria-hidden>—</span>
      <span className="sr-only">unavailable</span>
    </>
  );
}

function StripCell({ label, children, testId }: { label: string; children: ReactNode; testId: string }) {
  return (
    <div className="min-w-0 space-y-1 px-4 py-3" data-testid={testId}>
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-sm tabular-nums">{children}</dd>
    </div>
  );
}

export default async function OverviewPage() {
  await requireSession();
  const [health, proxyRes, appsRes] = await Promise.all([getHealth(), getProxyStatus(), listApps()]);
  const renderedAt = renderTime();

  // With the controller down nothing else is computed: one alert, "—" elsewhere.
  const up = health.ok;
  const proxy = up && proxyRes.ok ? proxyRes.data : null;
  const apps = up && appsRes.ok ? appsRes.data : null;
  const items = up ? attentionItems(proxy, apps) : [];
  const missing = up
    ? [
        ...(!proxyRes.ok ? [{ key: "proxy", text: `Proxy status unavailable: ${proxyRes.error}` }] : []),
        ...(!appsRes.ok ? [{ key: "apps", text: `Application list unavailable: ${appsRes.error}` }] : []),
      ]
    : [];
  const nothing = up && items.length === 0 && missing.length === 0 ? nothingLine(proxy, apps) : null;
  const counts = apps ? appCounts(apps) : null;
  const pv = proxy ? proxyView(proxy) : null;
  const listed = apps ? currentApps(apps).sort((a, b) => (a.plain < b.plain ? -1 : a.plain > b.plain ? 1 : 0)) : [];
  const count = up ? items.length : 1;

  return (
    <>
      <PageHeader title="Overview" updated={<AutoRefresh renderedAt={renderedAt} />} />

      <dl className="grid divide-y rounded-lg border bg-card md:grid-cols-3 md:divide-x md:divide-y-0" data-testid="system-strip">
        <StripCell label="Controller" testId="strip-controller">
          <StatusIndicator domain="controller" value={up ? "online" : "unreachable"} data-testid="controller-status" />
        </StripCell>
        <StripCell label="Proxy routing" testId="strip-proxy">
          {pv && proxy ? (
            <>
              <StatusIndicator status={pv.status} />
              {proxy.last_success && (
                <span className="text-muted-foreground">
                  {proxy.consecutive_failures > 0 ? "Last success" : "Synced"} {utcClock(proxy.last_success, renderedAt)}
                </span>
              )}
            </>
          ) : (
            <Unavailable />
          )}
        </StripCell>
        <StripCell label="Applications" testId="strip-apps">
          {counts ? (
            <span>
              <span data-testid="app-count">{counts.total}</span> {counts.total === 1 ? "application" : "applications"} ·{" "}
              <span data-testid="running-count">{counts.running}</span> running · {counts.notRunning} not running
            </span>
          ) : (
            <Unavailable />
          )}
        </StripCell>
      </dl>

      <section aria-labelledby="attention-title" className="space-y-3" data-testid="attention">
        <h2 id="attention-title" className="text-sm font-semibold">
          Needs attention{count > 0 ? ` (${count})` : ""}
        </h2>
        {!up ? (
          <ul className="space-y-2" data-testid="attention-list">
            <li data-attention="controller" data-status="destructive">
              <ErrorState title="The controller is unreachable" cause={health.error} status={health.status} retry="refresh" />
            </li>
          </ul>
        ) : (
          <>
            {items.length > 0 && (
              <ul className="divide-y rounded-lg border bg-card" data-testid="attention-list">
                {items.map((it) => (
                  <li key={it.key} data-attention={it.kind} data-status={it.status.role} className="flex flex-col gap-2 px-4 py-3 text-sm sm:flex-row sm:items-start sm:gap-4">
                    <div className="sm:w-44 sm:shrink-0">
                      <StatusIndicator status={it.status} />
                    </div>
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <p className="font-medium break-words">{it.title}</p>
                      {it.meaning && <p className="break-words text-muted-foreground">{it.meaning}</p>}
                      {it.lines && (
                        <ul className="space-y-0.5 break-words">
                          {it.lines.map((l, i) => (
                            <li key={`${i}:${l}`}>{l}</li>
                          ))}
                        </ul>
                      )}
                    </div>
                    <Link href={it.link.href} className={`inline-flex min-h-11 items-center self-start whitespace-nowrap sm:min-h-0 ${link}`}>
                      {it.link.label}
                    </Link>
                  </li>
                ))}
              </ul>
            )}
            {missing.map((m) => (
              <p key={m.key} className="flex flex-wrap items-center gap-2 text-sm" data-testid={`missing-${m.key}`}>
                <StatusIndicator status={{ label: "check missing", role: "warning", icon: "triangle-alert" }} />
                <span className="min-w-0 break-words">{m.text}</span>
              </p>
            ))}
            {nothing && (
              <p className="flex items-center gap-2 text-sm" data-testid="attention-nothing">
                <StatusIndicator status={{ label: "all clear", role: "success", icon: "circle-check" }} />
                <span>{nothing}</span>
              </p>
            )}
          </>
        )}
      </section>

      {up && (
        <div className="grid items-start gap-4 lg:grid-cols-2">
          {proxy ? (
            <ProxyCard status={proxy} apps={apps} now={renderedAt} />
          ) : (
            <Card data-testid="proxy-card">
              <CardHeader>
                <CardTitle>Proxy routing</CardTitle>
              </CardHeader>
              <CardContent>
                <p className="text-sm text-muted-foreground">{!proxyRes.ok ? `Proxy status unavailable: ${proxyRes.error}` : null}</p>
              </CardContent>
            </Card>
          )}
          <Card data-testid="overview-apps">
            <CardHeader>
              <CardTitle>Applications</CardTitle>
            </CardHeader>
            <CardContent className="space-y-3 text-sm">
              {!apps ? (
                <p className="text-muted-foreground">{!appsRes.ok ? `Application list unavailable: ${appsRes.error}` : null}</p>
              ) : listed.length === 0 ? (
                <p className="text-muted-foreground">
                  No applications yet.{" "}
                  <Link href="/deploy" className={link}>
                    Deploy one
                  </Link>
                </p>
              ) : (
                <>
                  <ul className="divide-y">
                    {listed.slice(0, COMPACT_APPS).map((a) => (
                      <li key={a.id} className="flex min-w-0 items-center justify-between gap-3 py-2 first:pt-0">
                        <Link href={`/apps/${encodeURIComponent(a.plain)}`} className="inline-flex min-h-11 min-w-0 items-center font-mono text-sm font-medium break-all underline-offset-4 hover:underline sm:min-h-0">
                          {a.plain}
                        </Link>
                        <StatusIndicator domain="state" value={a.state} />
                      </li>
                    ))}
                  </ul>
                  <Link href="/apps" className={link}>
                    {listed.length > COMPACT_APPS ? `View all ${plural(listed.length, "application")}` : "View all applications"}
                  </Link>
                </>
              )}
            </CardContent>
          </Card>
        </div>
      )}
    </>
  );
}
