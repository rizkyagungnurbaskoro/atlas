# Atlas dashboard design system

Professional developer tool for one operator: clean, fast, precise, trustworthy. Show only data the Controller returns ([api.md](../api.md)); no invented metrics, charts or uptime. No decorative motion. Built on the existing Tailwind v4 + shadcn-style primitives and `lucide-react`; no new runtime dependencies. Audit findings that motivate this: [ux-audit.md](ux-audit.md).

## Tokens

### Color roles (`app/globals.css`)

Neutral roles stay as they are (`background`, `foreground`, `card`, `muted`, `muted-foreground`, `border`, `input`, `primary`, `secondary`). Status roles get a **fill** (backgrounds, borders, dots) and a **foreground** (text and icons, ≥4.5:1 on `background` and on its own 12% tint). Values are starting points; CI axe checks are the authority.

| Role | Light fill / foreground | Dark fill / foreground | Use |
|---|---|---|---|
| `success` | `oklch(0.62 0.15 150)` / `oklch(0.45 0.12 150)` | `oklch(0.55 0.13 150)` / `oklch(0.80 0.14 150)` | running, ready, synced |
| `warning` | `oklch(0.78 0.15 75)` / `oklch(0.48 0.11 65)` | `oklch(0.62 0.13 75)` / `oklch(0.84 0.13 80)` | needs attention, degraded, stale |
| `destructive` | `oklch(0.58 0.22 27)` / `oklch(0.48 0.19 27)` | `oklch(0.60 0.19 22)` / `oklch(0.76 0.15 22)` | failed, dead, destructive actions |
| `info` | `oklch(0.60 0.14 250)` / `oklch(0.47 0.13 250)` | `oklch(0.58 0.13 250)` / `oklch(0.80 0.10 250)` | in progress, transitional |
| `neutral` | `muted` / `muted-foreground` | same | stopped, unchanged, not applicable |

- `--ring`: `oklch(0.45 0 0)` light, `oklch(0.75 0 0)` dark (≥3:1 against both background and card).
- `:root { color-scheme: light dark; }`. Theme follows `prefers-color-scheme`; no toggle in v0.2.0.
- Color is never the only signal: every status has an icon **and** a text label.

### Status mapping (StatusIndicator)

Icons are lucide names; all decorative (`aria-hidden`), the label carries meaning.

| Domain | Value(s) from API | Label | Role | Icon |
|---|---|---|---|---|
| Container state | `running` | running | success | `CircleCheck` |
| | `exited` (exit 0 or unknown), `created` | stopped | neutral | `CircleStop` |
| | `exited` with `exit_code ≠ 0` (inspect only) | exited (code N) | destructive | `CircleX` |
| | `dead` | dead | destructive | `CircleX` |
| | `restarting`, `removing`, `paused` | restarting / removing / paused | info | `LoaderCircle` (static, no spin) |
| | anything else | the raw value | neutral | `CircleHelp` |
| Health (inspect, optional) | `healthy` / `starting` / `unhealthy` / absent | same / — | success / info / destructive / none | `HeartPulse` / `LoaderCircle` / `HeartCrack` |
| Readiness | `ready` | ready | success | `CircleCheck` |
| | `not_ready` | not ready · `<short reason>` (polish-v0.2.1.md P2-2; unknown reasons verbatim) | warning | `TriangleAlert` |
| | `unknown` | readiness unknown (· `<short reason>`) | neutral | `CircleHelp` |
| Proxy sync (per operation) | `synced` | routes synced | success | `CircleCheck` |
| | `unchanged` | routes unchanged | neutral | `Check` |
| | `deferred` | sync deferred, retrying | warning | `Clock` |
| | `failed` | sync failed, retrying | destructive | `CircleX` |
| | `unavailable` | sync unavailable | warning | `Unplug` |
| Proxy status (global) | `last_attempt = null` / `consecutive_failures > 0` / else | pending first sync / per error class (polish-v0.2.1.md P1-2) / in sync | neutral / destructive, or warning for `timeout` and `sync_failed` below 3 failures / success | `Clock` / `CircleX` or `TriangleAlert` / `CircleCheck` |
| Previous version | name ends `_previous` | previous version | warning | `History` |
| Controller | `/health` ok / not | online / unreachable | success / destructive | `CircleCheck` / `CircleX` |
| Outcome | unknown (no final event, network error, 504) | outcome unknown | warning | `CircleHelp` |

