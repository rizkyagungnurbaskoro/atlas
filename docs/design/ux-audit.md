# Dashboard UX audit (D1 + D2)

- Scope: `dashboard/src/app/**`, `dashboard/src/components/**`, `globals.css` on `feat/dashboard-d2`.
- Constraints: [ADR-0012](../adr/0012-web-dashboard.md), [api.md](../api.md) data only, owner direction (2026-11-26).
- Patterns (StatusIndicator, ConfirmAction, ...) are in [design-system.md](design-system.md). Paths are relative to `dashboard/src/`; contrast ratios are OKLCH estimates, confirm with axe.
- Priority: **P1** blocks a task or is unsafe, **P2** slows or confuses, **P3** polish.

## P1

**1. Success and warning text fails WCAG AA contrast.** `app/globals.css:19-20`, `components/ui/badge.tsx:9-10`, `app/(dashboard)/page.tsx:64`, `components/dashboard/stream-progress.tsx:105`.
`--success` (L 0.6) as text on white is about 3.5:1, less on `bg-success/15`. `--warning` (L 0.75) as text (`text-warning`, the previous-version line) is about 2:1.
Fix: split each status color into a fill token and a text-safe `*-foreground` token (design-system.md, Color). Use only `*-foreground` for text and icons. Never put `text-warning` on the background.

**2. Focus indicator is too faint.** `components/ui/button.tsx:6`, `components/ui/input.tsx:8`. `--ring` (L 0.708) on white is about 2:1, below the 3:1 non-text minimum (WCAG 1.4.11, 2.4.7). Links have no focus style of their own.
Fix: set `--ring` to L 0.45 in light and L 0.75 in dark, and use `ring-2 ring-offset-2 ring-offset-background`. Add one global `:focus-visible` rule for `a`, `summary` and native checkboxes.

**3. Deleting a `_previous` version does not say it removes the rollback target.** `components/dashboard/app-actions.tsx:92`, `app/(dashboard)/apps/[id]/page.tsx:36-41`.
The detail page for `hello_previous` looks like any other app. Delete says "Volumes are kept". Start is offered and will be refused with the 409 two-versions message (api.md, Error mapping).
Fix:
- On a `*_previous` page, show a warning banner: "Previous version of `hello`, kept by an incomplete redeploy."
- Hide Start when `hello` exists.
- Delete copy: "Delete the previous version of hello. You can no longer roll back to it. Volumes are kept." Confirm by typing the name.

**4. A lifecycle action with an unknown outcome is reported as a failure.** `components/dashboard/app-actions.tsx:59-60`. A network error or `504` after the request was sent says "unreachable", although the Controller may have stopped or deleted the app. The operator may retry a destructive action.
Fix: treat a thrown fetch error and `504` as **outcome unknown**:
- Show a warning StatusIndicator: "The result of Stop is unknown. Current state:" followed by the refreshed state.
- Refresh the app at once.
- Never show "Failed" unless the Controller returned an error body.

**5. The confirmation panel loses focus and is not a form.** `components/dashboard/app-actions.tsx:89-103`. Cancel and completion unmount the panel, so focus drops to `<body>`. Esc does nothing and Enter does not submit. The instruction text is not tied to the input (only `aria-label`), and the trigger has no `aria-expanded`.

Fix: use ConfirmAction (typed-name level) on a native `<dialog>`: focus is trapped, Esc closes it, and focus returns to the trigger. If the trigger is gone after success, focus moves to the result status. Put the field in a `<form>` with a visible label and `aria-describedby` pointing at the consequence text. The submit label names the target: "Stop hello".

**6. Controller validation errors show up far from the form.** `components/dashboard/stream-progress.tsx:60-68`, `app/(dashboard)/deploy/deploy-form.tsx:150`.
A `400` such as `host port must be between 1 and 65535` appears only in the Progress column. On mobile that column sits below a long form, so nothing seems to happen. Environment values have already been cleared (`deploy-form.tsx:46`), so the operator must re-enter them without being told.
Fix:
- Show an error summary at the top of the form (`role="alert"`, then focus it), with a link to each field.
- Map each known Controller message to its field by prefix, using the table in `docs/spec.md` (`invalid application name` → name, `Docker image` → image, `host port` → host_port, `invalid environment variable name: "<key>"` → that env row, and so on). Other messages appear only in the summary.
- Add the line "Environment values were cleared; enter them again."

**7. Client-side validation failures are silent for keyboard and screen-reader users.** `app/(dashboard)/deploy/deploy-form.tsx:38-40, 97, 124`. No focus moves and no summary appears. Env and volume row errors have no `id`; their inputs have no `aria-invalid` or `aria-describedby`. Hints are linked only while no error shows (`:17`).

