# AI Builder GitHub Sync Tasks

## Execution Protocol (MANDATORY -- do not skip)

Implement these tasks with the `tlc-spec-driven` skill: **activate it by name and follow its Execute flow and Critical Rules.** Do not search for skill files by filesystem path. If the skill cannot be activated, stop and tell the user.

Commits only when the user asks (AGENTS.md section 2); one commit per task when authorized; never add Claude/Anthropic attribution; never force push; push, merge and tag need an explicit OK per action. **T6 adds DDL to `provisioner.go` (higher-risk, AGENTS.md section 8): show the DDL diff and get confirmation before applying.** **T1 and T28 write to a real GitHub organization: only a ZeepLabs-controlled test organization, never Starbem's, and never with a token that is written to the repository, a spec, a log or a memory note.** Do not touch stg/prd.

---

**Spec**: `.specs/features/ai-builder-github-sync/spec.md`
**Design**: `.specs/features/ai-builder-github-sync/design.md`
**Parent**: `.specs/features/ai-frontend-builder/`
**Status**: In execution on branch `feat/ai-builder-github-sync` (2026-11-21), nothing pushed. T1 is blocked until the maintainer provides a ZeepLabs-controlled test organization with the GitHub App installed; T10, T15, T17, T18, T20 and T28 wait for it (T15 also for T10).

## Progress (2026-11-21)

