# Polish v0.2.1 — implementation status (ticket U-1)

Status note for [polish-v0.2.1.md](polish-v0.2.1.md). Audited on branch `feat/dashboard-polish-u1` at base `1e8af93`.

## Already implemented on base (skipped per ticket instructions)

Almost all of `polish-v0.2.1.md` is already on `main` at `1e8af93` and is left unchanged:

- **P1-1 Overview**: PageHeader, 3-cell SystemStrip (`<dl>`), `Needs attention (N)` `<ul data-testid="attention-list">` sorted by role with `data-attention`, all kinds (`controller`, `proxy`, `skipped`, `previous`, `dead`, `restarting`, `paused`, `stopped` with ≥4 collapse), honest empty/partial-data lines, and Proxy routing + compact Applications columns (`app/(dashboard)/page.tsx`, `lib/attention.ts`).
- **P1-2 Proxy routing**: error-class roles (`timeout`/`sync_failed` warning below 3 failures, destructive from 3; stuck classes destructive from 1), verbatim titles/meanings/next steps, failure/attempt lines with trigger labels, footnote, `<code>` commands with `CopyButton`, plain-text doc references, skipped route reason copy (`components/dashboard/proxy-card.tsx`, `lib/proxy-copy.ts`).
- **P1-3 Log toggles** (called "log toggle contrast" in the U-1 brief): `Check` icon + `bg-accent/12` + `text-accent-foreground` + `border-accent` when pressed; muted text and `border-transparent` when off; segmented group inside `role="toolbar"` (`components/dashboard/log-viewer.tsx`).
- **P2-1 identity, P2-6 dark surfaces, P3-2 favicon**: petrol accent tokens, cool neutrals, `--radius: 0.375rem`, opaque dark surfaces/borders, horizon mark + lowercase `atlas` wordmark, 2px accent header rule, login mark/card/footnote, `app/icon.svg`.
- **P2-2 Readiness**: short badge labels (`not ready · <short>`, unknown reasons verbatim), meaning + next step on operation results, stream outcomes and rollback results, proxy sync next steps (`lib/status.ts`, `components/dashboard/operation-advice.tsx`).
- **P2-3 Apps list, P2-4 App detail**: 4-column list with Docker status in State, mobile list order, mono `h1`, Docker status in status row, Updated in status row, Redeploy/Restart/Stop-Delete order and `destructive-outline`, 4-column `DetailGrid`, `#logs` card with `max-h-[60vh]` viewer.
- **P2-5 Deploy/redeploy feedback**: 5 pending preview rows ("Pull image, Volumes, Create container, Readiness check, Route"), `sticky top-4` from `lg`, focus + scroll of Progress `h2` below `lg` on submit, submit summary line (`lib/stream-stages.ts`, `components/dashboard/stream-timeline.tsx`, `spec-form.tsx`).
- **P3-1, P3-3, P3-4, P3-5**: KeyValueList baseline alignment, redeploy notice, route hints. P3-5/D3 is superseded by `AppAddressing` (BFF `ATLAS_BASE_DOMAIN`/`ATLAS_PROXY_ADDR` config + `AppLink`, tested in `tests/e2e/app-url.spec.ts`), so `spec-form.tsx` shows the real base domain and proxy port.

## Gaps closed by U-1

1. **Redeploy readiness advice (P2-2)**: redeploy `success` outcome now passes `deployed="<name> is deployed"` to `OperationAdvice`, so a `not_ready` redeploy also states once "`<name>` is deployed; readiness is a report, not a gate." (`redeploy-view.tsx`).
2. **Mobile log toggle row 1 (P1-3)**: segmented toggle group is `flex-nowrap` with `shrink-0` buttons and `px-2 sm:px-2.5`, so Follow, Wrap and Timestamps stay on row 1 at 390px/360px instead of wrapping inside the segmented box, while Pause/Copy/Updated stay on row 2 below `sm` (`log-viewer.tsx`).
3. **Overview compact Applications footer (P1-1)**: footer link now always reads `View all <N> applications` (using `plural`), matching "View all 12 applications" (`app/(dashboard)/page.tsx`).
4. **Tests**:
   - Unit: `previewRows` labels/order/pending state (`tests/unit/status.test.ts`); jsdom component tests for toggle icon/`aria-pressed` state, proxy copy/roles/commands, readiness badge fallback and `OperationAdvice` (`tests/unit/polish-ui.test.tsx`).
   - E2E (`tests/e2e/polish.spec.ts`): compact footer link, redeploy `not_ready` advice once, 390px log toggle row 1/row 2 geometry.
   - Screenshot capture (`tests/e2e/visual.spec.ts`): **skips by default** (normal `npm run test:e2e` is unaffected and never fails on missing baselines). `toHaveScreenshot` regression assertions from the spec's "Visual" bullet are deliberately not added without generated baseline PNGs (they would fail every e2e run until baselines are generated on each browser/OS).

## Verification results (worker run, follow-up turn)

Run in the worker worktree (Node `v26.15.1` — package.json declares `>=24 <25` and npm printed an EBADENGINE warning only; all checks passed):

- `npm ci` — pass (lockfile only; `package.json` and `package-lock.json` unchanged).
- `npm run lint` — pass (0 errors/warnings).
- `npm test` — pass (22 files, 326 tests).
- `npm run typecheck` — pass.
- `npm run build` — pass (standalone `.next` build).
- `npx playwright install chromium` — installed Playwright 1.65's matching Chromium `1254` into the user cache (the cache previously held `1260` only).
- `npx playwright test --project=chromium` (fake-controller mode, offline after browser install) — **87 passed, 5 skipped** (the 5 skips are the opt-in `visual.spec.ts` tests when `E2E_SCREENSHOT_DIR` is unset), 0 failures. Includes axe light/dark checks. Firefox project not run (Firefox binary not installed in the environment).
- Before/after screenshots via `tests/e2e/visual.spec.ts`: **44 PNGs in `before/` and 44 PNGs in `after/`** (desktop 1366, mobile 390, light and dark; `before` built with the 3 changed source files restored from `HEAD` `1e8af93`, `after` built with the polished source).
  - The sandbox refused writing to the capsule's evidence directory (`mkdir .../.ki/sprints/atlas-v022-reinforce-01-evidence/U-1: Operation not permitted`).
  - Per coordinator fallback they are saved inside the worktree (gitignored) at:
    `/Users/rizkyan/.ao/data/worktrees/atlas/atlas-13/dashboard/test-results/polish-screenshots/{before,after}/`
  - A second copy outside Playwright's `outputDir` (survives later `playwright test` runs, which clean `test-results/`) is at:
    `/private/var/folders/py/ffz85twx1vb6cft4qhtmtyw80000gn/T/opencode/u1-screenshots-DNEsNL/{before,after}/`
  - Each phase contains: `login`, `overview-attention`, `overview-degraded` (`proxy_unmanaged`), `overview-nothing`, `apps`, `detail-toggles-on`, `detail-toggles-off`, `previous`, `deploy-preview`, `deploy-success`, `redeploy`, each at 1366 and 390 widths in light and dark.
  - To regenerate into a target directory from an unsandboxed shell:
    ```bash
    # After npm run build, from dashboard/ (run before and after sequentially, never concurrently on fixed E2E ports):
    E2E_SCREENSHOT_DIR=/abs/path/to/U-1 E2E_SCREENSHOT_PHASE=before npx playwright test tests/e2e/visual.spec.ts --project=chromium
    E2E_SCREENSHOT_DIR=/abs/path/to/U-1 E2E_SCREENSHOT_PHASE=after npx playwright test tests/e2e/visual.spec.ts --project=chromium
    ```
