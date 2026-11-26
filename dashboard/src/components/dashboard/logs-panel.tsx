"use client";

import { Pause, Play } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import type { AppLogs } from "@/lib/api/types";
import { shouldPoll } from "@/lib/client/activity";
import { apiFetch } from "@/lib/client/api";
import { sanitizeLogText } from "@/lib/logtext";

const POLL_MS = 5_000;

/** Polls the last 100 log lines while visible; logs render as text only. */
export function LogsPanel({ name }: { name: string }) {
  const [text, setText] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [paused, setPaused] = useState(false);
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
        }
      } catch {
        if (!stopped) setError("Logs are unavailable.");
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
    const el = pre.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [text]);

  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between">
        <p className="text-xs text-muted-foreground">Last 100 lines, refreshed every 5 seconds while you are active{paused ? " (paused)" : ""}.</p>
        <Button variant="ghost" size="sm" onClick={() => setPaused(!paused)}>
          {paused ? <Play className="size-4" /> : <Pause className="size-4" />}
          {paused ? "Resume" : "Pause"}
        </Button>
      </div>
      {error && <p className="text-sm text-destructive">{error}</p>}
      <pre ref={pre} className="max-h-[28rem] overflow-auto rounded-md border bg-muted/40 p-3 font-mono text-xs whitespace-pre-wrap break-all" data-testid="logs">
        {text === null ? "Loading…" : text === "" ? "No log output." : text}
      </pre>
    </div>
  );
}
