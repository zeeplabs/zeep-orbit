# Tasks: builder preview rehydrate

- [x] T1 store: turn kind `rebuild` (constant, `CreateRebuildTurn`, one-at-a-time per session, refuse archived and sessions with no snapshot), excluded from the revert version list. Tests.
- [x] T2 agent: `runRebuild` in `loop.go` dispatch (install, then `buildStep`), failure codes, no commit and no `head_sha` change. Tests with the fake builder: workspace loss, install failure, build failure, cancel.
- [x] T3 dashboard: `POST /preview/rebuild` handler, route, audit, 409/503 cases. `preview-token` gains `available` (probe with timeout, errors read as true). Tests.
- [x] T4 UI: `useRebuildPreview`, automatic once-per-visit trigger in `PreviewPanel`, "Rebuilding preview..." state, error + manual button, timeline label. i18n en and pt-BR. Tests.
- [x] T5 docs and CHANGELOG; end-to-end test against the real builder and git (done). Still to do by hand on a real deployment: restart the builder pod without a persistent `/work` and open a session.
