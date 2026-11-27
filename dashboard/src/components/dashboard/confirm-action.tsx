"use client";

import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";

export interface ConfirmActionProps {
  /**
   * inline: a second click on an inline prompt (brief, reversible).
   * typed: a modal <dialog> that needs the target name typed in.
   */
  level: "inline" | "typed";
  /** Verb on the trigger and submit: "Stop" -> "Stop hello". */
  verb: string;
  /** The app name; also the text to type for level "typed". */
  target: string;
  /** What happens and what is kept. */
  consequence: ReactNode;
  /** Trigger text when it differs from the verb ("Roll back hello"). */
  triggerLabel?: string;
  /** Cancel label for the inline level ("Keep running"). */
  cancelLabel?: string;
  icon?: ReactNode;
  disabled?: boolean;
  pending?: boolean;
  pendingLabel?: string;
  triggerVariant?: "outline" | "secondary" | "destructive" | "destructive-outline" | "default";
  onConfirm: () => void;
}

/**
 * The trigger button and its confirmation (design-system.md, Destructive
 * confirmation levels). Cancel and Esc return focus to the trigger; no
 * request is made unless the operator confirms.
 */
export function ConfirmAction({
  level,
  verb,
  target,
  consequence,
  triggerLabel,
  cancelLabel = "Cancel",
  icon,
  disabled,
  pending,
  pendingLabel,
  triggerVariant = "outline",
  onConfirm,
}: ConfirmActionProps) {
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const trigger = useRef<HTMLButtonElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  const confirmBtn = useRef<HTMLButtonElement>(null);
  const uid = useId();
  const titleId = `${uid}-title`;
  const descId = `${uid}-desc`;
  const inputId = `${uid}-input`;

  useEffect(() => {
    if (!open) return;
    if (level === "typed") {
      const d = dialog.current;
      if (d && !d.open) d.showModal();
    } else {
      confirmBtn.current?.focus();
    }
  }, [open, level]);

  function close() {
    setOpen(false);
    setTyped("");
    if (dialog.current?.open) dialog.current.close();
    trigger.current?.focus();
  }

  function confirm() {
    setOpen(false);
    setTyped("");
    if (dialog.current?.open) dialog.current.close();
    trigger.current?.focus();
    onConfirm();
  }

  const triggerButton = (
    <Button
      ref={trigger}
      variant={triggerVariant}
      size="sm"
      disabled={disabled}
      aria-haspopup={level === "typed" ? "dialog" : undefined}
      aria-expanded={level === "inline" ? open : undefined}
      onClick={() => (open && level === "inline" ? close() : setOpen(true))}
    >
      {icon}
      {pending ? (pendingLabel ?? `${verb}…`) : (triggerLabel ?? verb)}
    </Button>
  );

  if (level === "inline") {
    return (
      <>
        {triggerButton}
        {open && (
          <div
            role="group"
            aria-labelledby={titleId}
            className="flex w-full basis-full flex-wrap items-center gap-2 rounded-md border px-3 py-2 text-sm"
            data-testid="confirm-inline"
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.preventDefault();
                close();
              }
            }}
          >
            <p id={titleId} className="min-w-0 flex-1 basis-56">
              {verb} {target}? {consequence}
            </p>
            <Button ref={confirmBtn} variant="secondary" size="sm" onClick={confirm}>
              {verb} {target}
            </Button>
            <Button variant="ghost" size="sm" onClick={close}>
              {cancelLabel}
            </Button>
          </div>
        )}
      </>
    );
  }

  const matches = typed === target;
  return (
    <>
      {triggerButton}
      {open && (
        <dialog
          ref={dialog}
          aria-labelledby={titleId}
          aria-describedby={descId}
          className={cn(
            "m-auto w-[calc(100%-2rem)] max-w-md rounded-lg border bg-card p-0 text-card-foreground shadow-lg backdrop:bg-black/40",
          )}
          data-testid="confirm-panel"
          onCancel={(e) => {
            // Esc: close through our own path so focus returns to the trigger.
            e.preventDefault();
            close();
          }}
        >
          <form
            className="space-y-4 p-5"
            onSubmit={(e) => {
              e.preventDefault();
              if (matches) confirm();
            }}
          >
            <h2 id={titleId} className="text-base font-semibold">
              {verb} {target}?
            </h2>
            <p id={descId} className="text-sm text-muted-foreground">
              {consequence}
            </p>
            <div className="space-y-1.5">
              <Label htmlFor={inputId}>
                Type <span className="font-mono">{target}</span> to confirm
              </Label>
              <Input
                id={inputId}
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                autoComplete="off"
                autoCapitalize="off"
                spellCheck={false}
                aria-describedby={descId}
                autoFocus
              />
            </div>
            <div className="flex flex-wrap justify-end gap-2">
              <Button variant="ghost" size="sm" onClick={close}>
                Cancel
              </Button>
              <Button type="submit" variant="destructive" size="sm" disabled={!matches}>
                {verb} {target}
              </Button>
            </div>
          </form>
        </dialog>
      )}
    </>
  );
}
