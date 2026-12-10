# Tasks: builder preview rehydrate

- [ ] T1 store: turn kind `rebuild` (constant, `CreateRebuildTurn`, one-at-a-time per session, refuse archived and sessions with no snapshot), excluded from the revert version list. Tests.
- [ ] T2 agent: `runRebuild` in `loop.go` dispatch (install, then `buildStep`), failure codes, no commit and no `head_sha` change. Tests with the fake builder: workspace loss, install failure, build failure, cancel.
- [ ] T3 dashboard: `POST /preview/rebuild` handler, route, audit, 409/503 cases. `preview-token` gains `available` (probe with timeout, errors read as true). Tests.
- [ ] T4 UI: `useRebuildPreview`, automatic once-per-visit trigger in `PreviewPanel`, "Rebuilding preview..." state, error + manual button, timeline label. i18n en and pt-BR. Tests.
- [ ] T5 docs and CHANGELOG; verify on the real builder (stop pod, wipe `/work`, open the session).
