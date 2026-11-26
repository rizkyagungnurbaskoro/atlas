"use client";

import { Plus, Trash2 } from "lucide-react";
import Link from "next/link";
import { useEffect, useRef, useState, type FormEvent } from "react";
import { describedBy, ErrorSummary, errorId, Field, FieldError, type SummaryItem } from "@/components/dashboard/field";
import { StreamTimeline } from "@/components/dashboard/stream-timeline";
import { useStream } from "@/components/dashboard/use-stream";
import { Button, buttonVariants } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { fieldForControllerMessage } from "@/lib/deploy-errors";
import { buildSpec, emptyForm, type DeployForm } from "@/lib/deploy-form";

type Errors = Partial<Record<string, string>>;

const LABELS: Record<string, string> = {
  name: "Name",
  image: "Image",
  host_port: "Host port",
  container_port: "Container port",
  memory_mb: "Memory (MiB)",
  cpus: "CPUs",
  readiness_path: "HTTP path",
  readiness_timeout: "Timeout (s)",
};

// Element id of the control an error key points at.
function controlId(key: string, form: DeployForm, message: string): string {
  const env = /^env\.(\d+)$/.exec(key);
  if (env) return /null byte|NUL/.test(message) ? `env-${env[1]}-value` : `env-${env[1]}-key`;
  const vol = /^volumes\.(\d+)$/.exec(key);
  if (vol) {
    const row = form.volumes[Number(vol[1])];
    const nameBad = /volume name/.test(message) || (row !== undefined && row.name.trim() === "");
    return nameBad ? `volume-${vol[1]}-name` : `volume-${vol[1]}-path`;
  }
  return key;
}

function labelFor(key: string): string {
  const env = /^env\.(\d+)$/.exec(key);
  if (env) return `Variable ${Number(env[1]) + 1}`;
  const vol = /^volumes\.(\d+)$/.exec(key);
  if (vol) return `Volume ${Number(vol[1]) + 1}`;
  return LABELS[key] ?? key;
}

const rowErrorId = (key: string) => errorId(key.replace(".", "-"));

interface Summary {
  title: string;
  items: SummaryItem[];
  envCleared: boolean;
}

