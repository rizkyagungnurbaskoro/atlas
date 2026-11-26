"use client";

import { ArrowDownToLine, Pause, Play } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import type { AppLogs } from "@/lib/api/types";
import { shouldPoll } from "@/lib/client/activity";
import { apiFetch, SessionExpired } from "@/lib/client/api";
import { ago, clockTime } from "@/lib/format";
import { sanitizeLogText } from "@/lib/logtext";
import { cn } from "@/lib/utils";
import { CopyButton } from "./copy-button";

const POLL_MS = 5_000;
// Docker's RFC 3339 timestamp prefix (logs are requested with timestamps).
const TIMESTAMP = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})) /;
// Within this many pixels of the end counts as "at the bottom".
const BOTTOM_SLACK = 24;

function ToggleButton({ pressed, onClick, children }: { pressed: boolean; onClick: () => void; children: React.ReactNode }) {
  return (
    <Button variant={pressed ? "secondary" : "ghost"} size="sm" aria-pressed={pressed} onClick={onClick}>
      {children}
    </Button>
  );
}

/**
 * Polls the last 100 log lines while visible; logs render as text only
 * (never as HTML) and are never in a live region. Auto-scroll follows the
 * end only while the operator is at the bottom.
 */
export function LogViewer({ name }: { name: string }) {
  const [text, setText] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [updatedAt, setUpdatedAt] = useState<number | null>(null);
  const [now, setNow] = useState<number | null>(null);
  const [paused, setPaused] = useState(false);
  const [follow, setFollow] = useState(true);
  const [wrap, setWrap] = useState(true);
  const [timestamps, setTimestamps] = useState(true);
  const pre = useRef<HTMLPreElement>(null);

  useEffect(() => {
    if (paused) return;
    let stopped = false;
    let inFlight = false;
    const load = async (first = false) => {
      if (inFlight || (!first && !shouldPoll())) return;
      inFlight = true;
      try {
        const res = await apiFetch(`/api/apps/${encodeURIComponent(name)}/logs`);
        const body = (await res.json()) as AppLogs | { error: string };
        if (stopped) return;
        if ("error" in body) setError(body.error);
        else {
          setError(null);
          setText(sanitizeLogText(body.logs));
          setUpdatedAt(Date.now());
        }
      } catch (e) {
        if (!stopped && !(e instanceof SessionExpired)) setError("Logs are unavailable.");
      } finally {
        inFlight = false;
      }
    };
    void load(true);
    const id = window.setInterval(() => void load(), POLL_MS);
    return () => {
      stopped = true;
      window.clearInterval(id);
    };
  }, [name, paused]);

  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), POLL_MS);
    return () => window.clearInterval(id);
  }, []);

  const scrollToEnd = useCallback(() => {
    const el = pre.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, []);

  // New text: stay at the end only while following.
  useLayoutEffect(() => {
    if (follow) scrollToEnd();
  }, [text, wrap, timestamps, follow, scrollToEnd]);

  const onScroll = () => {
    const el = pre.current;
    if (!el) return;
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight <= BOTTOM_SLACK;
    if (atBottom !== follow) setFollow(atBottom);
  };

  const lines = text ? text.replace(/\n$/, "").split("\n") : [];

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs text-muted-foreground tabular-nums">
          Last 100 lines, refreshed every 5 seconds while you are active
          {paused ? " (paused)" : ""}
          {updatedAt !== null && <> · Updated {ago(updatedAt, now ?? updatedAt)}</>}
        </p>
        <div className="flex flex-wrap gap-1" role="toolbar" aria-label="Log display">
          <ToggleButton pressed={follow} onClick={() => (follow ? setFollow(false) : (setFollow(true), scrollToEnd()))}>
            Follow
          </ToggleButton>
          <ToggleButton pressed={wrap} onClick={() => setWrap(!wrap)}>
            Wrap
          </ToggleButton>
          <ToggleButton pressed={timestamps} onClick={() => setTimestamps(!timestamps)}>
            Timestamps
          </ToggleButton>
          <Button variant="ghost" size="sm" aria-pressed={paused} onClick={() => setPaused(!paused)}>
            {paused ? <Play className="size-4" aria-hidden /> : <Pause className="size-4" aria-hidden />}
            {paused ? "Resume" : "Pause"}
          </Button>
          {text ? <CopyButton value={text} label="Copy logs" /> : null}
        </div>
      </div>
      {error && (
        <p className="text-sm text-destructive-foreground" data-testid="logs-error">
          {updatedAt !== null ? `Showing logs from ${clockTime(updatedAt)}; refresh failed: ${error}` : error}
        </p>
      )}
      <div className="relative">
        <pre
          ref={pre}
          tabIndex={0}
          aria-label={`Logs for ${name}`}
          onScroll={onScroll}
          className={cn(
            "max-h-[28rem] min-h-24 overflow-auto rounded-md border bg-muted/40 p-3 font-mono text-xs leading-[18px]",
            wrap ? "whitespace-pre-wrap break-words" : "whitespace-pre",
          )}
          data-testid="logs"
        >
          {text === null
            ? "Loading…"
            : text === ""
              ? "No log output."
              : lines.map((line, i) => {
                  const m = TIMESTAMP.exec(line);
                  return (
                    <span key={i} className="block">
                      {m ? (
                        <>
                          {timestamps && <span className="text-muted-foreground">{m[1]} </span>}
                          {line.slice(m[0].length)}
                        </>
                      ) : (
                        line || " "
                      )}
                    </span>
                  );
                })}
        </pre>
        {!follow && text && (
          <Button variant="secondary" size="sm" className="absolute right-3 bottom-3 border" onClick={() => (setFollow(true), scrollToEnd())}>
            <ArrowDownToLine className="size-4" aria-hidden />
            Jump to latest
          </Button>
        )}
      </div>
    </div>
  );
}