Fix: use the same error summary as item 6. Use the Field pattern for row inputs: `aria-describedby` = hint + error, and `aria-invalid` on the offending input.

## P2

**8. No loading or error boundaries.** There is no `loading.tsx` or `error.tsx` under `app/(dashboard)`. `GET /apps` may take up to 5 minutes (api.md), and during navigation the old page stays on screen with no feedback. A thrown render error shows the Next.js default.
Fix:
- Add `(dashboard)/loading.tsx` and `apps/[id]/loading.tsx`: skeletons in the final layout, with `aria-busy="true"` and the text "Loading applications…".
- Add `(dashboard)/error.tsx`: ErrorState with Retry (`reset()`).

**9. Session expiry drops context.** `lib/client/api.ts:39-43`, `lib/server/auth.ts:20`, `app/login/login-form.tsx:30`. The redirect goes to a bare `/login`, and after sign-in the operator always lands on `/`.
Fix:
- Redirect to `/login?reason=expired&next=<same-origin path>`. ADR-0012 §13 already requires same-origin relative paths only.
- Show "Your session ended after 30 minutes of inactivity. Sign in to continue."
- After sign-in, go to `next`.
- Deploy form values are lost. Say so; never persist them.

**10. Navigation has no active state, skip link or page titles.** `app/(dashboard)/layout.tsx:16-26`, `app/layout.tsx:8`.
Fix:
- Add `aria-current="page"` on the active item, styled with foreground color and an underline.
- Add "Skip to content" as the first focusable element, targeting `<main id="main" tabindex="-1">`.
- Give each page a title such as `Applications · Atlas` or `hello · Atlas` (WCAG 2.4.2). The route announcer uses it.

**11. The header overflows at 360px.** `app/(dashboard)/layout.tsx:12`. The brand, three links and "Sign out" sit on one `h-14` row with `gap-6`.
Fix: below `sm`, Sign out becomes an icon button with `aria-label="Sign out"`, the nav gap drops to `gap-3`, and the row may wrap to a second line. No hamburger menu: there are only three items.

**12. A stopped app looks like a failure.** `lib/format.ts:20-22`. `exited` is red even after a deliberate Stop.
Fix: StatusIndicator "stopped" is neutral. It turns destructive only for `dead`, or for `exited` with `exit_code ≠ 0` (inspect only), labeled "exited (code 1)".

**13. The apps table on mobile.** `app/(dashboard)/apps/page.tsx:28-65`. Five columns scroll sideways, and the 12-character ID and image push State off-screen.
Fix:
- Below `md`, render each app as a list item: name (link), StatusIndicator, image on the second line.
- From `md` up, keep the table, but put State second and add a `<caption class="sr-only">`.

**14. `_previous` rows are not grouped and give no next step.** `app/(dashboard)/apps/page.tsx:39-53`. `localeCompare` can sort `hello-api` between `hello` and `hello_previous`.
Fix: nest the previous row directly under its app, indented, with a warning StatusIndicator: "previous version — incomplete redeploy". Its next step links to the app (rollback in D3). On the overview, list the affected app names as links (`page.tsx:63-66`).

**15. App detail hierarchy.** `app/(dashboard)/apps/[id]/page.tsx:25-62`. The `h1` is missing when inspect fails (`:31-32`); "Running yes/no" repeats the state; Health is buried in the list; actions sit between the title and the facts.

Fix: use PageHeader. Title = the name. The status row shows State and Health (when present) StatusIndicators. Actions are right-aligned and wrap below the title on mobile. Then a KeyValueList with Image, Container ID (copy button), Restart count, and Last exit code (only when not running). Always render the `h1` from `id`.

**16. Logs are hard to read.** `components/dashboard/logs-panel.tsx:50-53, 65`.
- Every poll scrolls to the bottom, even while the operator is reading older lines.
- `break-all` splits words mid-token.
- There is no "updated" time.
- On error, the old text stays with no stale marker.

Fix: use LogViewer:
- Follow mode is on by default and turns off when the operator scrolls up. A "Jump to latest" button turns it back on.
- `overflow-wrap:anywhere`, plus a wrap toggle.
- The Docker timestamp prefix is rendered dimmed in its own span, and a toggle hides it.
- "Updated 4s ago" text.
- On error: "Showing logs from 14:02:10; refresh failed: <error>".

