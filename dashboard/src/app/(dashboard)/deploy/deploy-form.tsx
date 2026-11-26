"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { SpecForm } from "@/components/dashboard/spec-form";
import { StreamTimeline } from "@/components/dashboard/stream-timeline";
import { useStream } from "@/components/dashboard/use-stream";
import { Button, buttonVariants } from "@/components/ui/button";
import { emptyForm } from "@/lib/deploy-form";

export function DeployFormView() {
  const [submittedName, setSubmittedName] = useState("");
  // Changing the key remounts the form with empty values ("Deploy another").
  const [formKey, setFormKey] = useState(0);
  const { run, running, start, cancel, reset } = useStream();
  const succeeded = run?.outcome.state === "success";

  useEffect(() => {
    if (formKey > 0) document.getElementById("name")?.focus();
  }, [formKey]);

  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <SpecForm
        key={formKey}
        initial={emptyForm()}
        verb="deploy"
        ariaLabel="Deploy an application"
        data-testid="deploy-form"
        submitLabel="Deploy"
        pendingLabel="Deploying…"
        running={running}
        onSubmit={(spec) => {
          setSubmittedName(spec.name);
          return start("/api/deploy/stream", spec);
        }}
      />

      <div className="min-w-0 space-y-3">
        <h2 className="text-base font-medium">Progress</h2>
        {run ? (
          <StreamTimeline
            run={run}
            onCancel={cancel}
            cancelLabel="Cancel deploy"
            successActions={
              succeeded && (
                <div className="flex flex-wrap gap-2 pt-1">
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
          <p className="text-sm text-muted-foreground">Submit the form to start.</p>
        )}
      </div>
    </div>
  );
}
