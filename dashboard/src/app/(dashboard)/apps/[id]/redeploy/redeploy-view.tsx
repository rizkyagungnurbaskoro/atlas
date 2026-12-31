"use client";

import type { AppAddressing } from "@/lib/appurl";
import { AppLink } from "@/components/dashboard/app-link";
import { CircleCheck, CircleX, TriangleAlert, X } from "lucide-react";
import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { ConfirmAction } from "@/components/dashboard/confirm-action";
import { ErrorState } from "@/components/dashboard/error-state";
import { RollbackPanel } from "@/components/dashboard/rollback-panel";
import { SpecForm } from "@/components/dashboard/spec-form";
import { OperationAdvice } from "@/components/dashboard/operation-advice";
import { StatusIndicator } from "@/components/dashboard/status-indicator";
import { focusProgressOnSmallScreens, StagePreview, StreamTimeline, type OutcomeView } from "@/components/dashboard/stream-timeline";
import { useStream } from "@/components/dashboard/use-stream";
import { Alert } from "@/components/ui/alert";
import type { StreamEvent } from "@/lib/api/types";
import { emptyForm, type DeployForm } from "@/lib/deploy-form";
import { classifyRedeploy, streamProxySync, type RedeployOutcome } from "@/lib/redeploy";

const ENV_NOTE = "Atlas does not store ports, limits, volumes, environment values or the readiness check. Enter them again; the image is prefilled.";

// Inspect returns only the image: ports, limits, volumes and env must be
// entered again (design-system.md, D3 "Redeploy"). No deploy defaults,
// so nothing changes silently.
function initialForm(name: string, image: string): DeployForm {
  return { ...emptyForm(), name, image, container_port: "", memory_mb: "", cpus: "" };
}

/**
 * Redeploy form (shared with Deploy) and its NDJSON progress, with the
 * D3 outcomes: success (optionally the previous version kept), failed
 * with nothing changed, rolled back, rollback failed (in-place manual
 * rollback), and 503 before the stream. Cancel needs the typed name:
 * a canceled redeploy rolls back.
 */
export function RedeployView({ name, image, addressing }: { name: string; image: string; addressing: AppAddressing }) {
  const { run, running, start, cancel } = useStream();
  const [canceled, setCanceled] = useState(false);
  const rejectedRef = useRef<HTMLDivElement>(null);
  const progressHeading = useRef<HTMLHeadingElement>(null);
  const outcome: RedeployOutcome = run ? classifyRedeploy(run) : { kind: "running" };
  const rejected = run !== null && run.requestStatus !== null && run.outcome.state === "error";
  const validation = rejected && run.requestStatus === 400;

  // A refusal before the stream (409, 503, ...) is shown in the progress
  // column; move focus there so it is not missed. A 400 is shown at its
  // field and the form's error summary takes focus instead.
  useEffect(() => {
    if (rejected && !validation) rejectedRef.current?.focus();
  }, [rejected, validation, run]);

  const appHref = `/apps/${encodeURIComponent(name)}`;
  const openApp = (
    <div className="space-y-1">
      <Link href={appHref} className="inline-block text-accent-foreground underline underline-offset-4">
        Open {name}
      </Link>
      <AppLink name={name} addressing={addressing} />
    </div>
  );

  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <SpecForm
        initial={initialForm(name, image)}
        fixedName
        verb="redeploy"
        addressing={addressing}
        ariaLabel={`Redeploy ${name}`}
        data-testid="redeploy-form"
        submitLabel={`Redeploy ${name}`}
        pendingLabel="Redeploying…"
        running={running}
        note={
          <Alert variant="warning" role="note" data-testid="redeploy-note">
            <p className="flex items-start gap-2">
              <TriangleAlert className="mt-0.5 size-4 shrink-0 text-warning-foreground" aria-hidden />
              {ENV_NOTE}
            </p>
          </Alert>
        }
        onSubmit={(spec) => {
          setCanceled(false);
          focusProgressOnSmallScreens(progressHeading.current);
          return start("/api/redeploy/stream", spec);
        }}
      />

      <div className="min-w-0 space-y-3 lg:sticky lg:top-4 lg:self-start">
        <h2 ref={progressHeading} tabIndex={-1} className="text-sm font-semibold" data-testid="progress-heading">
          Progress
        </h2>
        {!run && (
          <>
            <StagePreview kind="redeploy" />
            <p className="text-sm text-muted-foreground">The current version keeps running until the new one is ready. If the new one fails, Atlas rolls back.</p>
          </>
        )}
        {validation && <p className="text-sm text-muted-foreground">The controller refused the redeploy; nothing changed. Fix the form and submit again.</p>}
        {run && rejected && !validation && (
          <div ref={rejectedRef} tabIndex={-1} data-testid="redeploy-outcome" data-outcome={outcome.kind}>
            {outcome.kind === "shutting-down" ? (
              <ErrorState title={`Redeploy of ${name} did not start`} cause={outcome.message} next="Nothing changed. Submit the form again after the controller restarts." />
            ) : (
              <ErrorState
                title="Redeploy failed; nothing changed."
                cause={outcome.kind === "nothing-changed" ? outcome.message : ""}
                next={
                  outcome.kind === "nothing-changed" && outcome.message === "Application operation in progress"
                    ? `Another operation is running for ${name}. Wait for it to finish, then retry.`
                    : outcome.kind === "nothing-changed" && outcome.message.startsWith("Application has a previous version")
                      ? `Open ${name} to roll back or delete the previous version first.`
                      : undefined
                }
                status={outcome.kind === "nothing-changed" ? (outcome.status ?? undefined) : undefined}
              />
            )}
          </div>
        )}
        {run && !rejected && (
          <StreamTimeline
            run={run}
            kind="redeploy"
            name={name}
            cancelAction={
              <ConfirmAction
                level="typed"
                verb="Cancel the redeploy of"
                target={name}
                triggerLabel="Cancel redeploy"
                consequence={`The redeploy stops. If the current version of ${name} was already replaced, Atlas rolls back to it. Volumes are kept.`}
                icon={<X className="size-4" aria-hidden />}
                onConfirm={() => {
                  setCanceled(true);
                  cancel();
                }}
              />
            }
            outcomeView={outcomeView(outcome, run.events, name, canceled, openApp)}
          />
        )}
      </div>
    </div>
  );
}

