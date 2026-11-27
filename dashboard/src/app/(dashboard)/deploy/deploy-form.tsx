"use client";

import Link from "next/link";
import { useEffect, useRef, useState } from "react";
import { AppLink } from "@/components/dashboard/app-link";
import { SpecForm } from "@/components/dashboard/spec-form";
import type { AppAddressing } from "@/lib/appurl";
import { focusProgressOnSmallScreens, StagePreview, StreamTimeline } from "@/components/dashboard/stream-timeline";
import { useStream } from "@/components/dashboard/use-stream";
import { Button, buttonVariants } from "@/components/ui/button";
import { emptyForm } from "@/lib/deploy-form";

export function DeployFormView({ addressing }: { addressing: AppAddressing }) {
  const [submittedName, setSubmittedName] = useState("");
  // Changing the key remounts the form with empty values ("Deploy another").
  const [formKey, setFormKey] = useState(0);
  const { run, running, start, cancel, reset } = useStream();
  const succeeded = run?.outcome.state === "success";
  const progressHeading = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    if (formKey > 0) document.getElementById("name")?.focus();
  }, [formKey]);

  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <SpecForm
        key={formKey}
        initial={emptyForm()}
        verb="deploy"
        addressing={addressing}
        ariaLabel="Deploy an application"
        data-testid="deploy-form"
        submitLabel="Deploy"
        pendingLabel="Deploying…"
        running={running}
        onSubmit={(spec) => {
          setSubmittedName(spec.name);
          focusProgressOnSmallScreens(progressHeading.current);
          return start("/api/deploy/stream", spec);
        }}
      />

      <div className="min-w-0 space-y-3 lg:sticky lg:top-4 lg:self-start">
        <h2 ref={progressHeading} tabIndex={-1} className="text-sm font-semibold" data-testid="progress-heading">
          Progress
        </h2>
        {run ? (
          <StreamTimeline
            run={run}
            name={submittedName}
            onCancel={cancel}
            cancelLabel="Cancel deploy"
            successActions={
              succeeded && (
                <div className="flex flex-wrap items-center gap-2 pt-1">
                  <AppLink name={submittedName} addressing={addressing} />
                  <Link href={`/apps/${encodeURIComponent(submittedName)}`} className={buttonVariants({ size: "sm" })}>
                    Open {submittedName}
                  </Link>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() => {
                      reset();
                      setFormKey((k) => k + 1);
                    }}
                  >
                    Deploy another
                  </Button>
                </div>
              )
            }
          />
        ) : (
          <StagePreview kind="deploy" />
        )}
      </div>
    </div>
  );
}