| Task | State | Commit |
| --- | --- | --- |
| T2, T4, T5 | Done | `2b5ff52` |
| T3, T11 | Done | `d5b60b4` |
| T6 | Done (DDL confirmed by the maintainer) | `65c15ba` |
| T7 | Done | `2d30d7f` |
| T8 | Done | `5e13c6c` |
| T9 | Done | `1d92807` |
| T12, T19 | Done | `4a2c422` |
| T13 | Done | `9460053` |
| T14 | Done (+ store hardening) | `3ad32ca`, `acc09a7` |
| T16 | Done | `96eed88` |
| T26 | Done | `92f3ace` |
| T21 | Done (2026-12-01): types, the `status` and `repo-name` hooks, `useCreateBuilderRepo` and `useRetryBuilderRepoSync` | `9c22b6e`, this branch |
| T23 | Done (2026-12-01): the Publish button now maps the five 409 reasons from T17/T18 (`no_repository`, `sync_off`, `sync_failed`, `sync_diverged`, `sync_pending`) to localized messages (en, pt-BR); adds `head_remote_sha` to the repo block | `3a0d7f0`, `9c22b6e` |
| T22 | Done for the new-project dialog; the home chat and the projects page still create without a name (the server then uses the suggestion) | `afc662f` |
| T24 | Done except the per-turn commit link (2026-12-01): chip and notices (failed, diverged, saved in Orbit only), `Create GitHub repository` (no repository, or a creation that failed, GitHub ready, not published, not archived) and `Retry sync` (failed with a repository on GitHub, #102); `Check and resume sync` for `diverged` with a repository on GitHub (PR #104), which only asks the server to read GitHub (see T15). The link per turn is not built: the API returns `synced_turn_seq` but no commit sha per turn | `48b840c`, this branch |
| T25 | Done | `9c22b6e` |
| T10 | Done without T1 (decided with the maintainer 2026-11-30: validated on a real organization through the next beta, with `github_sync` off by default). Not measured: GitHub write throttling, whether a new organization repository defaults to `main`. `Client.SetDefaultBranch` is called best effort from `createSessionRepo`; GitHub may refuse it on an empty repository | this branch |
| T15 | Done on the dev branch (2026-11-30). `POST /api/builder/sessions/{id}/repo` (201 view; 400 invalid name with a reason; 409 with a reason: `repo_exists`, `already_published`, `sync_off`, `github_not_configured`, `not_organization`, `sync_in_progress`, `repo_name_taken`; 502 with a reason for a GitHub failure) and `POST .../repo/sync` (202 view; 409 `no_repository`, `repo_not_created`, `sync_off`, `sync_in_progress`, and `diverged`). On a `diverged` repository the route only reads GitHub (since #103): when `orbit/work` is back at the recorded `remote_sha` the row returns to `pending` and the answer is 202; otherwise 409 `diverged` and nothing is written; a failed read answers 502 with `github_unavailable`, `rate_limited` or `permission`. A `diverged` row with no recorded `remote_sha` (divergence found on the first push) cannot be resumed and always answers 409 `diverged`. A failed creation (no repository on GitHub) is replaced by the next create call. The routes take the project lock, so they exclude the runner and publish. | |
| T20 | Done. Metrics `builder_github_sync_total{result}` (result = the runner outcome: synced, pending, retry, rate_limited, failed, diverged, skipped, plus `error` for a pass that could not be accounted for; not the design's `noop`/`deferred` names), `builder_github_sync_pending`, `builder_github_sync_duration_seconds`, and `builder_github_write_requests_total` (counted per authenticated non-GET request in `internal/github`, so a commit is several). One log line per pass with session id, turn seq (-1 when no turn was reached), outcome, reason, attempt. The "pending over 15 minutes" warning counts from when a replica first saw the repository behind (no schema change; a restart restarts the clock). Proven end to end with the real client against a server that answers 500 with the token in the body | this branch |
| T17, T18 | Done on the dev branch (2026-11-30), `builder_publish_repo.go`. A project with a `builder_repos` row publishes from it: no repository is created, the mirror is synced inline under the shared `builder-repo:` lock (the publish lock moved to it for every flow), `main` is fast-forwarded to the work head with `force:false`, the frontend app is created linked to the project repository, then the deploy key, then the Render service. Refusals are 409 with a fixed reason: `no_repository`, `sync_off`, `sync_failed`, `sync_diverged`, `sync_pending`, `remote_moved`. **SPEC_DEVIATION (GHS-08.3)**: "no repository and never published" is refused (`no_repository`) only when `github_sync` is `auto` and GitHub is ready; with the sync off (the default) the previous first publish still creates the repository, otherwise Publish would be unusable for every new project while the default is off. A row with the sync off is refused (`sync_off`) instead of publishing a stale mirror. A first publish retried after `main` already moved is accepted when `main` is a commit the mirror recorded. | |
| T27 | Done (2026-12-01): CHANGELOG Unreleased, a GitHub sync section and Publish changes in `docs/docs/ai-frontend-builder.md`, README row in the 4 READMEs | this branch |
| T28 | Script written (2026-12-01): `beta-test-script.md`. Execution on the maintainer's server is pending | this branch |
| T1 | Pending (dispensed for the beta, see T10) | |

The "saved in Orbit only" notice (GHS-07) is dismissible for the browser session (`sessionStorage`), not per project.

---

## Test Coverage Matrix

| Code Layer | Required Test Type | Location Pattern | Run Command | Parallel-Safe |
| --- | --- | --- | --- | --- |
| GitHub client writes (mock transport) | unit | `internal/github/*_test.go` | `go test ./internal/github/...` | Yes |
| Tree diff and blob hashing (pure) | unit | `internal/githubsync/*_test.go` | `go test ./internal/githubsync/...` | Yes |
| Engine with fakes (ordering, idempotency, backoff, divergence) | unit | `internal/githubsync/*_test.go` | `go test ./internal/githubsync/...` | Yes |
| Stores and handlers (real Postgres) | integration | `internal/githubsync/store_test.go`, `internal/dashboard/builder_*_test.go` | `go test -p 1 -parallel 4 -timeout 25m ./...` | No (shared DB) |
| DDL in `provisioner.go` | none | exercised by T7 | build gate | n/a |
| Frontend | unit (vitest + Testing Library) | `internal/dashboard/ui/src/**/*.test.{ts,tsx}` | `cd internal/dashboard/ui && npm test` | Yes |

## Gate Check Commands

| Gate | When | Command |
| --- | --- | --- |
| Quick | Unit-only Go task | `go build ./... && go vet ./... && gofmt -l <changed files> && go test ./<task pkg>/...` |
| Full | Task touching DB or dashboard | `go build ./... && go vet ./... && gofmt -l cmd internal && go test -p 1 -parallel 4 -timeout 25m ./...` |
| Frontend | UI tasks | `cd internal/dashboard/ui && npx tsc -b && npm test && npm run build`, plus `python3 -c "import json; json.load(open('src/locales/en.json')); json.load(open('src/locales/pt-BR.json'))"` |

---

## Execution Plan

### Phase 1: Foundations (parallel, no dependencies between them)
T1 (blocked on the test organization), T2, T3, T4, T5, T6 (needs DDL confirmation), T11, T26.

### Phase 2: Data and small endpoints
T7 after T6. T12 and T19 after T6. T13 after T2. T16 after T7.

### Phase 3: Engine
T8 after T3, T4, T7. T9 after T8. T10 after T9 **and T1** (the engine is not wired into the server before the live spike proves the empty-repository bootstrap and the throttling numbers). T20 after T10.

### Phase 4: Create and publish
T14 after T2, T7, T13. T15 after T14, T10. T17 after T1, T5, T7, T11, T14. T18 after T17.

### Phase 5: UI
T21 after T12, T13, T15, T16. T22, T23, T24 after T21. T25 after T19, T21.

### Phase 6: Closing
T27 after T18, T25. T28 after everything.

```
T1  ───────────────────────────────┬─────────────► T10
T2  ──┬─► T13 ─┬─► T14 ─┬─► T15    │               ▲
T3  ──┼──────────┼────────┼──┐      │               │
T4  ──┼──────────┼────────┼──┴► T8 ─► T9 ───────────┘
T5  ──┼──────────┼────────┼───────────────────────► T17 ─► T18
T6  ──┴─► T7 ─┬─► T8       │                         ▲
         │    ├─► T14      │   T11 ──────────────────┘
         │    └─► T16      │
         ├─► T12 ─┐        │
         └─► T19 ─┼─► T21 ─┬─► T22
T13 ──────────────┤        ├─► T23
T15 ──────────────┤        ├─► T24
T16 ──────────────┘        └─► T25 (also after T19)
T10 ─► T20
T18, T25 ─► T27 ─► T28 (also after T10, T15, T22, T23, T24)
T26 (independent)
```

(T7 also feeds T17. Every dependency is listed in each task's `Depends on` and checked in the cross-check table below.)

---

## Task Breakdown

### T1: Spike S1 on a live test organization

**What**: Run the four experiments of design section 8 (S1) against a ZeepLabs test organization and write the measured numbers into design section 3.3: (1) bootstrap of an empty repository and the resulting `main` history, (2) the default branch of a new repository is `main`, (3) how many content-generating requests GitHub throttles on, by driving 100 turns of about 10 files, (4) a push to `orbit/work` does not deploy a real Render service.
**Where**: a throwaway Go test or script in the scratchpad (not committed); results in `design.md` section 3.3 and a note in the spike table of the design.
**Depends on**: None (needs the maintainer to provide the organization, the installed App and, for experiment 4, a Render account on ZeepLabs infra)
**Reuses**: `internal/github` client and `bootstrapEmptyRepo`
**Requirement**: GHS-12, GHS-09 (evidence)

**Tools**: MCP: NONE. Skill: NONE.

**Done when**:
- [ ] The four results are recorded in the design, each with the date and what was measured
- [ ] If throttling is heavier than 1 per blob, the design's coalescing fallback is decided with the maintainer before T10
- [ ] Experiment 2 also decides whether the client needs a `SetDefaultBranch` call: if a new repository in the organization does not default to `main` (organization default branch setting), `Client.SetDefaultBranch` is added before T10 and `createSessionRepo` (T14) calls it; the client has no such method today
- [ ] Experiment 1 also records what the engine does when `main` already has commits without our `Orbit-Commit` trailer: it returns `ErrRemoteMoved` (state `diverged`) today and does not adopt them
- [ ] The test repositories are archived and no credential is written anywhere in the repository

**Tests**: none (measurement)
**Gate**: none

---

### T2: Export `RepoExists` in the GitHub client [P]

**What**: Make the existing unexported `repoExists` available to the dashboard as `Client.RepoExists(ctx, owner, repo) (bool, error)`.
**Where**: `internal/github/writer.go`, `internal/github/writer_test.go`
**Depends on**: None
**Reuses**: current `repoExists`
**Requirement**: GHS-01, GHS-03

**Tools**: MCP: NONE. Skill: `golang-testing`.

**Done when**:
- [ ] 200 returns true, 404 returns false, 403/429 return the existing rate-limit and permission errors
- [ ] Callers inside the package keep working
- [ ] Quick gate passes

**Tests**: unit
**Gate**: quick

---

### T3: Tree reading, blob hashing and change-set diff [P]

**What**: Pure functions: `blobSHA(content) string` (git blob hash), and `Diff(prev, next []TreeFile) ChangeSet` returning added, modified (content or executable bit) and deleted paths, after applying `treeExcluded` and the publish size limits to both sides.
**Where**: `internal/githubsync/tree.go`, `internal/githubsync/tree_test.go` (new package). `treeExcluded` and the limits move to a small shared place both packages import, or are duplicated behind one exported function in `internal/githubsync` and called from `builder_publish.go`, so there is one definition.
**Depends on**: None
**Reuses**: `treeExcluded`, `isEnvFile`, `maxPublishFiles`, `maxPublishTreeBytes`, `maxPublishFileBytes` from `builder_publish.go`
**Requirement**: GHS-04, GHS-06, GHS-12

**Tools**: MCP: NONE. Skill: `golang-testing`.

**Done when**:
- [ ] Blob hash equals `git hash-object` for text, binary and empty files (table test with known hashes)
- [ ] Add, modify, delete, mode change, no change, and a change only inside excluded paths (empty change set)
- [ ] A `dist` folder deeper than the root is kept; `.env.example` is kept; `.env.local` is excluded (as `treeExcluded` today)
- [ ] Over-limit trees return a typed error
- [ ] Quick gate passes

**Tests**: unit
**Gate**: quick

---

### T4: `CommitIncremental` in the GitHub client [P]

**What**: Commit a change set on top of an expected remote head: blobs only for added or modified files, `POST /git/trees` with `base_tree` and `sha: null` for deletions, commit with the given parent and a message that ends with the `Orbit-Commit: <local sha>` trailer, ref update with `force: false`. `ErrRemoteMoved` when the remote head is not the expected one, checked before any write and again by the ref update.
**Where**: `internal/github/writer.go`, `internal/github/writer_test.go`
**Depends on**: None
**Reuses**: `createBlobs`, `postSHA`, `branchHead`, `updateRef`, `createRef`, `validateTreeFiles`
**Requirement**: GHS-04, GHS-10, GHS-12

**Tools**: MCP: `context7` (GitHub Git Data API: `base_tree`, null `sha` for deletion). Skill: `golang-testing`, `golang-security`.

**Done when**:
- [ ] Only changed files produce blob requests (asserted by counting mock calls)
- [ ] Deleted paths appear in the tree request with `sha: null`
- [ ] The commit request carries the parent and the trailer
- [ ] Remote head different from expected returns `ErrRemoteMoved` and writes nothing
- [ ] `ErrRepoNotFound` when the repository answers 404
- [ ] Rate-limit and permission errors map to the existing typed errors; no response body in the error text
- [ ] Quick gate passes

**Tests**: unit
**Gate**: quick

---

### T5: `FastForwardRef` in the GitHub client [P]

**What**: `FastForwardRef(ctx, owner, repo, branch, sha, expectedCurrent)` moves a branch to `sha` with `force: false` after checking its current head equals `expectedCurrent`; `ErrRemoteMoved` otherwise; creates the ref when `expectedCurrent` is empty and the branch does not exist.
**Where**: `internal/github/writer.go`, `internal/github/writer_test.go`
**Depends on**: None
**Reuses**: `branchHead`, `updateRef`, `createRef`
**Requirement**: GHS-08, GHS-10

**Tools**: MCP: NONE. Skill: `golang-testing`.

**Done when**:
- [ ] Moves the ref only when current equals expected
- [ ] A non-fast-forward answer from GitHub (422) maps to `ErrRemoteMoved`, never forces
- [ ] Missing repository maps to `ErrRepoNotFound`
- [ ] Quick gate passes

**Tests**: unit
**Gate**: quick

---

### T6: DDL for `builder_repos`, `builder_repo_commits` and the settings columns

**What**: Add the three additive statements of design section 4 to the builder DDL list.
**Where**: `internal/dashboard/provisioner.go` (modify)
**Depends on**: None
**Reuses**: the existing `IF NOT EXISTS` style next to `builder_sessions`
**Requirement**: GHS-04, GHS-17, GHS-18

**Tools**: MCP: NONE. Skill: NONE.

**Done when**:
- [ ] **The DDL diff was shown to the maintainer and confirmed before applying**
- [ ] Idempotent: running the provisioner twice changes nothing
- [ ] Existing rows and tables are untouched; defaults keep today's behavior
- [ ] Build gate passes

**Tests**: none (exercised by T7)
**Gate**: build (`go build ./... && go vet ./...`)

---

### T7: Postgres store of the sync state [P after T6]

**What**: Queries over `builder_repos` and `builder_repo_commits`: create the repo row, load by session, pick due sessions (repository behind, `state = 'pending'`, no active turn, `next_attempt_at <= now()`, global backoff not active), record a pushed commit and advance `synced_sha` and `remote_sha` in one transaction, set state and reason, bump attempts with the next attempt time, reset attempts. The advisory lock key `builder-repo:<session>` shared with publish.
**Where**: `internal/githubsync/store.go`, `internal/githubsync/store_test.go`
**Depends on**: T6
**Reuses**: `zeep_system` access patterns of `internal/agent/store`, the advisory-lock pattern of `builder_publish.go`
**Requirement**: GHS-04, GHS-05, GHS-15, GHS-18

**Tools**: MCP: NONE. Skill: `golang-testing`.

**Done when**:
- [ ] The due scan returns only repositories that are behind, pending, without an active turn and due
- [ ] Two callers cannot both pick the same session (lock test)
- [ ] The record is atomic: either the commit row and the pointers move, or neither
- [ ] A session without a row is invisible to the scan (legacy projects, GHS-20)
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T8: Engine core: mirror one session

**What**: Given a locked session, list unmirrored turn tips in order, and for each: check the remote head of `orbit/work` against `remote_sha` (and the trailer idempotency check), read both trees through `TreeReader`, diff, push through `CommitIncremental` (or the bootstrap path for turn 0: initial commit on `main`, then `orbit/work` at the same commit), record. A turn with an empty change set only advances `synced_sha`.
**Where**: `internal/githubsync/engine.go`, `internal/githubsync/engine_test.go`
**Depends on**: T3, T4, T7
**Reuses**: T3 diff, T4 commit, T7 store; interfaces `Store`, `TreeReader`, `Writer` so tests use fakes
**Requirement**: GHS-04, GHS-06, GHS-12, GHS-13 (the same loop backfills a project with history)

**Tools**: MCP: NONE. Skill: `golang-testing`, `golang-error-handling`.

**Done when**:
- [ ] Three turns produce three commits in order; a no-op turn produces none
- [ ] A project with 12 historical turns and no repository state is mirrored as 12 commits in order (backfill)
- [ ] Crash after the GitHub commit and before the record: the next run finds the trailer, records it and pushes nothing
- [ ] Turn 0 becomes the initial commit of `main` and `orbit/work` starts at it
- [ ] Reverts are mirrored like any turn
- [ ] Quick gate passes

**Tests**: unit
**Gate**: quick

---

### T9: Engine failure model, backoff and divergence

**What**: The state machine of design 3.6: transient errors back off exponentially and keep `pending`; rate limit sets the global backoff and does not count as an attempt; permission, repository-not-found and over-limit trees go to `failed` with a fixed reason code; a moved remote goes to `diverged` and stops; 8 consecutive transient failures go to `failed`. A failure never touches the turn.
**Where**: `internal/githubsync/engine.go`, `internal/githubsync/engine_test.go`
**Depends on**: T8
**Reuses**: typed errors from `internal/github` (`ErrRemoteMoved`, `ErrRepoNotFound`, `RateLimitError`)
**Requirement**: GHS-05, GHS-10, GHS-14

**Tools**: MCP: NONE. Skill: `golang-error-handling`, `golang-testing`.

**Done when**:
- [ ] One test per row of the failure table in design 3.6
- [ ] Raw GitHub text never appears in stored `reason` or returned errors (fixed codes only)
- [ ] Divergence is not retried automatically; a manual retry request resets attempts only for `failed`
- [ ] Rate limit across two sessions shares one global backoff
- [ ] Quick gate passes

**Tests**: unit
**Gate**: quick

---

### T10: Engine scheduler and server wiring

**What**: A loop that polls the due scan every 3 s on every replica, runs up to a small concurrency of sessions, supports `Poke`, stops on context cancel with a grace period, and starts from `server.go` like the agent `Worker`. Honors `builder_settings.github_sync = 'off'` (sessions with repositories go to `off`, nothing deleted; back to `auto` they catch up).
**Where**: `internal/githubsync/runner.go`, `internal/githubsync/runner_test.go`, `internal/server/server.go`
**Depends on**: T9, T1
**Reuses**: `internal/agent/worker.go` structure (poll, concurrency, shutdown grace)
**Requirement**: GHS-05, GHS-15, GHS-17

**Tools**: MCP: NONE. Skill: `golang-testing`.

**Subtasks recorded 2026-11-21 (found while building T8 and T9; not in the original scope text)**:
- A `TurnSource` over the store: turn 0 from `builder_snapshots` (`turn_seq = 0`, last `part`) plus `builder_turns` with `commit_sha <> ''` ordered by `seq`; a revert is a turn with `kind = 'revert'`.
- `Client.BranchCommit` in `internal/github` (ref plus the commit message, to read the `Orbit-Commit` trailer) and an adapter that satisfies the engine's `Writer`.
- A `TreeReader` adapter over `sandbox.Archive` that returns the raw files, unfiltered and unlimited; `githubsync.Diff` and `TreeLimitError` apply the exclusions and limits.
- The runner reads `builder_settings.github_sync` on every pass: with `off`, existing repositories move to state `off` and stop receiving turns, and nothing is deleted (GHS-17). T25 only writes the setting; nothing else reads it yet besides `status` and `createSessionRepo`.
- The runner takes the repository lock with `TryLock`, calls `RetryManual` for a manual retry, and logs only the outcome and the reason.
- The publish still locks `builder-publish:<session>`; switching it to the shared `builder-repo:<session>` prefix belongs to T17.

**Built 2026-11-30 (deviations)**: the due scan only looks at `pending` rows, and nothing moved a `synced` repository back when its session got a new turn, so the runner first runs `MarkBehindPending` (synced rows whose head moved past `synced_sha` become pending). The tree reader skips `TreeExcluded` paths while reading, and applies the same limits `Diff` does, so node_modules or a build output cannot fill memory (the limit failure is still a `TreeLimitError`). Symlinks and other non-regular archive entries are skipped. The runner lives in `BuilderRuntime` and starts with the turn worker; it resolves the GitHub client on every pass (cached while the configuration is unchanged) and does nothing without an organization installation.

**Done when**:
- [x] Two runners on one database push each session exactly once
- [x] A turn finishing while a sync runs is picked up on the next poll, in order
- [x] Shutdown does not leave a lock held
- [x] The engine starts only when the builder is wired; with the builder off the process behaves as today
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T11: Read a tree at a given commit [P]

**What**: Refactor `readPublishTree(ctx, sessionID)` into `readTreeAt(ctx, sessionID, sha)` (empty sha keeps meaning HEAD) so publish and the engine share one reader.
**Where**: `internal/dashboard/builder_publish.go`, `internal/dashboard/builder_publish_test.go`
**Depends on**: None
**Reuses**: existing archive reading and limits
**Requirement**: GHS-04, GHS-06

**Tools**: MCP: NONE. Skill: `golang-testing`.

**Done when**:
- [ ] Existing publish tests pass unchanged
- [ ] A new test reads a non-HEAD sha
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T12: `GET /api/builder/github/status` [P after T6]

**What**: Returns `{eligible, reason, org, deploy_configured, can_configure}` for any authenticated user. `reason` is `ok`, `github_not_configured`, `not_organization` or `sync_off`. `can_configure` is true for a superadmin.
**Where**: `internal/dashboard/builder_github.go` (new), `internal/dashboard/builder_github_test.go`, route in `internal/server/server.go`
**Depends on**: T6
**Reuses**: `GetGitHubConfig`, `GetDeployProviderConfig`, `GetBuilderSettings`
**Requirement**: GHS-07, GHS-19

**Tools**: MCP: NONE. Skill: `golang-security`.

**Done when**:
- [ ] One test per `reason`, for a superadmin and for a regular user
- [ ] No secret, key or installation id in the body
- [ ] Unauthenticated gets 401
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T13: `GET /api/builder/github/repo-name` [P after T2]

**What**: `?title=` returns the deterministic suggestion (slug of the title with `freeSlug` rules and `maxPublishSlugLen`, generic fallback for an empty slug); `?name=` returns `{valid, available, reason}` using `RepoExists` and GitHub's naming rules.
**Where**: `internal/dashboard/builder_github.go`, `internal/dashboard/builder_github_test.go`
**Depends on**: T2
**Reuses**: `freeSlug`, `maxPublishSlugLen`, `RepoExists`, the existing AI limiter
**Requirement**: GHS-01, GHS-03

**Tools**: MCP: NONE. Skill: `golang-security`.

**Done when**:
- [ ] Suggestion for accented, long and empty titles
- [ ] Invalid names (spaces, leading dot, over length) are `valid:false` without a GitHub call
- [ ] A taken name is `available:false`
- [ ] Rate limited like the other builder routes
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T14: `CreateSession` creates the repository, last and non-fatal

**What**: Accept optional `github_repo_name`. When sync is eligible, create the private empty repository after the session, the workspace and the initial snapshot succeeded; insert the `builder_repos` row (`pending`). A creation failure leaves a usable session with `state='failed'` and a reason code; a name taken in the meantime is `failed`/`repo_name_taken`. No name means the suggestion.
**Where**: `internal/dashboard/builder_handlers.go`, `internal/dashboard/builder_handlers_test.go`
**Depends on**: T2, T7, T13
**Reuses**: `createPublishRepo` pieces, `GetGitHubConfig`, session view
**Requirement**: GHS-01, GHS-02, GHS-03

**Tools**: MCP: NONE. Skill: `golang-error-handling`.

**Done when**:
- [ ] Eligible: row created, repository link returned
- [ ] Not eligible (GitHub missing, no organization, sync off): session created exactly as today, no row
- [ ] Name taken: session exists, state `failed`, reason `repo_name_taken`, nothing created on GitHub
- [ ] The existing create-failure cleanup is unchanged (no repository is created before it can fail)
- [ ] Closing the dialog before confirming creates nothing (no request is sent)
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T15: Create or retry a repository, and retry a sync

**What**: `POST /api/builder/sessions/{id}/repo` (owner only; body `{name}`; creates the repository for a project without one, or recreates after a `repo_name_taken` failure) and `POST /api/builder/sessions/{id}/repo/sync` (retry: resets attempts for `failed`; for `diverged` it reads GitHub and returns the row to `pending` only when `orbit/work` is back at the recorded `remote_sha`, otherwise 409 `diverged` and nothing is written; pokes the engine).
**Where**: `internal/dashboard/builder_github.go`, `internal/dashboard/builder_github_test.go`, routes in `internal/server/server.go`
**Depends on**: T14, T10
**Reuses**: T14 creation code, T7 store, `ResolveAppRole`-style access checks used by publish
**Requirement**: GHS-11, GHS-13

**Tools**: MCP: NONE. Skill: `golang-security`.

**Done when**:
- [ ] A project from before the feature gets a repository and is backfilled turn by turn
- [ ] A project that was already published by the previous flow (linked frontend app, repository from publish) is rejected with a clear reason (GHS-20)
- [ ] A user who is not the owner gets 404 as the other builder routes do (`GetSession` filters by `owner_user_id`; there is no administrator access)
- [ ] Retry on `diverged` never writes to GitHub (it only reads; it resumes the sync only when `orbit/work` is back at the recorded `remote_sha`)
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T16: Repository fields in the session view [P after T7]

**What**: Add `repo: {url, state, reason, synced_at, synced_turn_seq}` (null when there is none) to `newBuilderSessionView`.
**Where**: `internal/dashboard/builder_handlers.go` (view), store load of the repo row, tests
**Depends on**: T7
**Reuses**: session view and list queries
**Requirement**: GHS-11, GHS-18

**Tools**: MCP: NONE. Skill: NONE.

**Done when**:
- [ ] List and detail include the fields; a session without a repo shows `null`
- [ ] No N+1 query on the list endpoint
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T17: First publish reuses the project repository

**What**: For a session with a `builder_repos` row: no `CreateEmptyRepo`; run the sync inline until caught up (or refuse with a fixed reason); `FastForwardRef` of `main` to the remote head of `orbit/work`; create the frontend app linked to the existing repository, deploy key and Render service in that order; `published_sha` = remote sha of `main`. A session with a linked frontend app and no row keeps the previous flow untouched. A session with neither a row nor an app is refused with `no_repository`.
**Where**: `internal/dashboard/builder_publish.go`, `internal/dashboard/builder_publish_test.go`
**Depends on**: T1, T5, T7, T11, T14
**Reuses**: `CreateFrontendApp`, `setupSync`, `attemptDeploy`, the advisory lock, `abandonFirstPublish` (now archives only what publish itself created, never the project repository)
**Requirement**: GHS-08, GHS-09, GHS-20

**Tools**: MCP: NONE. Skill: `golang-error-handling`, `golang-security`.

**Done when**:
- [ ] Publish creates no repository and exactly one frontend app pointing at the project repository
- [ ] The Render service is created after `main` moved
- [ ] Behind work branch: synced inline then published; if it cannot be synced, a fixed-reason 409
- [ ] `main` moved by someone else: `remote_moved` 409, nothing overwritten
- [ ] Legacy session (app, no row): previous behavior, same tests as today still green
- [ ] Publish failure keeps the project repository and its history untouched
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T18: Republish is a fast-forward of `main`

**What**: For a session with a row and a linked frontend app: sync inline, `FastForwardRef` of `main`, update `published_sha`; Render auto-deploys on the push. Mirrored turns never move `main`.
**Where**: `internal/dashboard/builder_publish.go`, `internal/dashboard/builder_publish_test.go`
**Depends on**: T17
**Reuses**: T17 sync-then-move helper
**Requirement**: GHS-08, GHS-09

**Tools**: MCP: NONE. Skill: `golang-testing`.

**Done when**:
- [ ] A turn followed by no publish leaves `main` unchanged (test asserts no write to `main`)
- [ ] Publish then moves `main` to the work head with `force:false`
- [ ] `remote_moved` 409 as today
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T19: `github_sync` setting [P after T6]

**What**: Read and write `builder_settings.github_sync` (`auto` or `off`), superadmin only, through the existing builder settings handler; audit-logged like the other settings.
**Where**: `internal/dashboard/builder_settings*.go` and tests
**Depends on**: T6
**Reuses**: the existing settings validation and audit path
**Requirement**: GHS-17

**Tools**: MCP: NONE. Skill: `golang-security`.

**Done when**:
- [ ] Non-superadmin cannot write
- [ ] Invalid value is a 400 in English
- [ ] Default is `auto`
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T20: Metrics and structured logs for the sync

**What**: Counters `builder_github_sync_total{result}` and `builder_github_write_requests_total`, gauge `builder_github_sync_pending`, a duration histogram, one structured log per attempt with session id, turn seq, reason code and attempt, and a warning for a session `pending` over 15 minutes. No token and no GitHub response body in any log line.
**Where**: `internal/githubsync/`, registration next to the existing Prometheus metrics in `internal/server`
**Depends on**: T10
**Reuses**: the existing Prometheus registry
**Requirement**: GHS-14 (no leakage), design section 7

**Tools**: MCP: NONE. Skill: NONE.

**Done when**:
- [ ] Metrics appear on `/metrics` and move in a test run
- [ ] A test greps the captured log output for the fake token and finds nothing
- [ ] Full gate passes

**Tests**: integration
**Gate**: full

---

### T21: Frontend API hooks and types

**What**: Types and hooks for `status`, `repo-name` (suggestion and availability), create repository, retry sync, and the `repo` field of the session; the session polling refreshes the repo state.
**Progress 2026-11-21**: the types (`BuilderRepo`, `BuilderGitHubStatus`, `BuilderRepoNameResult`, `github_sync`, `github_repo_name`) and the `useBuilderGitHubStatus` and `useBuilderRepoName` hooks are done. The create-repository and retry-sync hooks wait for T15's routes, which now exist: both answer the `BuilderRepo` shape of `repo` (201/202) or `{error, reason}` (400/409/502), so the hooks need no new type.
**Where**: `internal/dashboard/ui/src/lib/api.ts` and its tests
**Depends on**: T12, T13, T15, T16
**Reuses**: the existing React Query patterns and `useCreateBuilderSession`
**Requirement**: GHS-01, GHS-07, GHS-11, GHS-19

**Tools**: MCP: NONE. Skill: `vercel-react-best-practices`.

**Done when**:
- [ ] Every mutation has `onError` with `toast.error(error.message)` (AGENTS.md section 5)
- [ ] `status` is fetched through one shared hook, not ad hoc per component
- [ ] Frontend gate passes

**Tests**: unit
**Gate**: frontend

---

### T22: Repository name step in the new-project dialog

**What**: A step before the briefing with the pre-filled suggestion, the organization shown, debounced availability check, inline errors, and "Continue". Not shown when sync is not eligible. Closing the dialog sends nothing.
**Where**: `internal/dashboard/ui/src/components/patterns/NewBuilderSessionDialog.tsx`, test, `en.json`, `pt-BR.json`
**Depends on**: T21
**Reuses**: dialog structure, shadcn form components
**Requirement**: GHS-01, GHS-03, GHS-16

**Tools**: MCP: NONE. Skill: `shadcn`, `ui-ux-pro-max`, `fixing-accessibility`.

**Done when**:
- [ ] Suggestion appears, can be edited, a taken name shows the error and keeps the step
- [ ] Not eligible: the step does not appear and the dialog behaves as today
- [ ] Both locales have every new key
- [ ] Frontend gate passes

**Tests**: unit
**Gate**: frontend

---

### T23: Publish button gating, and the `upToDate` check

**What**: Disable Publish with a localized reason when GitHub is not configured or has no organization, or when the project has no repository and was never published (**deferred, see the note below**), or when no deploy provider is configured and the project is not yet published; superadmin gets a link, others the "ask an administrator" text. Follows `status` refreshes without a reload. **Also verify the `upToDate` comparison** (`published_sha` is a GitHub sha, `head_sha` is local): make it compare against the mirrored remote sha of the head and fix it if it is wrong.
**Where**: `internal/dashboard/ui/src/components/patterns/builder/SessionActions.tsx`, `builderModel.ts`, test, `en.json`, `pt-BR.json`
**Depends on**: T21
**Reuses**: the existing `disabledReason` chain and `reasonId` accessibility wiring
**Requirement**: GHS-19, GHS-08

**Result of the `upToDate` check (2026-11-21)**: it was a bug [Certo]. `RecordPublish` stores the GitHub commit returned by `CommitTree` in `published_sha`, while `head_sha` is the local sha, so the old comparison could never be true. Fixed by comparing `published_sha` with `repo.head_remote_sha` (new field of the repo block: `builder_repos.remote_sha` while `synced_sha = head_sha`, empty while the mirror is behind). A project published by the previous flow has no mirror, so it is never "up to date" and Publish stays available. Tests for both outcomes are in `SessionActions.test.tsx`.

**Deferred**: the "no repository and never published" reason (GHS-08.3). Today the publish route still creates the repository, so disabling the button in the UI would block projects the server accepts. It lands with T17 (Publish stops creating repositories) and T15 (the "Create repository" action it points to).

**Tools**: MCP: NONE. Skill: `fixing-accessibility`, `vercel-react-best-practices`.

**Done when**:
- [ ] One test per disabled reason, for a superadmin and for a regular user
- [ ] Connecting a provider enables the button on the next refresh
- [ ] The result of the `upToDate` check is written down (bug or not) with a test either way
- [ ] The server-side 409 reasons are still handled
- [ ] Frontend gate passes

**Tests**: unit
**Gate**: frontend

---

### T24: Repository chip, notice and actions in the builder

**What**: A chip with the link and the sync state (`synced`, `pending`, `failed`, `diverged`, `off`) and the time of the last sync; a persistent, dismissible-per-session notice when the project is not saved to GitHub (with the role-aware link or text); "Retry" for `failed`; "Check and resume sync" for `diverged` (PR #104); "Create repository" for a project without one; the per-turn remote commit link (P3, GHS-18) when available.
**Where**: `internal/dashboard/ui/src/components/patterns/builder/` (new `RepoStatus.tsx`, header wiring), `BuilderPage.tsx`, tests, `en.json`, `pt-BR.json`
**Depends on**: T21
**Reuses**: existing builder header and notice patterns
**Requirement**: GHS-07, GHS-10, GHS-11, GHS-13, GHS-18

**Tools**: MCP: NONE. Skill: `ui-ux-pro-max`, `fixing-accessibility`.

**Done when**:
- [ ] Each state renders its own message; `diverged` explains that Orbit stopped and nothing was overwritten
- [ ] Superadmin sees the link to `/integracoes/github`; others see "ask an administrator"
- [ ] Retry and Create repository call the hooks of T21
- [ ] Both locales complete
- [ ] Frontend gate passes

**Tests**: unit
**Gate**: frontend

---

### T25: `github_sync` toggle on the GitHub integration page

**What**: A switch (auto / off) with an explanation that each project creates a private repository in the organization and that nothing is deleted when turned off.
**Where**: `internal/dashboard/ui/src/pages/GitHubIntegrationPage.tsx`, test, `en.json`, `pt-BR.json`
**Depends on**: T19, T21
**Reuses**: the page's existing sections and the settings hook
**Requirement**: GHS-17

**Tools**: MCP: NONE. Skill: `shadcn`, `fixing-accessibility`.

**Done when**:
- [ ] Reads and writes the setting, with `onError` toast
- [ ] Visible to superadmins only
- [ ] Both locales complete
- [ ] Frontend gate passes

**Tests**: unit
**Gate**: frontend

---

### T26: Record the reversed decision in the parent spec and design [P]

**What**: In `ai-frontend-builder` spec and design, mark the 2026-10-26 decision ("later turns do not push automatically"), the "one commit per publish" row and design section 12 as **superseded by `ai-builder-github-sync`**, with a pointer, so nobody follows the old rule.
**Where**: `.specs/features/ai-frontend-builder/spec.md`, `.specs/features/ai-frontend-builder/design.md`
**Depends on**: None
**Reuses**: the existing decision tables
**Requirement**: spec Assumption 2

**Tools**: MCP: NONE. Skill: NONE.

**Done when**:
- [ ] Each superseded line says what replaced it and where
- [ ] AFB-22 criterion 3 and the "Relationship with GitHub after publish" row are updated

**Tests**: none
**Gate**: none

---

### T27: CHANGELOG, user docs and README rows

**What**: A `[Unreleased]` entry (added, changed: publish no longer creates the repository, fixed: Publish button enabled without configuration); update `docs/docs/ai-frontend-builder.md` (where the project lives, the repository, the branches, what Publish does, what the states mean, how to connect GitHub); README feature-table row mirrored in `i18n/README.pt-BR.md`, `i18n/README.pt-PT.md`, `i18n/README.es.md`. No new environment variable was added, so the configuration table is unchanged.
**Where**: `CHANGELOG.md`, `docs/docs/ai-frontend-builder.md`, `README.md`, `i18n/README.*.md`
**Depends on**: T18, T25
**Reuses**: current sections and wording
**Requirement**: AGENTS.md section 6

**Tools**: MCP: NONE. Skill: NONE.

**Done when**:
- [ ] The behavior change of Publish is stated in the CHANGELOG
- [ ] All four READMEs carry the same row
- [ ] Docs describe `main` versus `orbit/work` and the single-writer rule

**Tests**: none
**Gate**: none

---

### T28: End-to-end verification

**What**: With the local `orbit-beta`-style stack and the test organization: create a project (name step, repository), run three turns (one with no code change), check `orbit/work` has two commits and `main` has the initial commit only, confirm nothing deployed, publish, run another turn (nothing deploys), publish again (new deploy). Then: revoke the installation mid-turn (turn completes, state `failed`, recovers after restore), push by hand to `orbit/work` (state `diverged`, nothing overwritten), disconnect GitHub (notice with role-aware link, Publish disabled), and a legacy published project still republishes.
**Where**: local stack plus the test organization; evidence recorded in the vault dev log (no secrets)
**Depends on**: T10, T15, T18, T22, T23, T24, T27
**Reuses**: the compose stack and procedures already used for the betas
**Requirement**: all GHS requirements, Success Criteria of the spec

**Tools**: MCP: `claude-in-chrome` for the dashboard flow. Skill: `run`.

**Done when**:
- [ ] Every item of the spec's Success Criteria is observed and written down, or recorded as not verified with the reason
- [ ] The full backend gate and the frontend gate pass on the final branch
- [ ] No credential, token or private key appears in any file, log or note

**Tests**: e2e (manual)
**Gate**: full + frontend

---

## Pre-approval validation

### Check 1: Granularity
| Task | One deliverable? | Verdict |
| --- | --- | --- |
| T1 | one spike with four measurements, one output | OK |
| T2 | one exported method | OK |
| T3 | one pure package (hash + diff), both pure | OK |
| T4 | one client method | OK |
| T5 | one client method | OK |
| T6 | one DDL change set | OK |
| T7 | one store file | OK |
| T8 | one engine behavior (mirror) | OK |
| T9 | one engine behavior (failure model) | OK |
| T10 | one runner and its wiring | OK |
| T11 | one refactor | OK |
| T12 | one endpoint | OK |
| T13 | one endpoint (two query modes of one resource) | OK |
| T14 | one handler change | OK |
| T15 | two small endpoints that share one creation path | OK, split if it grows |
| T16 | one view field | OK |
| T17 | one publish path | OK |
| T18 | one publish path | OK |
| T19 | one setting | OK |
| T20 | one observability change | OK |
| T21 | one api module | OK |
| T22 to T25 | one UI surface each | OK |
| T26 to T28 | one doc change, one doc change, one verification | OK |

### Check 2: Diagram versus `Depends on`
| Task | `Depends on` | In diagram |
| --- | --- | --- |
| T7 | T6 | T6 → T7 |
| T8 | T3, T4, T7 | arrows into T8 |
| T9 | T8 | T8 → T9 |
| T10 | T9, T1 | T9 → T10, T1 → T10 |
| T12 | T6 | T6 → T12 |
| T13 | T2 | T2 → T13 |
| T14 | T2, T7, T13 | arrows into T14 |
| T15 | T14, T10 | T14 → T15, T10 → T15 (Phase 4 after Phase 3) |
| T16 | T7 | T7 → T16 |
| T17 | T1, T5, T7, T11, T14 | arrows into T17 |
| T18 | T17 | T17 → T18 |
| T19 | T6 | T6 → T19 |
| T20 | T10 | T10 → T20 |
| T21 | T12, T13, T15, T16 | arrows into T21 |
| T22, T23, T24 | T21 | T21 → each |
| T25 | T19, T21 | both |
| T27 | T18, T25 | both |
| T28 | T10, T15, T18, T22, T23, T24, T27 | listed under the diagram |
| T1 to T6, T11, T26 | None | start nodes |

### Check 3: Test co-location
| Task | Layer | Required test | `Tests` field | OK |
| --- | --- | --- | --- | --- |
| T2, T4, T5 | GitHub client | unit | unit | OK |
| T3, T8, T9 | githubsync pure and engine | unit | unit | OK |
| T7, T10, T11 to T20 | Postgres, handlers, runner | integration | integration | OK |
| T6 | DDL | none (exercised by T7) | none | OK |
| T21 to T25 | Frontend | unit | unit | OK |
| T1, T26, T27 | measurement and docs | none | none | OK |
| T28 | whole feature | manual e2e | e2e (manual) | OK |

`[P]` flags: T2, T3, T4, T5, T11, T26 have no DB tests and no shared files except T2, T4, T5 which all edit `internal/github/writer.go`: **run them one after another, not in parallel**, or merge conflicts will cost more than the saved time. T12, T13, T19 touch `builder_github.go` or settings and need the shared database: not parallel with each other.