function Indicators({ event, events, deployed }: { event?: StreamEvent; events: StreamEvent[]; deployed?: string }) {
  const proxy = streamProxySync(events);
  return (
    <>
      <div className="flex flex-wrap gap-2">
        {event?.readiness && <StatusIndicator domain="readiness" value={event.readiness} reason={event.readiness_reason || undefined} data-testid="outcome-readiness" />}
        {proxy && <StatusIndicator domain="proxy-sync" value={proxy} data-testid="outcome-proxy" />}
      </div>
      <OperationAdvice readiness={event?.readiness} reason={event?.readiness_reason} proxySync={proxy} deployed={deployed} />
    </>
  );
}

function outcomeView(outcome: RedeployOutcome, events: StreamEvent[], name: string, canceled: boolean, openApp: React.ReactNode): OutcomeView | null {
  const common = { "data-testid": "redeploy-outcome", "data-outcome": outcome.kind };
  switch (outcome.kind) {
    case "running":
    case "shutting-down":
      return null;
    case "success":
      return {
        ...common,
        tone: outcome.previousKept ? "warning" : "success",
        announce: `Redeployed ${name}.${outcome.previousKept ? " The previous version was kept." : ""}`,
        content: (
          <>
            <p className="flex items-center gap-2 font-medium text-success-foreground">
              <CircleCheck className="size-4 shrink-0" aria-hidden />
              Redeployed {name}
            </p>
            <Indicators event={outcome.event} events={events} deployed={`${name} is deployed`} />
            {outcome.previousKept && (
              <div className="space-y-1" data-testid="previous-kept">
                <p className="flex flex-wrap items-center gap-2">
                  <StatusIndicator domain="previous" value="previous version kept" />
                  <span>Atlas could not remove the previous version.</span>
                </p>
                <Link href={`/apps/${encodeURIComponent(`${name}_previous`)}`} className="inline-block underline underline-offset-4">
                  Open {name}_previous
                </Link>
              </div>
            )}
            {openApp}
          </>
        ),
      };
    case "nothing-changed":
      return {
        ...common,
        tone: "destructive",
        content: (
          <div role="alert" className="space-y-1">
            <p className="flex items-center gap-2 font-medium text-destructive-foreground">
              <CircleX className="size-4 shrink-0" aria-hidden />
              Redeploy failed; nothing changed.
            </p>
            <p className="break-words">{outcome.message}</p>
            {openApp}
          </div>
        ),
      };
    case "restored":
      return {
        ...common,
        tone: "warning",
        announce: `Redeploy failed; the previous version of ${name} was restored.`,
        content: (
          <>
            <p className="flex items-center gap-2 font-medium text-warning-foreground">
              <TriangleAlert className="size-4 shrink-0" aria-hidden />
              Redeploy failed; the previous version was restored
            </p>
            <p className="text-muted-foreground">{name} runs the previous version again, in the state it was in before. Volume data is not rolled back.</p>
            <p className="text-muted-foreground">The new version was removed, with its logs; the progress above shows why it failed. The readiness below is the restored version&apos;s.</p>
            <Indicators event={outcome.event} events={events} />
            {openApp}
          </>
        ),
      };
    case "rollback-failed":
      return {
        ...common,
        tone: "destructive",
        content: (
          <>
            <div role="alert" className="space-y-1">
              <p className="flex items-center gap-2 font-medium text-destructive-foreground">
                <CircleX className="size-4 shrink-0" aria-hidden />
                The previous version was not restored
              </p>
              <p className="break-words">{outcome.message}</p>
              <p className="text-muted-foreground">Roll back now to restore the previous version of {name}.</p>
            </div>
            <RollbackPanel name={name} available inline />
          </>
        ),
      };
    case "unknown":
      return {
        ...common,
        tone: "warning",
        announce: "The outcome is unknown.",
        content: (
          <>
            <p className="flex flex-wrap items-center gap-2">
              <StatusIndicator domain="outcome" value="unknown" />
              <span>
                {canceled
                  ? `You canceled the redeploy. If the current version had already been replaced, Atlas rolls back to it.`
                  : "The stream ended without a result; the redeploy may or may not have completed."}
              </span>
            </p>
            {!canceled && outcome.requestError && <p className="text-muted-foreground">{outcome.requestError}</p>}
            <p className="text-muted-foreground">Check the current state of {name} before you retry.</p>
            {openApp}
          </>
        ),
      };
  }
}