export function DeployFormView() {
  const [form, setForm] = useState<DeployForm>(emptyForm);
  const [errors, setErrors] = useState<Errors>({});
  const [summary, setSummary] = useState<Summary | null>(null);
  const [focusSummary, setFocusSummary] = useState(0);
  const [submittedName, setSubmittedName] = useState("");
  const summaryRef = useRef<HTMLDivElement>(null);
  const { run, running, start, cancel, reset } = useStream();
  const set = (k: keyof DeployForm) => (e: React.ChangeEvent<HTMLInputElement>) => setForm({ ...form, [k]: e.target.value });

  useEffect(() => {
    if (focusSummary > 0) summaryRef.current?.focus();
  }, [focusSummary]);

  function showErrors(next: Errors, title: string, envCleared: boolean, current: DeployForm, extra: SummaryItem[] = []) {
    setErrors(next);
    const items: SummaryItem[] = Object.entries(next).map(([key, message]) => ({
      target: controlId(key, current, message ?? ""),
      label: labelFor(key),
      message: message ?? "",
    }));
    setSummary({ title, items: [...items, ...extra], envCleared });
    setFocusSummary((n) => n + 1);
  }

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    const built = buildSpec(form);
    if (!built.ok) {
      const n = Object.keys(built.errors).length;
      showErrors(built.errors, `Fix ${n} problem${n === 1 ? "" : "s"} to deploy`, false, form);
      return;
    }
    setErrors({});
    setSummary(null);
    // Environment values live only in this component's state; clear
    // them as soon as they have been sent. Keys and other fields stay.
    const spec = built.spec;
    const hadEnvValues = form.env.some((r) => r.value !== "");
    const cleared: DeployForm = { ...form, env: form.env.map((r) => ({ key: r.key, value: "" })) };
    setForm(cleared);
    setSubmittedName(spec.name);
    const final = await start("/api/deploy/stream", spec);
    if (final?.requestStatus === 400 && final.outcome.state === "error") {
      // A Controller validation message: show it at its field (docs/spec.md).
      const message = final.outcome.event.message;
      const key = fieldForControllerMessage(message, cleared);
      showErrors(key ? { [key]: message } : {}, "The controller refused the deployment", hadEnvValues, cleared, key ? [] : [{ target: null, label: "", message }]);
    }
  }

  const succeeded = run?.outcome.state === "success";

  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <form onSubmit={onSubmit} className="min-w-0 space-y-6" noValidate aria-label="Deploy an application" data-testid="deploy-form">
        {summary && (
          <ErrorSummary ref={summaryRef} title={summary.title} items={summary.items}>
            {summary.envCleared && <p className="mt-2 font-medium">Environment values were cleared; enter them again.</p>}
          </ErrorSummary>
        )}
        <Card>
          <CardHeader>
            <CardTitle>Application</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <Field id="name" label="Name" value={form.name} onChange={set("name")} error={errors.name} hint="Routed at <name>.localhost:8080" autoComplete="off" />
            <Field id="image" label="Image" value={form.image} onChange={set("image")} error={errors.image} placeholder="nginx:1.30-alpine" autoComplete="off" />
            <Field id="host_port" label="Host port" inputMode="numeric" value={form.host_port} onChange={set("host_port")} error={errors.host_port} hint="Published on 127.0.0.1 only" />
            <Field id="container_port" label="Container port" inputMode="numeric" value={form.container_port} onChange={set("container_port")} error={errors.container_port} />
            <Field id="memory_mb" label="Memory (MiB)" inputMode="numeric" value={form.memory_mb} onChange={set("memory_mb")} error={errors.memory_mb} />
            <Field id="cpus" label="CPUs" inputMode="decimal" value={form.cpus} onChange={set("cpus")} error={errors.cpus} />
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Environment</CardTitle>
            <p id="env-hint" className="text-xs text-muted-foreground">
              Values are sent once and never shown again. Anyone with Docker access can read them.
            </p>
          </CardHeader>
          <CardContent className="space-y-3">
            {form.env.map((row, i) => {
              const key = `env.${i}`;
              const err = errors[key];
              const errId = rowErrorId(key);
              const valueBad = !!err && /null byte|NUL/.test(err);
              return (
                <div key={i} className="space-y-1">
                  <div className="flex gap-2">
                    <Input
                      id={`env-${i}-key`}
                      aria-label={`Variable ${i + 1} name`}
                      placeholder="KEY"
                      value={row.key}
                      autoComplete="off"
                      aria-invalid={err && !valueBad ? true : undefined}
                      aria-describedby={describedBy(err && errId)}
                      onChange={(e) => setForm({ ...form, env: form.env.map((r, j) => (j === i ? { ...r, key: e.target.value } : r)) })}
                    />
                    <Input
                      id={`env-${i}-value`}
                      aria-label={`Variable ${i + 1} value`}
                      type="password"
                      placeholder="value"
                      value={row.value}
                      autoComplete="new-password"
                      aria-invalid={valueBad ? true : undefined}
                      aria-describedby={describedBy("env-hint", err && errId)}
                      onChange={(e) => setForm({ ...form, env: form.env.map((r, j) => (j === i ? { ...r, value: e.target.value } : r)) })}
                    />
                    <Button variant="ghost" size="icon" className="shrink-0" aria-label={`Remove variable ${i + 1}`} onClick={() => setForm({ ...form, env: form.env.filter((_, j) => j !== i) })}>
                      <Trash2 className="size-4" aria-hidden />
                    </Button>
                  </div>
                  {err && <FieldError id={errId}>{err}</FieldError>}
                </div>
              );
            })}
            <Button variant="outline" size="sm" onClick={() => setForm({ ...form, env: [...form.env, { key: "", value: "" }] })}>
              <Plus className="size-4" aria-hidden /> Add variable
            </Button>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Volumes</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3">
            {form.volumes.map((v, i) => {
              const key = `volumes.${i}`;
              const err = errors[key];
              const errId = rowErrorId(key);
              const target = err ? controlId(key, form, err) : null;
              return (
                <div key={i} className="space-y-1">
                  <div className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                    <Input
                      id={`volume-${i}-name`}
                      className="min-w-32 flex-1"
                      aria-label={`Volume ${i + 1} name`}
                      placeholder="volume name"
                      value={v.name}
                      aria-invalid={target === `volume-${i}-name` ? true : undefined}
                      aria-describedby={describedBy(err && errId)}
                      onChange={(e) => setForm({ ...form, volumes: form.volumes.map((r, j) => (j === i ? { ...r, name: e.target.value } : r)) })}
                    />
                    <Input
                      id={`volume-${i}-path`}
                      className="min-w-32 flex-1"
                      aria-label={`Volume ${i + 1} path`}
                      placeholder="/data"
                      value={v.container_path}
                      aria-invalid={target === `volume-${i}-path` ? true : undefined}
                      aria-describedby={describedBy(err && errId)}
                      onChange={(e) => setForm({ ...form, volumes: form.volumes.map((r, j) => (j === i ? { ...r, container_path: e.target.value } : r)) })}
                    />
                    <label className="flex min-h-9 items-center gap-1.5 text-xs whitespace-nowrap">
                      <input
                        type="checkbox"
                        className="size-4"
                        checked={v.read_only}
                        onChange={(e) => setForm({ ...form, volumes: form.volumes.map((r, j) => (j === i ? { ...r, read_only: e.target.checked } : r)) })}
                      />
                      read-only
                    </label>
                    <Button variant="ghost" size="icon" className="shrink-0" aria-label={`Remove volume ${i + 1}`} onClick={() => setForm({ ...form, volumes: form.volumes.filter((_, j) => j !== i) })}>
                      <Trash2 className="size-4" aria-hidden />
                    </Button>
                  </div>
                  {err && <FieldError id={errId}>{err}</FieldError>}
                </div>
              );
            })}
            <Button variant="outline" size="sm" onClick={() => setForm({ ...form, volumes: [...form.volumes, { name: "", container_path: "", read_only: false }] })}>
              <Plus className="size-4" aria-hidden /> Add volume
            </Button>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Readiness check</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <Field id="readiness_path" label="HTTP path" placeholder="/healthz" value={form.readiness_path} onChange={set("readiness_path")} error={errors.readiness_path} hint="Empty: any HTTP response counts" />
            <Field id="readiness_timeout" label="Timeout (s)" inputMode="numeric" placeholder="30" value={form.readiness_timeout} onChange={set("readiness_timeout")} error={errors.readiness_timeout} hint="0-120; empty or 0 uses 30" />
          </CardContent>
        </Card>

        <Button type="submit" disabled={running}>
          {running ? "Deploying…" : "Deploy"}
        </Button>
      </form>

      <div className="min-w-0 space-y-3">
        <h2 className="text-base font-medium">
          Progress
        </h2>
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
                      setForm(emptyForm());
                      setErrors({});
                      setSummary(null);
                      document.getElementById("name")?.focus();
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