**17. Deploy progress is a flat log with no live region.** `components/dashboard/stream-progress.tsx:90-145`. Screen readers hear only the final alert. Image pull progress can produce dozens of lines.
Fix: use StreamTimeline:
- One row per stage in the API order, each pending, active, done or failed.
- Inside a stage, collapse repeated pull lines to the latest line.
- A polite live region announces stage changes only.
- The spinner is `motion-safe:animate-spin`.

**18. The success summary hides problems.** `components/dashboard/stream-progress.tsx:108-113`. `not_ready` and `unknown` readiness appear as muted text, and a `Proxy sync failed/deferred` progress line is not summarized.
Fix: show the outcome with two StatusIndicators (readiness and proxy) using their mapped tones, plus the next step, for example "The app is running but not ready: <reason>. Check the logs."

**19. Success messages use `role="alert"`, and the delete result is lost.** `components/ui/alert.tsx:17`, `components/dashboard/app-actions.tsx:52-56, 106`.
Fix:
- Alert takes `role="status"` by default; only destructive uses `alert`.
- After a delete, go to `/apps?deleted=<name>` and show "Deleted hello. Volumes were kept." as a status message.
- Result messages name the app: "Stopped hello".

**20. The controller-offline state repeats three times on the overview.** `app/(dashboard)/page.tsx:35, 48, 78`. Show one ErrorState with the hint and Retry, and show `—` in the cards.

**21. No staleness indicator.** `components/dashboard/auto-refresh.tsx:12-21`. Polling stops when the tab is hidden or after 10 minutes idle, and failed refreshes go unnoticed.
Fix: put "Updated 8s ago" in PageHeader. Show "Updates paused while you are away" when idle, and a warning when the data is older than 3 intervals (design-system.md, Polling).

**22. Dark mode.** `app/globals.css:3, 25`.
- `color-scheme` is not set, so checkboxes, scrollbars and autofill stay light.
- The `.dark` custom variant is defined but never used.

Fix: add `color-scheme: light dark` on `:root`, and remove the unused variant or wire it to a later toggle. Check every status token pair in both schemes.

**23. Restart has no confirmation, though it interrupts traffic.** `components/dashboard/app-actions.tsx:16`. Use the inline level: one more click, "Restart hello? It stops serving for a few seconds."

## P3

- **24.** `app/not-found.tsx` renders outside the dashboard layout, so it has no navigation. Add `(dashboard)/not-found.tsx` using EmptyState.
- **25.** Pause/Resume lacks `aria-pressed` and icon `aria-hidden` (`logs-panel.tsx:59-62`); so do the trash icons (`deploy-form.tsx:94, 121`).
- **26.** Copy buttons for the container ID and image, with a polite "Copied" status.
- **27.** Proxy skipped routes show container IDs only (`proxy-card.tsx:53-56`). Show the matching app name from `/apps` (a join of real data).
- **28.** After a successful deploy, offer "Open hello" as a button and "Deploy another" (a reset) (`deploy-form.tsx:151-155`).
- **29.** On the unknown-outcome alert, add a direct "Open application list" link (`stream-progress.tsx:128`).
- **30.** Sign-in (`login/page.tsx:12-15`, `login-form.tsx:55`): link the error to the input (`aria-describedby`), refocus and select the password; footnote "Supported browsers: Chromium and Firefox. Safari cannot keep the session over plain HTTP."

## Dashboard hostname (`atlas_dashboard.localhost`)

The lead implements the move. These are the design needs:

- **URL copy.** Every text that names the dashboard URL uses `http://atlas_dashboard.localhost:<port>`: the login page, docs/dashboard.md (Remote access, Troubleshooting) and the SSH tunnel example. App URLs (`<name>.localhost:8080`, `deploy-form.tsx:60`) are unaffected. App names cannot contain `_`, so the two cannot collide.
- **Wrong host.** A request on the old host (`localhost:3000`) should get a minimal HTML page, not bare `403`: "Open the dashboard at http://atlas_dashboard.localhost:<port>." It must echo nothing from the request (ADR-0012 §9). This is a security-control change, so it is the lead's call.
- **Browser check.** Verify in Chromium and Firefox E2E that `atlas_dashboard.localhost` resolves to loopback and keeps the `__Host-` cookie. The underscore is an unusual host label.
- **R1 copy.** Update the R1 guidance: the cookie is no longer sent to app `host_port`s on `127.0.0.1`.

## Already good (keep)

Typed-name confirmation for Stop and Delete; the `beforeunload` guard while a stream runs; the explicit unknown-outcome state for streams; masked environment values cleared after submit; text-only, sanitized logs; fixed, specific controller error hints (`controller-error.tsx:3-8`); polling that stops when idle; the 429 message with the `Retry-After` value.