Readiness is only returned by operations (deploy, start, restart, redeploy, rollback); it is not in list or inspect. Show it as "Readiness at last action" with the time of that action in this tab, never as a persistent app property. A persistent readiness field needs an API change (Lead/architect).

### Typography

System stacks only (CSP is `'self'`; no web fonts). Sans: `ui-sans-serif, system-ui, sans-serif`; mono: `ui-monospace, SFMono-Regular, Menlo, monospace`.

| Token | Size / line | Weight | Use |
|---|---|---|---|
| `text-xs` | 12/16 | 400–500 | badges, hints, field errors, timestamps |
| `text-sm` | 14/20 | 400 | body, tables, forms (default) |
| `text-base` | 16/24 | 500 | card titles that are headings of content |
| `text-xl` | 20/28 | 600 | page `h1` |
| `text-3xl` | 30/36 | 600 | overview counts only, `tabular-nums` |
| mono `text-xs` | 12/18 | 400 | IDs, images, logs, stream lines |

One `h1` per page; sections `h2`; no skipped levels. Numbers, IDs and times use `tabular-nums`.

### Spacing, radii, elevation, layout

- Spacing on a 4px grid: `1` 4, `2` 8, `3` 12, `4` 16, `6` 24, `8` 32. Within a component 8–12; between components 16; between page sections 24. Card padding 20 (`p-5`), 16 below `sm`.
- Radii: `sm` 6px (badges, inputs inside groups), `md` 8px (buttons, inputs), `lg` 10px (cards, dialogs).
- Elevation: borders only. `shadow-sm` is removed from Card; only `<dialog>` uses `shadow-lg` plus a backdrop `bg-black/40`.
- Layout: `max-w-6xl`, gutters `px-4 sm:px-6`. Breakpoints: `sm` 640, `md` 768, `lg` 1024. Must work at 360px width and at 200% zoom without horizontal page scroll (tables and logs may scroll internally).
- Header: brand, three nav items (Overview, Applications, Deploy), Sign out. No sidebar, no nesting beyond app detail.

## Components

### Existing primitives (keep, adjust)

| Component | Change |
|---|---|
| `Button` | variants as is; focus ring per tokens; `destructive` text uses `destructive-foreground` contrast check; min target 32px (`sm`), 36px default; icon-only requires `aria-label` |
| `Badge` | text uses `*-foreground` tokens; used only via StatusIndicator for status |
| `Alert` | default `role="status"`; `role="alert"` only for `destructive`; optional `title`, `action` |
| `Card` | drop `shadow-sm`; `CardTitle` renders `h2` with visible text |
| `Input`, `Label` | via Field only in forms |
| `Table` | add `caption` (sr-only allowed); below `md` callers render a list instead |

### Atlas patterns

- **PageHeader** `{title, status?, actions?, updatedAt?}`: `h1`, status row of StatusIndicators, actions right-aligned (wrap under the title below `sm`), "Updated 8s ago" (`<time datetime>`). Always renders the `h1`, even on error.
- **StatusIndicator** `{domain, value, reason?, size}`: icon + label from the mapping table; `size=sm` is a badge, `size=md` a line with optional reason. Exposes `data-status=<role>` for tests.
- **KeyValueList** `{items: {label, value, mono?, copy?}[]}`: `<dl>` two columns from `sm`, stacked below; empty values render "—" with `aria-label="none"`; `copy` adds a copy button with polite status.
- **EmptyState** `{title, body, action?}`: e.g. "No applications yet" / "Deploy your first app; it will be routed at `<name>.localhost:8080`." / [Deploy application].
- **ErrorState** `{title, cause, next, onRetry?}`: title says what failed, `cause` is the Controller or BFF message verbatim, `next` is one instruction (from `controller-error.tsx` hints), Retry re-runs the fetch (`router.refresh()` or `reset()`), keeps focus on Retry, shows pending text "Retrying…".
- **ConfirmAction** `{level, verb, target, consequence, onConfirm}`: see Interaction patterns.
- **StreamTimeline** `{run, kind: deploy|redeploy, onCancel}`: one row per stage in the API order (`deployment`, `image`, `volume`, `container`, `readiness`, `proxy`; redeploy adds `redeploy` and `rollback`, rollback only shown once it appears). Each row: stage label, state (pending, active, done, failed, skipped), latest message; expandable to all messages of that stage (consecutive image pull lines collapsed to the latest). Final outcome block above the timeline with StatusIndicators for readiness and proxy and one next step. Raw event list available behind "Show raw events".
- **LogViewer** `{name}`: toolbar (Follow on/off, Wrap, Timestamps, Pause, Copy, "Updated Xs ago"); `<pre tabindex="0" aria-label="Logs for <name>">`; follow turns off when the user scrolls up and a "Jump to latest" button appears; timestamps dimmed in their own span; never `aria-live`.
- **Field** `{id, label, hint?, error?, required?}`: visible label, `aria-describedby` = hint id + error id, `aria-invalid` when error, error text prefixed with a `CircleAlert` icon. Row fields (env, volumes) use the same contract. Forms add an **ErrorSummary** (`role="alert"`, focused on submit failure, links to fields).

