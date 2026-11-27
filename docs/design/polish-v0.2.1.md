# Dashboard polish v0.2.1

- Builds on [ux-audit.md](ux-audit.md) (implemented) and [design-system.md](design-system.md) (tokens, StatusIndicator, ConfirmAction). Not repeated here.
- Evidence: screenshots of `main` e4ffd6c with the fake controller, desktop 1366 and mobile 390, light and dark. Paths are relative to `dashboard/src/`.
- Constraints: [ADR-0012](../adr/0012-web-dashboard.md) unchanged (CSP `'self'`: no remote fonts, no external assets); data only from `/health`, `/proxy/status`, `/apps`, `/apps/{id}`, logs, operation results. No metrics, charts or uptime.
- Severity: **P1** blocks a task or is unsafe, **P2** slows or confuses, **P3** polish. The owner's order (identity first) is the build order in "Sequence"; severity is about user impact.
- Contrast ratios are OKLCH estimates (Y ≈ L³). The axe run in CI is the authority.

## What the screenshots show

1. The UI reads as an unbranded shadcn template: plain "Atlas" text (`app/(dashboard)/layout.tsx:20-22`), a near-black primary (`app/globals.css:19`), pure grey surfaces, and in dark mode cards that barely separate from the page.
2. The overview gives equal weight to two big counts and a proxy table (`app/(dashboard)/page.tsx:49-104`). An incomplete redeploy hides inside the "Running" card (`:61-85`). A stopped or dead app is never named. A degraded proxy shows one red line at the bottom of the third card (`components/dashboard/proxy-card.tsx:40-42`) with no next step.
3. Proxy error text has no meaning and no next step (`proxy-card.tsx:7-14`). Readiness reasons appear as raw enums, e.g. "not ready: oom_killed" (`lib/status.ts:71`, `components/dashboard/stream-timeline.tsx:161-164`).
4. The log toggles (Follow, Wrap, Timestamps) show pressed vs not pressed only by a background about 1.1:1 against the card (`components/dashboard/log-viewer.tsx:20-26`).
5. Deploy: the Progress column is empty half the page until you submit. On mobile it sits below the submit button, so nothing visible happens (`app/(dashboard)/deploy/deploy-form.tsx:23, 39-68`).

## P1

**P1-1. Overview: "Needs attention" comes first.** `app/(dashboard)/page.tsx:36-104`. Replace the three cards with:
1. **PageHeader** "Overview", with Updated.
2. **SystemStrip** (`<dl>`, 3 cells, one row from `md`, stacked below):
   - Controller: StatusIndicator.
   - Proxy routing: StatusIndicator from the proxy table below, plus "Synced 10:00:05 UTC".
   - Applications: "3 applications · 1 running · 2 not running". The counts exclude `*_previous`. Use `tabular-nums` and text-sm; drop `text-3xl`.
3. **Needs attention (N)**, an `h2` over `<ul data-testid="attention-list">`. Sort by role (destructive, warning, info, neutral), then by name. Each item has `data-attention=<kind>` and shows a StatusIndicator, a title, one line of meaning, and one next-step link. Never put a destructive button here; rollback, stop and delete stay on the app page.

   | kind | Condition (data source) | Role | Title / meaning | Next step |
   |---|---|---|---|---|
   | `controller` | `/health` not ok | destructive | ErrorState as today: cause verbatim + status hint | Retry. Other items are not computed; strip cells show "—" |
   | `proxy` | `consecutive_failures > 0` (`/proxy/status`) | per proxy table | per proxy table | per proxy table |
   | `skipped` | `skipped > 0` | warning | "N app(s) have no route". One line per route: app name (join `container` with `/apps` `id` prefix; ID if no match) + reason copy | per skipped table |
   | `previous` | `/apps` has `<name>_previous` | warning | "Incomplete redeploy of hello", "hello_previous is kept; roll back or delete it." | link "Open hello" |
   | `dead` | current app `state=dead` | destructive | "worker is dead", Docker `status` verbatim | link "Open worker" |
   | `restarting` | `state=restarting` | warning | "worker keeps restarting", `status` verbatim | link "Open worker logs" (`/apps/worker#logs`) |
   | `paused` | `state=paused` | info | "worker is paused", `status` verbatim | link "Open worker" |
   | `stopped` | `state` `exited` or `created` | neutral | "worker is stopped", `status` verbatim. 4 or more items collapse into one: "4 applications are stopped: a, b, c, d" | link "Open worker" / "Open Applications" |

   Empty list: success line "Nothing needs attention. All 3 applications are running and routes are in sync." When apps or proxy failed to load, say which check is missing: "Proxy status unavailable: <error>". Never claim "nothing needs attention" with partial data.
