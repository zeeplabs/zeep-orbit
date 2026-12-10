# Builder preview rehydrate

**Status**: Implemented 2026-12-10 (T1 to T5). Approach (B) confirmed by the maintainer the same day.

## Problem

The preview is `dist/` copied to `.orbit/preview` inside the builder's session workspace (`/work/<session>`). Only the git history reaches Postgres (bundles); the built output does not. When the workspace is lost (builder pod restart or redeploy with a non-persistent `/work`, which is the case on platforms that do not mount a volume there, or a volume replaced), the session still exists and its code is restorable, but nothing rebuilds the preview. The iframe shows a 404 (`no successful build yet` / session unknown) until the user asks the assistant to build again, which also spends a model turn.

Measured on a self-hosted install: builder pod 5 h old, `/work` holding only `.npm-cache`, no session directories, no PVC declared on the Deployment. The Helm chart mounts `/work` on a PVC, so the same loss does not happen there on a plain restart.

## Decisions

1. **A rebuild is a turn** of a new kind `rebuild`, like `revert` and `attach_backend`: no model call, no budget spent, run by the existing worker, one turn at a time per session, visible in the event log. It restores the workspace if needed (the restoring sandbox already does this on the first call), runs `install`, then `build`, and reports it with the existing `build_started` / `build_succeeded` / `build_failed` events. The preview reloads by itself because `build.reloadId` already follows those events.
2. **Detection is server side.** The preview-token response says whether a preview exists (`available`). The iframe cannot tell a 404 JSON from a page.
3. **Automatic, once per visit.** When the UI loads a session that had a successful build and the token response says `available: false`, it asks for one rebuild. A failed rebuild is not retried automatically; the panel shows the error and a manual "Rebuild preview" button.
4. **No new storage.** The built output is not stored in Postgres (it is derived, large, and produced by untrusted code).

## Requirements

- **PR-01** `POST /api/builder/sessions/{id}/preview/rebuild` (owner only, archived sessions refused) creates a `rebuild` turn: `202` with the turn, `409` when a turn is already in progress, `409` when the session has no completed turn with a snapshot to rebuild from (nothing to restore), `503` when the builder is unavailable (same gate as revert).
- **PR-02** `POST .../preview-token` adds `available` (bool) to its body: true when the builder serves a preview for the session. A builder error or timeout answers `available: true` (never blocks the iframe on a failed probe).
- **PR-03** The worker runs: `turn_started` (kind `rebuild`), `install`, `build` through `buildStep`, then completes the turn. An install failure emits `build_failed` with the tail and completes the turn as failed with a generic code; it never changes the tree or makes a commit.
- **PR-04** A rebuild adds no commit and no revertable version. It must not appear in the version list used by revert and must not change `head_sha`.
- **PR-05** UI: while a rebuild runs the panel shows "Rebuilding preview..." (not the empty state and not a blank iframe); on success the iframe loads the new preview with no click; on failure it shows the error and a manual rebuild button. The activity timeline labels the turn "Rebuild preview".
- **PR-06** The rebuild is idempotent per session: a second request while one is queued or running returns that turn's `409`, not a second install.
- **PR-07** Audit action `builder.session.rebuild_preview`. No model usage is recorded.
- **PR-08** Docs: `docs/en/ai-frontend-builder.md` (and the pt-BR copy) say the preview is derived data, that it is rebuilt after a workspace loss, and that a persistent `/work` volume avoids the wait. CHANGELOG entry under `[Unreleased]`.

## Out of scope

Persisting `dist` in Postgres, a volume for platforms that do not offer one, pre-warming previews for every session after a restart, rebuilding for archived sessions.

## Risks

- **Wait on first visit.** `npm ci` plus `vite build` takes on the order of a minute or two on the default template. The panel must say so. `[to confirm]` the real time on a cold npm cache through the registry proxy.
- **Load after a restart.** If many users open many sessions right after a builder restart, each triggers an install. The worker concurrency (`BUILDER_WORKER_CONCURRENCY`) and `MaxActiveSessions` already bound it; excess turns queue. `[to confirm]` that a queued rebuild turn does not starve chat turns.
- **Loops.** A session whose build always fails must not retry forever: automatic trigger is once per page load and only when no rebuild failed since the last successful build.
- **Disk.** Install writes `node_modules` on the shared volume; `MaxSessionDiskBytes` and the reclaim already apply.
- **Network isolation.** The install goes through the registry proxy like any build, so no new egress is needed.

## Open questions (resolved)

1. **Backend attached?** Yes, covered: the `attach_backend` turn commits the overlay and snapshots it before anything else, so a restore includes the SDK files.
2. **Does `Build` restore a lost workspace?** Yes: the runtime wraps the builder in `sandbox.NewRestoring`, so the first call of the turn (the install) restores the code from the snapshots and the call is retried. Covered end to end against the real builder in `TestBuilderRebuildPreview_AgainstRealBuilderBringsBackALostPreview` (workspace destroyed, probe says no preview, rebuild turn, preview served again, head unchanged).

## Deviations from the first draft

- **PR-05 timeline label.** No dedicated "Rebuild preview" label: the existing build entries (install, build) already show the steps. A rebuild turn has no commit and no snapshot, so it never appears as a restorable version.
- **`reloadId` ignores a successful `install`.** A rebuild emits two `build_succeeded` events; reloading after the install would load an iframe before `dist/` exists. The build step's success reloads it.
- **The wait has no server-side status.** The panel gives up after 11 minutes (the turn is bounded to 10) or on the first failed build event; a rebuild that fails without a build event (builder unreachable) shows the error only at that limit. `[to improve]` expose the turn status to the panel.
- **Not measured:** the real time of `npm ci` plus `vite build` on a cold cache through the registry proxy. The panel says "a minute or two" from experience with the template, not from a measurement.