## Interaction patterns

### Destructive confirmation levels

| Level | When | Behavior |
|---|---|---|
| none | non-disruptive: start, deploy, sign out, pause logs | act immediately |
| inline | brief interruption, reversible: restart, cancel deploy | second click on an inline "Restart hello? It stops serving for a few seconds. [Restart hello] [Keep running]"; Esc or Keep returns focus to trigger |
| typed-name | interrupts service or removes state: stop, delete, delete `_previous`, manual rollback, cancel redeploy | native `<dialog>` via `showModal()`; title "Stop hello?"; consequence text; `<form>` with visible label "Type hello to confirm"; submit "Stop hello" (destructive) disabled until exact match; Enter submits when enabled; Esc/Cancel close and return focus to trigger |

Copy states the consequence and what is kept: "Delete hello. The container is removed; volumes are kept." For `_previous`: "...You can no longer roll back to it."

### Async action feedback

- Trigger shows pending text ("Stopping…"), all actions of that app disabled; no spinners >1 per view.
- Success: `role="status"` "Stopped hello" plus proxy/readiness StatusIndicators when not ideal.
- Controller error: `role="alert"` with the message verbatim and one next step; `409 Application operation in progress` → "Another operation is running for hello. Wait for it to finish, then retry."
- Focus: stays on the trigger if it still exists; otherwise moves to the result message (`tabindex=-1`).

### Polling and staleness

- Pages refresh every 10s, logs every 5s, only while visible and active (ADR-0012 §6, unchanged).
- PageHeader shows "Updated Xs ago" (ticks every 5s, not announced). Idle or hidden: "Updates paused while you are away" (neutral). Data older than 3 intervals or last refresh failed: warning "Data may be out of date: last updated 14:02:10" with Retry.

### Unknown outcome

Network error after send, `504`, or a stream without a final event: never claim success or failure. Show warning StatusIndicator "outcome unknown", what was attempted, refresh data immediately, and show the current state with its time. Retrying a destructive action requires the confirmation again.

## Accessibility rules (WCAG 2.2 AA)

- Skip link first; `<main id="main" tabindex="-1">`; `aria-current="page"` on active nav; page titles `<page> · Atlas`.
- Everything operable by keyboard in visual order; no positive `tabindex`; visible focus ring ≥3:1.
- Text ≥4.5:1, icons and borders that convey state ≥3:1, both schemes.
- Live regions: one polite region per stream (stage changes and final outcome); action results via status/alert; logs and polling never announced.
- Motion: only `motion-safe:` spin on the single active indicator; no transitions on status changes.
- Targets ≥24×24 CSS px (2.5.8); forms usable at 200% zoom; no information only on hover.

### Testing (Playwright)

axe requires `@axe-core/playwright` as a dev dependency (Lead decision). Every page runs an axe scan with tags `wcag2a, wcag2aa, wcag22aa` in light and dark (`colorScheme`) and must report 0 violations.

## Acceptance criteria per pattern

