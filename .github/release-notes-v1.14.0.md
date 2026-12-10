## v1.14.0

The AI frontend builder rebuilds the preview by itself after the builder loses its workspace, and the preview opens in full screen. **No breaking changes and no database migration.**

### What it adds

- **The preview comes back after a workspace loss.** The preview is derived data kept in the builder's workspace, and only the code is snapshotted. After a builder restart without a persistent `/work` volume the preview used to stay blank until you asked the assistant to build again. Now the panel detects it and asks for one rebuild: a `rebuild_preview` turn restores the code, installs and builds, with no model call, no commit and no tokens. A failed rebuild shows the error and a **Rebuild preview** button; it is never retried automatically.
- **View full screen.** A button in the preview header expands the panel over the whole dashboard (`Esc` leaves). On a small monitor the generated app gets the real screen width instead of falling back to its mobile layout. The iframe is the same element in both modes, so the running preview keeps its state and the sandbox is unchanged.
- **API.** `POST /dashboard/api/builder/sessions/{id}/preview/rebuild` (`202`; `409` when a turn is running or the session has nothing to restore from; `404` for a session that is not yours or is archived; `503` when the builder is unavailable). The `preview-token` response gains `available`; a failed probe answers `true`.

### Good to know

- **The wait is real.** A rebuild takes the time of an install plus a build. The panel says so while it runs. If the builder is unreachable and emits no build event, the panel gives up after 11 minutes.
- **A persistent `/work` still avoids it.** The Helm chart already mounts a PVC there. On platforms that mount no volume, every builder restart costs one rebuild per session you open.
- A successful `install` no longer counts as a new build for the preview reload, so the iframe loads after the build step and not before `dist/` exists.

### Known limitations

- The real duration of a cold install and build on your registry proxy was not measured.
- Neither feature was checked by eye in a real browser before release; both are covered by tests (the rebuild also end to end against the real builder and git).

The full history is in [CHANGELOG.md](https://github.com/zeeplabs/zeep-orbit/blob/main/CHANGELOG.md).