4. **Below**, two columns from `lg`:
   - **Proxy routing** card (P1-2).
   - **Applications** compact list: name (mono link) + state badge, at most 8, then "View all 12 applications".

**P1-2. Every proxy state says what it means and what to do.** `components/dashboard/proxy-card.tsx`, `lib/status.ts:88-91,104-108`.
- Role by class:
  - `docker_unavailable`, `proxy_missing`, `proxy_unavailable`, `proxy_unmanaged` are destructive from the first failure, because routing is stuck.
  - `timeout` and `sync_failed` are warning ("sync failing, retrying") at 1-2 failures and destructive ("degraded") from 3, about 90 s of periodic failures.
- Card body:
  - Title + meaning + next step from the table.
  - "Failed N times in a row. Last success 10:00:05 UTC (12 min ago)", or "No successful sync since the controller started" when `last_success` is null.
  - "Last attempt 10:00:35 UTC, periodic check". Trigger labels: startup → "controller start", periodic → "periodic check", others → "after <verb>".
  - Footnote: "Status is kept in memory and resets when the controller restarts."
- Commands render as `<code>` with a CopyButton.
- Doc references are plain text (`docs/runtime.md`, section "Recreating the proxy"), because the dashboard must work offline. See Owner decision D2.

| State (`/proxy/status`) | Badge | Title | Meaning | Next step |
|---|---|---|---|---|
| `last_attempt = null` | neutral `Clock` "pending first sync" | Waiting for the first sync | The controller started recently and has not synced routes yet. | None; it runs within 30 seconds. If it stays here, read the controller log. |
| `syncing = true` (adds to any state) | info "syncing" | — | A sync is running now. | — |
| `consecutive_failures = 0` | success "in sync" | Routes in sync | N routes are active. | — |
| `docker_unavailable` | destructive "Docker unavailable" | Docker Engine is not answering | Atlas cannot read containers, so routes are not updated. Routes already in the proxy keep working. | On the host, run `docker info`, then start or fix Docker. Atlas retries every 30 seconds. |
| `proxy_missing` | destructive "proxy missing" | The proxy container is missing | No container named atlas-proxy exists, so no app hostname answers. | Run `atlas init` on the host. Routes return at the next sync, within 30 seconds. |
| `proxy_unavailable` | destructive "proxy stopped" | The proxy is not running | atlas-proxy exists but is stopped, so app hostnames do not answer. | Run `docker start atlas-proxy` or `atlas init`. |
| `proxy_unmanaged` | destructive "proxy not managed" | atlas-proxy was not created by Atlas | A container named atlas-proxy has no `atlas.proxy=true` label, so Atlas will not change it and routes are not updated. This is usually a proxy made by hand from older setup instructions. | Check it with `docker inspect atlas-proxy`. Do not remove it until you know what it is. To replace a hand-made Atlas proxy, see docs/runtime.md, "Replacing an unlabeled proxy". |
| `timeout` | warning, then destructive | Proxy sync timed out | A sync took longer than 60 seconds and was stopped. Routes from the last success stay active. | Atlas retries every 30 seconds. If it keeps failing, check `docker info` and the controller log. |
| `sync_failed` | warning, then destructive | Routes could not be updated | The proxy configuration was not updated. If Nginx rejected it, the previous configuration is still active; new or changed apps are not routed yet. | Read the controller log line for this sync and run `docker exec atlas-proxy nginx -t`. |

Skipped route reasons (`skipped_routes[].reason`, from reconciliation.md):