- **Navigation**: Tab from page load focuses "Skip to content"; Enter moves focus to `main`. The current nav link has `aria-current="page"`. `document.title` matches `/^Applications · Atlas$/`.
- **StatusIndicator**: each mapped value renders its label text and `data-status`; no status element relies on color alone (label present).
- **ConfirmAction typed-name**: clicking Stop opens `role="dialog"` with accessible name "Stop hello?"; focus is in the input; submit disabled until "hello" typed; Enter submits; Esc closes and focus returns to the Stop button; no request is sent on cancel (route mock asserts 0 calls).
- **ConfirmAction inline**: Restart needs two activations; Esc cancels with focus on Restart.
- **Async feedback**: after Stop, `getByRole('status')` contains "Stopped hello"; a mocked network failure after send shows "outcome unknown" and triggers a refresh, never "failed".
- **Field / ErrorSummary**: submitting an empty deploy form focuses the summary (`role="alert"`) with links; each invalid input has `aria-invalid="true"` and `aria-describedby` including its error id; a mocked Controller `400 host port must be between 1 and 65535` marks `host_port` invalid.
- **StreamTimeline**: during a mocked stream the polite region announces "Image: done", "Container: active"; final success with `not_ready` shows a warning readiness indicator; a stream ending without a final event shows "outcome unknown" and a link to Applications.
- **LogViewer**: scrolling up stops auto-scroll after the next poll; "Jump to latest" restores it; log container is focusable and not inside an `aria-live` region.
- **Loading/Error**: a delayed `/api/apps` shows a skeleton with `aria-busy="true"`; a Controller `502` renders ErrorState with Retry; Retry keeps focus and re-requests.
- **Session expiry**: a `401` on an action navigates to `/login?reason=expired&next=/apps/hello`; after sign-in the browser lands on `/apps/hello`.

## D3 patterns (redeploy, rollback, readiness, proxy)

No new components; D3 composes the ones above.

- **Redeploy** (`Redeploy` action on app detail → `/apps/{name}/redeploy`): Field form like Deploy, name fixed, image prefilled from inspect; ports, limits, volumes and env must be re-entered (inspect does not return them; env never returned). Note shown: "Environment values are not stored; enter all of them again." Progress uses StreamTimeline `kind=redeploy`; Cancel is typed-name level because a canceled redeploy rolls back. Outcomes:
  - `success` → success block "Redeployed hello", readiness + proxy indicators; if the stream had `Warning: previous version kept…`, warning with a link to `hello_previous`.
  - `error`, no `rollback` → "Redeploy failed; nothing changed." with the message.
  - `error`, `rollback: restored` → warning "Redeploy failed; the previous version was restored" with its readiness; timeline shows the `rollback` stage as done.
  - `error`, `rollback: failed` → destructive "The previous version was not restored" with a primary **Roll back hello** ConfirmAction (typed-name) in place; no CLI command as the only path.
  - `503` before stream → ErrorState "Controller is shutting down; retry after it restarts".
- **Manual rollback**: offered when the list contains `hello_previous` — banner on `hello` and `hello_previous` detail pages, and in a notices area above the apps list (the `_previous` row keeps an "Incomplete redeploy. Open hello" link; the notice survives the refresh that removes the row). ConfirmAction typed-name "Roll back hello?" consequence "Removes the current hello container if it is a newer Atlas version, then restores the previous version. Volumes are kept." Result `rolled_back` → status "Rolled back hello" + readiness/proxy indicators; `404 No previous version…` → neutral "Nothing to roll back"; the `409 …resolve it manually` messages → ErrorState with the message verbatim and "Resolve it on the host with the Docker CLI; Atlas changed nothing."
- **Readiness**: StatusIndicator `readiness` in every operation result and stream outcome; on app detail as "Readiness at last action" only when this tab performed one.
- **Proxy**: StatusIndicator `proxy sync` in every operation result; global ProxyCard uses the proxy status mapping and links "degraded" to its error text.

D3 acceptance: rollback dialog keyboard flow identical to Stop; mocked `rollback: restored` stream shows the warning outcome and the `rollback` stage done; mocked `rollback: failed` focuses the outcome and exposes a "Roll back hello" button; axe clean on the redeploy page in both schemes.

## v0.2.1 identity

