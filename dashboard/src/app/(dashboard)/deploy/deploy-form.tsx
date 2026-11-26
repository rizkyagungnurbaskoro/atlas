"use client";

import { Plus, Trash2 } from "lucide-react";
import Link from "next/link";
import { useState, type FormEvent } from "react";
import { StreamProgress, useStream } from "@/components/dashboard/stream-progress";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { buildSpec, emptyForm, type DeployForm } from "@/lib/deploy-form";

function Field({ id, label, error, hint, ...props }: { id: string; label: string; error?: string | undefined; hint?: string } & React.ComponentProps<"input">) {
  return (
    <div className="space-y-1.5">
      <Label htmlFor={id}>{label}</Label>
      <Input id={id} name={id} aria-invalid={!!error} aria-describedby={error ? `${id}-error` : undefined} {...props} />
      {error ? (
        <p id={`${id}-error`} className="text-xs text-destructive">
          {error}
        </p>
      ) : (
        hint && <p className="text-xs text-muted-foreground">{hint}</p>
      )}
    </div>
  );
}

export function DeployFormView() {
  const [form, setForm] = useState<DeployForm>(emptyForm);
  const [errors, setErrors] = useState<Partial<Record<string, string>>>({});
  const { run, running, start, cancel } = useStream();
  const set = (k: keyof DeployForm) => (e: React.ChangeEvent<HTMLInputElement>) => setForm({ ...form, [k]: e.target.value });

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    const built = buildSpec(form);
    if (!built.ok) {
      setErrors(built.errors);
      return;
    }
    setErrors({});
    // Environment values live only in this component's state; clear
    // them as soon as they have been sent.
    const spec = built.spec;
    setForm((f) => ({ ...f, env: f.env.map((r) => ({ key: r.key, value: "" })) }));
    await start("/api/deploy/stream", spec);
  }

  const succeeded = run?.outcome.state === "success";

  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <form onSubmit={onSubmit} className="space-y-6" noValidate data-testid="deploy-form">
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
            <p className="text-xs text-muted-foreground">Values are sent once and never shown again. Anyone with Docker access can read them.</p>
          </CardHeader>
          <CardContent className="space-y-2">
            {form.env.map((row, i) => (
              <div key={i} className="space-y-1">
                <div className="flex gap-2">
                  <Input
                    aria-label={`Variable ${i + 1} name`}
                    placeholder="KEY"
                    value={row.key}
                    autoComplete="off"
                    onChange={(e) => setForm({ ...form, env: form.env.map((r, j) => (j === i ? { ...r, key: e.target.value } : r)) })}
                  />
                  <Input
                    aria-label={`Variable ${i + 1} value`}
                    type="password"
                    placeholder="value"
                    value={row.value}
                    autoComplete="new-password"
                    onChange={(e) => setForm({ ...form, env: form.env.map((r, j) => (j === i ? { ...r, value: e.target.value } : r)) })}
                  />
                  <Button type="button" variant="ghost" size="sm" aria-label={`Remove variable ${i + 1}`} onClick={() => setForm({ ...form, env: form.env.filter((_, j) => j !== i) })}>
                    <Trash2 className="size-4" />
                  </Button>
                </div>
                {errors[`env.${i}`] && <p className="text-xs text-destructive">{errors[`env.${i}`]}</p>}
              </div>
            ))}
            <Button type="button" variant="outline" size="sm" onClick={() => setForm({ ...form, env: [...form.env, { key: "", value: "" }] })}>
              <Plus className="size-4" /> Add variable
            </Button>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Volumes</CardTitle>
          </CardHeader>
          <CardContent className="space-y-2">
            {form.volumes.map((v, i) => (
              <div key={i} className="space-y-1">
                <div className="flex items-center gap-2">
                  <Input aria-label={`Volume ${i + 1} name`} placeholder="volume name" value={v.name} onChange={(e) => setForm({ ...form, volumes: form.volumes.map((r, j) => (j === i ? { ...r, name: e.target.value } : r)) })} />
                  <Input aria-label={`Volume ${i + 1} path`} placeholder="/data" value={v.container_path} onChange={(e) => setForm({ ...form, volumes: form.volumes.map((r, j) => (j === i ? { ...r, container_path: e.target.value } : r)) })} />
                  <label className="flex items-center gap-1 text-xs whitespace-nowrap">
                    <input type="checkbox" checked={v.read_only} onChange={(e) => setForm({ ...form, volumes: form.volumes.map((r, j) => (j === i ? { ...r, read_only: e.target.checked } : r)) })} />
                    read-only
                  </label>
                  <Button type="button" variant="ghost" size="sm" aria-label={`Remove volume ${i + 1}`} onClick={() => setForm({ ...form, volumes: form.volumes.filter((_, j) => j !== i) })}>
                    <Trash2 className="size-4" />
                  </Button>
                </div>
                {errors[`volumes.${i}`] && <p className="text-xs text-destructive">{errors[`volumes.${i}`]}</p>}
              </div>
            ))}
            <Button type="button" variant="outline" size="sm" onClick={() => setForm({ ...form, volumes: [...form.volumes, { name: "", container_path: "", read_only: false }] })}>
              <Plus className="size-4" /> Add volume
            </Button>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Readiness check</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <Field id="readiness_path" label="HTTP path" placeholder="/healthz" value={form.readiness_path} onChange={set("readiness_path")} error={errors.readiness_path} hint="Empty: any HTTP response counts" />
            <Field id="readiness_timeout" label="Timeout (s)" inputMode="numeric" placeholder="30" value={form.readiness_timeout} onChange={set("readiness_timeout")} error={errors.readiness_timeout} />
          </CardContent>
        </Card>

        <Button type="submit" disabled={running}>
          {running ? "Deploying…" : "Deploy"}
        </Button>
      </form>

      <div className="space-y-3">
        <h2 className="text-sm font-medium text-muted-foreground">Progress</h2>
        {run ? <StreamProgress run={run} onCancel={cancel} cancelLabel="Cancel deploy" /> : <p className="text-sm text-muted-foreground">Submit the form to start.</p>}
        {succeeded && (
          <Link href={`/apps/${encodeURIComponent(form.name.trim())}`} className="text-sm underline underline-offset-4">
            Open {form.name.trim()}
          </Link>
        )}
      </div>
    </div>
  );
}