| Reason | Copy | Next step |
|---|---|---|
| `incomplete route labels` | Its route labels are incomplete. | Redeploy it with Atlas. |
| `invalid route port` | Its route port is not 1-65535. | Fix the port and redeploy. |
| `invalid app name` | Its name is not a valid Atlas name. | Redeploy under a valid name. |
| `hostname mismatch` | Its hostname does not match the configured base domain. | Redeploy it with Atlas, or restore the previous base domain. |
| `duplicate hostname` | Another container claims the same hostname; all of them are skipped. | Keep the one that serves the app; delete the others with Atlas after checking which is which. |

**P1-3. Toggle state must be visible (WCAG 1.4.11).** `components/dashboard/log-viewer.tsx:20-26,117-120`.
- Pressed: a `Check` icon before the label, `bg-accent/12`, `text-accent-foreground`, `border-accent`.
- Not pressed: no icon, `text-muted-foreground`, `border-transparent`.
- Pause/Resume keeps its own icon. Group the toggles as one segmented control (`role="toolbar"` stays).
- On mobile, toolbar row 1 holds the three toggles; row 2 holds Pause, Copy and Updated.

## P2

**P2-1. Identity tokens and wordmark.** `app/globals.css:9-60`, `app/(dashboard)/layout.tsx:18-28`, `app/login/page.tsx:20-23`, `components/ui/button.tsx:13`, `components/ui/card.tsx:9,13`. Values and rules are in [design-system.md, v0.2.1 identity](design-system.md#v021-identity). Summary:
- Petrol accent, cool-tinted neutrals, a horizon mark plus a lowercase `atlas` wordmark.
- A 2px accent rule on top of the header.
- Mono for identifiers, tighter radii and density.
- Primary buttons become the accent. Destructive stays red.

**P2-2. Readiness says why and what next.** `lib/status.ts:69-72`, `components/dashboard/stream-timeline.tsx:156-167`, `components/dashboard/app-actions.tsx:207-210`.
- Badge "not ready · <short>", then one sentence of meaning + next step under every operation result and stream outcome.
- Unknown reasons fall back to the raw value.

| `readiness` / reason | Short | Meaning | Next step |
|---|---|---|---|
| `ready` | ready | — | — |
| `not_ready` `exited` | exited | The container exited during the check. | Open the logs to see why. |
| `not_ready` `oom_killed` | out of memory | It was killed for exceeding its memory limit. | Redeploy with more Memory (MiB). |
| `not_ready` `restarting` | crash loop | Docker restarted it during the check. | Open the logs. |
| `not_ready` `unhealthy` | unhealthy | The image's health check reports unhealthy. | Open the logs. |
| `not_ready` `timeout` | no response | The app did not answer HTTP before the timeout. | Check that it listens on its container port on 0.0.0.0, not 127.0.0.1. |
| `not_ready` `http_status` | HTTP error | The readiness path kept answering 4xx or 5xx. | Check the readiness path; it must return 2xx or 3xx. |
| `unknown` `proxy_unavailable` | proxy unavailable | The proxy could not run the check. | See Proxy routing on the Overview. |
| `unknown` `probe_unavailable` | no probe | The proxy image lacks the probe tool. | Recreate the proxy (docs/runtime.md, "Recreating the proxy"). |
| `unknown` `invalid_route_metadata` | no route | Its route labels are invalid or its port is not exposed. | Redeploy it with Atlas. |
| `unknown` `not_on_network` | not on network | It has no usable atlas-network address. | Read the controller log. |
| `unknown` `docker_unavailable` | Docker unavailable | Docker did not answer. | Run `docker info` on the host. |
| `unknown` `canceled` | canceled | The check was canceled or the container was removed. | Refresh to see the current state. |
| `unknown` `checker_unavailable` | not checked | This controller cannot check readiness. | Read the controller log. |

The app is deployed either way. Say this once in the outcome: "hello is deployed; readiness is a report, not a gate."

**P2-3. Applications list.** `app/(dashboard)/apps/page.tsx:106-147`.
- Columns: Name (mono, medium), State (badge + Docker `status` muted on the same cell, e.g. "running · Up 5 minutes"), Image (mono), Container (12-char ID, muted, right-aligned). This removes the separate "Status" column that competes with "State".
- Rows are 40px (`py-2`). The row hover is `bg-muted/60`; the link stays on the name only, so there is no nested interactive row.
- On mobile, the list items get the same order (name + state, then image, then Docker status).

**P2-4. App detail hierarchy.** `app/(dashboard)/apps/[id]/page.tsx:44-139`, `components/dashboard/app-actions.tsx:111-150`, `components/dashboard/page-header.tsx:22-35`.
- `h1` in mono.
- Status row: State, Health, and the Docker `status` text joined from the `/apps` call the page already makes.
- Updated moves into the status row, right-aligned on desktop.
- Actions, in order: Redeploy (secondary), Restart (secondary), Stop / Delete (outline with `text-destructive-foreground` icon and label). Today Stop has a stronger border than Redeploy (`app-actions.tsx:145`).
- Details from `lg`: a 4-column `<dl>` with Image, Container ID (first 12 characters shown, full value copied), Restarts, and Last exit code or Health.
- The logs card gets `id="logs"`; its viewer `max-h-[60vh]`.

**P2-5. Deploy and redeploy feedback.** `app/(dashboard)/deploy/deploy-form.tsx:39-68`, `app/(dashboard)/apps/[id]/redeploy/redeploy-view.tsx`.
- Before submit, the Progress column shows the stage list in `pending` state, labeled "What happens when you deploy": Pull image, Volumes, Create container, Readiness check, Route. Same StreamTimeline rows, no new data. Use the redeploy stages on redeploy.
- From `lg`, the column is `sticky top-4`.
- On submit below `lg`, scroll Progress into view and focus its `h2` (`tabindex=-1`).
- A submit row above the button repeats the input: "Deploys **hello** from `nginx:1.30-alpine`, host port 8081." It is text only, built from the form state.
- Proxy sync outcome in results: add the next step per value:
  - `failed` / `deferred`: "Routes update at the next sync, within 30 seconds."
  - `unavailable`: "Routing was not updated; see Proxy routing on the Overview."

**P2-6. Dark mode surfaces.** `app/globals.css:35-59`. Use opaque, tinted surfaces (page darker than card) and an opaque border. Today the border is 12% white, which merges into the card edge in the screenshots.

## P3

- **P3-1.** KeyValueList labels and values do not share a baseline. The dd is centered on the 32px copy button (`components/dashboard/key-value-list.tsx:22`). Use `items-baseline`, and give the copy button `self-center`.
- **P3-2.** Add a favicon: `app/icon.svg` with the horizon mark, same-origin (CSP `img-src 'self'`).
- **P3-3.** Login: a mark at 32px over the wordmark, the form on a card on the tinted page, and the footnote kept. `app/login/page.tsx:20-23`.
- **P3-4.** The redeploy notice is 4 lines (`redeploy-view.tsx`). Shorten it to: "Atlas does not store ports, limits, volumes, environment values or the readiness check. Enter them again; the image is prefilled."
- **P3-5.** `<name>.localhost:8080` is hard-coded (`components/dashboard/spec-form.tsx:148`, `apps/page.tsx:70`). It is wrong when `ATLAS_BASE_DOMAIN` or the proxy port differ. Say "Routed at <name>.<base domain> on the proxy port" until D3 is decided.

## Owner decisions

Resolved by the Lead for v0.2.1:

- **D1:** docs/runtime.md has "Replacing an unlabeled proxy" (rename aside, `atlas init`, undo). The `proxy_unmanaged` next step points there; no `rm -f` in dashboard copy.
- **D2:** doc references stay plain text.
- **D3:** no base domain or proxy address in the BFF config; no "Open" link to apps. Route hints use the generic P3-5 wording.
- **D4:** petrol accent (hue 200) as specified; the owner reviews it in the draft PR.

Original proposals:

- **D1 (docs, Lead → platform-engineer).** "Recreating the proxy" step 1 says to stop if the label is not `true`, so it cannot fix `proxy_unmanaged`. Proposal: add a short subsection "Replacing a hand-made proxy" (inspect, confirm it is the old hand-made Atlas proxy, owner approval, `docker rm`, `atlas init`). Until then, the `proxy_unmanaged` next step ends at "Do not remove it until you know what it is" and references reconciliation.md "Troubleshooting".
- **D2 (links).** Doc references stay plain text (default), or become links to GitHub pinned to the release tag. Pinned links are external navigation, allowed by the CSP; the owner decides.
- **D3 (config, Lead/architect).** An "Open http://hello.localhost:8080" link and correct route hints need the base domain and proxy address in the BFF config. No API change, but it is a config contract change.
- **D4 (accent).** Petrol hue 200 is proposed. Alternatives at the same lightness: hue 265 indigo, which is too close to `info` (250); hue 40 copper, which collides with `destructive` and `warning`.

## Sequence

P2-1 tokens and wordmark → P1-3 toggles → P1-1 + P1-2 overview and proxy → P2-2 readiness → P2-3, P2-4 → P2-5 → P2-6 + P3. Ask the reviewer to check P1-1 (the attention list must not hide destructive state) and the contrast of the token change.

## Acceptance criteria

Fixture: extend `tests/e2e/fake-controller.mjs` `/__mode` with `health=down&proxy=<class>&failures=N&success=null&skipped=<reason>&syncing=1&state=<name>:<state>`. This is test harness only; the API is unchanged.

- **Attention order.** With `proxy=docker_unavailable&failures=2`, `hello_previous` present and `worker` exited, `getByTestId('attention-list').locator('li')` has `data-attention` in the order `proxy`, `previous`, `stopped`. The first item has `data-status="destructive"`. The `h2` is "Needs attention (3)".
- **Nothing to do.** With no previous apps, all apps running and failures 0, the attention list is absent and the text "Nothing needs attention" is visible. With `/proxy/status` failing, that text is absent and "Proxy status unavailable" is visible.
- **Controller down.** `health=down` shows exactly one `role="alert"`. The strip cells contain "—" (sr "unavailable"), and the list contains no other items.
- **Proxy copy.** For each of the 6 classes, the proxy card contains the title and the next-step text from the P1-2 table verbatim. `timeout` with `failures=1` has `data-status="warning"`; with `failures=3` it has `"destructive"`. `success=null` shows "No successful sync since the controller started". No proxy text contains "rm -f" except under D1.
- **Skipped.** With `skipped=duplicate hostname` and the container ID matching `hello`, the item reads "hello: Another container claims the same hostname".
- **Readiness.** A mocked start result `{readiness:"not_ready",readiness_reason:"oom_killed"}` shows the badge "not ready · out of memory" and "Redeploy with more Memory (MiB)". An unknown reason `"x"` shows "not ready · x".
- **Toggles.** Each log toggle has `aria-pressed`. When pressed it contains an svg check (`data-icon="check"`). After a click, `aria-pressed` flips and the icon presence follows it.
- **Deploy.** Before submit, `getByTestId('stream-events')` shows 5 rows with `data-state="pending"`. At 390px, after submit, the Progress `h2` is focused and in the viewport. The summary line contains the typed name and image.
- **Detail.** The `h1` has a computed `font-family` containing "monospace" or "ui-monospace". The Stop button's text color equals `--destructive-foreground`. The status row contains the Docker status "Up 5 minutes".
- **Identity.** The header contains `svg[data-atlas-mark]` with `aria-hidden="true"` and the visible text "atlas". The link's accessible name is "atlas". The header's computed `border-top-width` is `2px`. Page titles keep the format `<page> · Atlas`.
- **Accessibility.** axe (`wcag2a, wcag2aa, wcag22aa`), light and dark, 0 violations on: login, overview (in sync, each proxy class, nothing-to-do), apps, detail, previous, deploy, deploy errors, redeploy. At 360px and at 1280px with 200% zoom, `document.scrollingElement.scrollWidth <= clientWidth`. With `forced-colors: active`, toggle state stays identifiable (check icon) and the mark is visible (`currentColor`).
- **Keyboard.** From load: skip link, mark/home, nav ×3, Sign out, `main`, then the attention links in list order. No positive `tabindex`.
- **Visual.** `toHaveScreenshot` for the 8 existing shots × {light, dark} × {1366, 390}, plus overview-degraded (`proxy_unmanaged`) and overview-nothing. `maxDiffPixelRatio: 0.01`, animations disabled, the clock frozen with `page.clock`.