The changes this motivates are in [polish-v0.2.1.md](polish-v0.2.1.md). The identity should feel calm and exact, and should look like Atlas's own product, not a template or another company's brand. Status tokens above are unchanged; re-verify them on the new surfaces.

**Mark and wordmark.** The "horizon" mark is inline SVG: no files, no fonts, and it uses `currentColor` so it works in forced colors. It is an apex standing on a line, for something carried on a base.

```html
<svg data-atlas-mark viewBox="0 0 20 20" width="20" height="20" aria-hidden="true" fill="none" stroke="currentColor" stroke-width="2">
  <path d="M3.5 15 10 4.5 16.5 15" stroke-linejoin="miter" stroke-linecap="square"/><path d="M2 17.5h16"/>
</svg>
```

- **Header:** the mark in `text-accent`, then the text `atlas` (lowercase, as the CLI is typed) at 15px, weight 600, tracking -0.02em, in `text-foreground`, with an 8px gap. The link's accessible name is the visible text.
- **Login:** the mark at 32px.
- **Never:** do not stretch it, outline it, use a gradient, or put the wordmark in another typeface.

**Accent and surfaces** (`app/globals.css`). The accent is a role like the status colors: a **fill**, a text-safe **foreground**, and a **contrast** color for text on the fill.

| Token | Light | Dark | Notes |
|---|---|---|---|
| `--accent` | `oklch(0.50 0.095 200)` | `oklch(0.72 0.105 200)` | Mark, primary button fill, active nav underline, toggle-on border. White on it ≈6:1; dark text on dark-mode fill ≈7.7:1 |
| `--accent-foreground` | `oklch(0.46 0.09 205)` | `oklch(0.78 0.10 200)` | Accent text and links. ≈6.8:1 on card, ≥6:1 on `accent/12` |
| `--accent-contrast` | `oklch(0.99 0 0)` | `oklch(0.17 0.02 220)` | Text on `--accent` |
| `--primary` / `--primary-foreground` | `var(--accent)` / `var(--accent-contrast)` | same | Only one primary button per view |
| `--ring` | `var(--accent)` | `var(--accent)` | ≥3:1 on background and card in both schemes |
| `--background` | `oklch(0.985 0.003 240)` | `oklch(0.165 0.008 245)` | Page |
| `--card` | `oklch(1 0 0)` | `oklch(0.20 0.01 245)` | Surfaces sit above the page; header uses `card` |
| `--muted` / `--secondary` | `oklch(0.96 0.005 240)` / `oklch(0.955 0.006 240)` | `oklch(0.255 0.012 245)` / `oklch(0.27 0.012 245)` | |
| `--border` | `oklch(0.91 0.007 240)` | `oklch(0.30 0.012 245)` | Opaque in dark (replaces 12% white) |
| `--input` | `oklch(0.64 0.012 245)` | `oklch(0.52 0.015 245)` | ≥3:1 against card |
| `--foreground` | `oklch(0.21 0.015 250)` | `oklch(0.965 0.004 245)` | |
| `--muted-foreground` | `oklch(0.47 0.015 250)` | `oklch(0.72 0.014 245)` | ≥6:1 on card, page and muted |

Accent is not a status. Never use it for success or info. Links are `text-accent-foreground` with an underline.

**Type.** Use system stacks only (no `@font-face`; CSP is unchanged).
- Sans: `ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif`.
- Mono: `ui-monospace, "SF Mono", SFMono-Regular, "Cascadia Mono", Menlo, Consolas, "Liberation Mono", monospace`.

Identifiers are always mono: app names in lists and the detail `h1`, images, container IDs, hostnames, ports and commands. Card titles are `text-sm font-semibold`; `h1` is `text-xl font-semibold tracking-tight`; `text-3xl` is retired.

**Density and surface.**
- `--radius: 0.375rem`, so sm 4, md 6, lg 8.
- The header is `h-12` with a 2px `border-t-accent` ("horizon line") and a bottom border.
- Card padding is `p-4`. Table rows are 40px. Section gap stays 24px.
- No shadows and no gradients. Motion is unchanged.
- Toggles: on shows the `Check` icon, `bg-accent/12` and `border-accent`; off has no icon and muted text.
