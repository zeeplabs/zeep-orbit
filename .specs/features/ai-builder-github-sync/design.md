# AI Builder GitHub Sync Design

> Status: **Draft, 2026-11-19. Not approved.** Implements `spec.md` of this folder. Facts below marked **[Certo]** were read in the code on 2026-11-19, **[Provável]** are inferences, **[Incerto]** must be proven by the spike (S1) before the dependent task starts.

> **Implementation status (2026-12-01).** Implemented on `develop` for the `v1.12.0-beta.4` candidate (PRs #93 to #104); the beta test script is `beta-test-script.md`, and per-task status is in `tasks.md`. The Draft status above is kept as history. **Nothing here was observed against a real GitHub organization yet.** What differs from this spec as written:
> - **Default is `off`, not `auto`** (Assumption 8, GHS-17): `builder_settings.github_sync` is `off` until a superadmin sets it to `auto` in **Integrations → AI Builder → "Save AI Builder projects to GitHub"** (not on the GitHub integration page). No settings row also means `off`.
> - **GHS-08.3** (deviation): Publish answers `no_repository` only when the sync is `auto` and GitHub is ready; a project with no repository row and the sync `off` keeps the previous flow (the repository is created at the first Publish); a project that already has a row while the sync is `off` is refused with `sync_off`.
> - **`main`** is created with the project's first (template) commit on the first sync pass and afterwards moves only on Publish, by fast-forward with `force:false`. An empty repository gets a `.orbit-init` placeholder commit first ("Initialize repository").
> - **`diverged` retry is read-only** (#103): the repository goes back to `pending` only when `orbit/work` is at the recorded `remote_sha`; otherwise 409 `diverged` and nothing is written. A divergence found on the first push has no recorded `remote_sha` and cannot be resumed.
> - **Routes are owner-only** (`GetSession` filters by `owner_user_id`); there is no administrator access.
> - **S1 spike (T1) was dropped** for the beta (decision 2026-11-30); what it would have measured (write limits, default branch of an empty repository) is measured with the beta test script.
> - **Not built:** the per-turn commit link (GHS-18, T24).

## 1. What already exists and is reused

| Piece | Where | Used for |
| --- | --- | --- |
| GitHub App config singleton (`org_login`, `installation_id`) | `internal/dashboard/github_config*.go` | Eligibility, owner of every repository. **[Certo]** |
| Installation token cache, `Client` | `internal/github/{client,token}.go` | Every GitHub call. **[Certo]** |
| `CreateEmptyRepo`, `repoExists` (unexported), `branchHead`, `createBlob(s)`, `createRef`, `updateRef`, `bootstrapEmptyRepo`, `ErrRemoteMoved`, `ErrRepoNotFound`, `ErrRepoExists` | `internal/github/writer.go` | Repository and commit writing. `CommitTree` builds the tree **from scratch** (no `base_tree`) **[Certo]**. |
| Publish orchestration, advisory lock `builder-publish:<session>`, `treeExcluded`, size limits, `freeSlug`, `createPublishRepo` | `internal/dashboard/builder_publish.go` | Exclusions, limits, naming, lock, first-publish pipeline (frontend app, deploy key, Render). **[Certo]** |
| Builder archive of a tree at a commit | `sandbox.Archive(ctx, sessionID, sha)` (wrapped by `NewRestoring`) | Reading the tree of any commit. Today `readPublishTree` passes `sha=""` (HEAD). **[Certo]** |
| Turn tips and snapshots | `builder_turns.commit_sha`, `builder_snapshots`, `builder_sessions.head_sha` | What to mirror. **[Certo]** |
| Render service creation | `internal/deploy/render/render.go` | No `branch` field is sent: Render uses the repository default branch, which is always `main` (maintainer decision). `AutoDeploy: "yes"`. **[Certo]** |
| `DeployProvider` interface | `internal/deploy/` | `CreateService` and `DeleteService` only. No manual deploy. **[Certo]** |

## 2. Architecture

```
 new-project dialog ──(name)──► CreateSession ──► builder Init (turn 0) ──► CreateRepository (last, non-fatal)
                                                                                   │
                                                                          builder_repos row (state=pending)
                                                                                   │
 turn finishes ─► builder_sessions.head_sha moves ─────────────────────────────────┤  (nothing to call:
                                                                                   ▼   the engine derives work)
                                          ┌───────────────── sync engine (every replica, polls) ────────────────┐
                                          │ pick session: repo exists, state=pending, no active turn,           │
                                          │ head_sha <> synced_sha, next_attempt_at <= now                      │
                                          │ take advisory lock builder-repo:<session>  (shared with publish)    │
                                          │ for each unmirrored turn tip, in order:                             │
                                          │   verify remote head == last pushed (else diverged)                 │
                                          │   diff tree(prev tip) vs tree(tip)  ← two builder archives          │
                                          │   blobs for changed files → tree(base_tree) → commit → ref (ff)     │
                                          │   record builder_repo_commits + advance synced_sha  (one tx)        │
                                          └─────────────────────────────────────────────────────────────────────┘
                                                      │ GitHub: branch orbit/work of <org>/<repo>
 Publish ─► lock ─► sync inline until caught up ─► fast-forward main to orbit/work ─► (first) frontend app + Render service
```

Three principles, all from `spec.md`: Postgres stays the durable copy and restore source (Assumption 1); the sandbox never sees a GitHub credential (Assumption 7); no state lives in process memory (AGENTS.md section 4, multiple non-sticky replicas).

## 3. Key decisions

### 3.1 The work is derived from state, not from events
The engine does not get called when a turn ends. It polls for sessions whose repository is behind (`builder_sessions.head_sha <> builder_repos.synced_sha`) and that have no active turn. A crash, a restart or a second replica cannot lose a wake-up, because there is none to lose. A cheap in-process `Poke` after a turn (like `Worker.Poke`) only shortens latency on the replica that ran the turn. Polling interval: 3 s idle.

### 3.2 One GitHub commit per turn, built incrementally
The mirror unit is the **turn tip** (`builder_turns.commit_sha`, a revert is a turn of kind revert with its own tip **[Incerto: confirm in `internal/agent/store/revert.go`]**), not the intermediate checkpoint commits inside a turn.

For tip `T` with previous mirrored tip `P` (both local sha):
1. Read the trees of `P` and `T` with `sandbox.Archive(sessionID, sha)`. Apply `treeExcluded` and the publish size limits to both.
2. Compute each file's git blob sha locally (`sha1("blob <len>\0" + content)`) and its mode. The change set is the paths whose blob sha or mode differ, plus deletions.
3. No change set (the turn only touched excluded files) means nothing is pushed and `P` simply advances to `T` (GHS-04.2).
4. Otherwise: `createBlob` for added or modified files only; `POST /git/trees` with `base_tree` = the tree of the remote head and entries for the change set (deleted paths with `sha: null`); `POST /git/commits` with parent = remote head; `PATCH /git/refs/heads/orbit/work` with `force: false`.

Diffing in Orbit (not in the builder) means **no builder change and no Orbit-builder version skew** (the builder image is released separately). Cost: two in-cluster archive downloads per turn, bounded by the publish tree limit (80 MiB). A new `Client.CommitIncremental` replaces `CommitTree` for the mirror; `CommitTree` stays for the legacy publish path (section 3.7).

**Idempotency.** The commit message ends with a trailer `Orbit-Commit: <local sha>`. Before pushing, the engine reads the remote head: if its message carries the trailer of the tip being mirrored, the push already happened and the engine only records it. This closes the crash window between GitHub and Postgres.

### 3.3 Rate budget (answers Open Question 5)
GitHub documentation (read 2026-11-19, [Certo] for the numbers, [Incerto] for which endpoints count):
- Primary, installation token: 5,000 requests/hour; 15,000 for Enterprise Cloud organizations; non-GHEC grows by 50/hour per repository and per user above 20, capped at 12,500.
- Secondary: **no more than 80 content-generating requests per minute and 500 per hour**; the docs do not list which REST endpoints count. 100 concurrent requests.

Writes per mirrored turn: `N` blobs + 1 tree + 1 commit + 1 ref update = **N + 3**, where `N` is the files that turn changed. Reads (branch head, commit) are cheap against the primary limit.

| Turn changes | Writes/turn | Turns/hour at 500 writes/hour, whole installation |
| --- | --- | --- |
| 5 files | 8 | ~62 |
| 10 files | 13 | ~38 |
| 40 files | 43 | ~11 |
| From scratch, 150-file project (today's `CommitTree`) | 153 | ~3 |

Conclusions: (a) the incremental commit is mandatory (GHS-12), the from-scratch one cannot work per turn; (b) the secondary limit, not the primary one, is the binding constraint, and it is shared by every project in the installation; (c) it is enough for a handful of concurrent builders and not for dozens, so the engine must degrade by **deferring, never dropping or failing the turn**.

Mechanics:
- Blob concurrency ≤ 4 (existing `createBlobs` already limits concurrency).
- On a secondary-limit or 429 response the engine stores a **global** `github_sync_backoff_until` (in `builder_settings`, shared by replicas) from `Retry-After` / `X-RateLimit-Reset` and every session waits (state `pending`, reason `rate_limited`).
- No client-side per-hour cap in v1: a new env var would need README and RELEASE.md entries (AGENTS.md section 8) and a guessed number is worse than measured behavior. The engine logs and counts write requests so the cap can be added from data.
- If the spike shows blobs count much heavier than 1 each, the fallback is **coalescing a backlog** into one commit (several turns, message lists them) when more than 5 turns are pending. This relaxes GHS-04.5 only for catch-up and needs the maintainer's OK then.

### 3.4 Branches and publish
- Repository creation: private, `auto_init: false`, default branch `main` (GitHub's default for new repositories; the repository default is verified in the spike, and set explicitly through the API if the organization default differs).
- First mirror: turn 0 (the template tree) becomes the **initial commit of `main`**, and `orbit/work` is created at the same commit. This makes `main` exist from creation (maintainer decision) and makes every later publish a **fast-forward** of `main` to `orbit/work`. The empty-repository bootstrap already in `writer.go` (placeholder through the Contents API, then the real commit on top) is reused. **[Incerto]** its behavior against live GitHub is flagged in `writer.go`; S1 proves it. History of `main` therefore has two commits before the first publish: the bootstrap and the template. Accepted (maintainer, 2026-11-19).
- Publish: take the lock, run the sync inline until `synced_sha = head_sha` (or refuse), then `PATCH refs/heads/main` to the `orbit/work` remote head with `force: false` through a new `Client.FastForwardRef(owner, repo, branch, sha, expectedCurrent)`. If `main` is not where Orbit left it, refuse with `remote_moved` (409), as today. The first publish then creates the frontend app (linked to the existing repository, no `CreateEmptyRepo`), the deploy key and the Render service, in that order, so the service's first build sees the published code. `published_sha` keeps meaning "the remote sha of `main` after the last publish".
- **Mirrored turns never deploy** because they only write `orbit/work` (Render deploys on pushes to `main`, **[Provável]**: no branch is configured, so it follows the default branch; S1 confirms with a real service).

### 3.5 Divergence
Before each push the engine reads the remote head of `orbit/work` and compares with `builder_repos.remote_sha`. A difference means someone wrote there: state `diverged`, nothing pushed, no automatic retry, notice shown (GHS-10). A 404 on the repository is `failed` with reason `repo_not_found` (GHS-10.3), not `diverged`.

### 3.6 Failure model
| Situation | State | Retry |
| --- | --- | --- |
| Network, 5xx, timeout | `pending`, `github_unavailable` | exponential backoff 15 s ... 15 min, `attempts++` |
| Secondary limit / 429 | `pending`, `rate_limited` | global backoff until GitHub's reset time, attempts not incremented |
| Missing permission (Administration/Contents), installation revoked | `failed`, `permission` | manual (Retry button) |
| Repository deleted or inaccessible | `failed`, `repo_not_found` | manual |
| Remote moved | `diverged` | none |
| Turn tree over limits | `failed`, `tree_too_large` (that turn) | manual |
| 8 consecutive transient failures | `failed`, last reason | manual |
A failure never touches the turn, its lease, its budget or its snapshot. Reasons are fixed codes; raw GitHub bodies go to server logs only (GHS-14).

### 3.7 Legacy path
A session with a linked frontend app and **no** `builder_repos` row was published by the previous flow. It keeps today's `republish` (`CommitTree` with `expectedParent = published_sha`) untouched, and the engine ignores it (GHS-20). Adopting its repository into the sync needs a decision on how to reconcile a `main` that holds tree snapshots, and is a later spec.

## 4. Data model (additive, `provisioner.go` style, `IF NOT EXISTS`)

```sql
CREATE TABLE IF NOT EXISTS zeep_system.builder_repos (
  session_id       UUID PRIMARY KEY REFERENCES zeep_system.builder_sessions(id) ON DELETE CASCADE,
  owner            TEXT        NOT NULL,            -- org login at creation time
  name             TEXT        NOT NULL,
  html_url         TEXT        NOT NULL,
  state            TEXT        NOT NULL DEFAULT 'pending'
                   CHECK (state IN ('pending','synced','failed','diverged','off')),
  reason           TEXT        NOT NULL DEFAULT '', -- fixed code, never a raw error
  synced_sha       TEXT        NOT NULL DEFAULT '', -- last local tip mirrored
  remote_sha       TEXT        NOT NULL DEFAULT '', -- head of orbit/work after that mirror
  synced_at        TIMESTAMPTZ,
  attempts         INT         NOT NULL DEFAULT 0,
  next_attempt_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS builder_repos_due_idx
  ON zeep_system.builder_repos (next_attempt_at) WHERE state = 'pending';

CREATE TABLE IF NOT EXISTS zeep_system.builder_repo_commits (
  session_id  UUID        NOT NULL REFERENCES zeep_system.builder_sessions(id) ON DELETE CASCADE,
  turn_seq    INT         NOT NULL,
  local_sha   TEXT        NOT NULL,
  remote_sha  TEXT        NOT NULL,
  pushed_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (session_id, local_sha)
);

ALTER TABLE zeep_system.builder_settings
  ADD COLUMN IF NOT EXISTS github_sync TEXT NOT NULL DEFAULT 'off' CHECK (github_sync IN ('auto','off')),
  ADD COLUMN IF NOT EXISTS github_sync_backoff_until TIMESTAMPTZ;
```
A session without a row in `builder_repos` has no repository. The 1:1 table keeps `builder_sessions` lean and lets the engine scan only repositories. `builder_repo_commits` serves GHS-18 and the idempotency check.

## 5. Components and files

| File | Change |
| --- | --- |
| `internal/github/writer.go` | Export `RepoExists`; add `CommitIncremental` (blobs for changes, `base_tree`, deletions, trailer, `force:false`) and `FastForwardRef`; keep `CommitTree`. |
| `internal/githubsync/` (new) | Engine: pick, lock, diff, push, record, backoff. Depends on small interfaces (`Store`, `TreeReader`, `Writer`) so it is tested with fakes. Same lock key as publish. |
| `internal/dashboard/builder_handlers.go` | `CreateSession` takes `github_repo_name`, creates the repository **last** and non-fatal (a failure leaves a usable session and `builder_repos.state='failed'`, so the existing create-failure cleanup never has to archive a repository). |
| `internal/dashboard/builder_github.go` (new) | `GET /api/builder/github/status`, `GET /api/builder/github/repo-name`, `POST /api/builder/sessions/{id}/repo` (create or retry with a name), `POST /api/builder/sessions/{id}/repo/sync` (retry). |
| `internal/dashboard/builder_publish.go` | First publish reuses `builder_repos`; no `CreateEmptyRepo`; fast-forward `main`; legacy branch for sessions without `builder_repos`. Refactor `readPublishTree` to `readTreeAt(ctx, sessionID, sha)`. |
| `internal/dashboard/builder_settings*.go` | Expose `github_sync` (superadmin write). |
| `internal/server/server.go` | Start the engine like the agent `Worker`; register routes behind `RequireAuth` and the existing limiter. |
| UI | `NewBuilderSessionDialog.tsx` (name step), `SessionActions.tsx` (publish gating from `/status`), a repository chip and notice in the builder header, a toggle on `GitHubIntegrationPage.tsx`, `lib/api.ts` hooks, `en.json` + `pt-BR.json`. |

`GET /api/builder/github/status` (any authenticated user, no secrets): `{ eligible, reason, org, deploy_configured, can_configure }` where `reason` is one of `ok`, `github_not_configured`, `not_organization`, `sync_off`. It feeds the notice (GHS-07) **and** the publish gating (GHS-19), so there is one source for "what is missing". `can_configure` is true for a superadmin and decides link versus "ask an administrator".

`GET .../repo-name?title=` returns `{suggestion}`; `?name=` returns `{valid, available, reason}`. The suggestion is the slug of the title (`freeSlug` rules, `maxPublishSlugLen`), deterministic, no model call. Availability uses `RepoExists`.

## 6. Security
- The installation token never leaves Orbit; the sandbox is untouched (GHS-14, Assumption 7).
- Repositories are private. Files excluded by `treeExcluded` (`.env*`, `node_modules`, `dist`, `.git`, `.orbit`) are never read for mirroring.
- All new endpoints sit behind `RequireAuth`; creating or retrying a repository requires the session owner or an administrator; `/status` leaks no configuration beyond booleans and the organization login the user is about to see in the name step.
- API error strings in English; the UI localizes by `reason` code. 500s return a fixed message, real errors in logs (AGENTS.md section 4).
- Open Question 6 (secret detection before pushing) is not in this design; it is added as a held state later if the maintainer wants it.

## 7. Observability
Counters `builder_github_sync_total{result}` (`synced|noop|deferred|failed|diverged`) and `builder_github_write_requests_total` (to calibrate the budget), gauge `builder_github_sync_pending` (repositories behind), histogram of sync duration, and one structured log line per attempt (session id, turn seq, reason, attempt; never a token or a response body). A session that stays `pending` for more than 15 minutes is a log warning.

## 8. Test strategy
- Unit, with the existing mock-transport pattern (`AppConfig.HTTPClient`): `CommitIncremental` (only changed blobs, deletions as `sha: null`, trailer, `force:false`, `ErrRemoteMoved`), `FastForwardRef`, blob-sha computation, change-set diff (add, modify, delete, mode change, only-excluded change).
- Engine, with fakes: ordering, no-op turn, crash between GitHub and Postgres (trailer found, no duplicate), divergence, `repo_not_found`, rate-limit backoff shared across sessions, attempts exhaustion, two engines on one session (exactly one pushes).
- Integration on `TEST_DATABASE_URL` (`go test -p 1 -parallel 4`): migrations, due-scan query, lock shared with publish.
- Handlers: create with and without a name, name taken, create failure leaves a usable session, status for superadmin versus user, publish gating, legacy publish unchanged, first publish reusing the repository, `remote_moved` 409.
- Frontend (vitest): name step with validation and availability, publish button disabled per reason, notice with and without link, i18n keys present in both locales.
- **S1 (spike, live test organization, before T-sync):** (1) bootstrap of an empty repository and the resulting history; (2) default branch is `main`; (3) the number of content-generating requests GitHub actually throttles on, by driving 100 turns of 10 files; (4) a push to `orbit/work` does not deploy a real Render service. Output: numbers written into section 3.3 and any change to the plan.

## 9. Risks
| Risk | Mitigation |
| --- | --- |
| Secondary limit hit by several concurrent builders | Defer, never drop; global backoff; metrics; coalescing fallback with the maintainer's OK (3.3) |
| Bootstrap of an empty repository behaves differently on live GitHub | Spike S1 first; it is the first task |
| Render deploys on `orbit/work` | It follows the default branch (no branch is configured, [Certo]); S1 confirms live |
| UI `upToDate` compares `published_sha` (a GitHub sha) with `head_sha` (a local sha), so it can never be equal **[Incerto: read `SessionActions.tsx` line 55 and `RecordPublish`]** | Verify in the tasks phase; with this design `published_sha` stays a remote sha, so the comparison must use the mirrored remote sha of the head |
| Large generated trees (4000 files, 80 MiB) make diffing slow | Same limits as publish; diff is a hash pass, no GitHub calls; the first turn is the largest |
| Repository sprawl in the organization | `github_sync = off` toggle; no automatic deletion |
| A user without access to the GitHub organization cannot open the link | Documented in spec Assumption 10; Orbit does not manage GitHub membership |

## 10. Requirement coverage

| Requirement | Section |
| --- | --- |
| GHS-01, 02, 03 (name step, repository creation, failures) | 3.4, 5 |
| GHS-04, 05, 06 (one commit per turn, non-blocking, exclusions) | 3.1, 3.2, 3.6 |
| GHS-07, 19 (notice, publish gating) | 5 (`/status`) |
| GHS-08, 09, 20 (publish only publishes, no deploy on mirror, legacy) | 3.4, 3.7 |
| GHS-10, 11, 13 (divergence, status/retry, backfill) | 3.5, 3.6, 5 |
| GHS-12 (incremental cost) | 3.2, 3.3 |
| GHS-14, 15, 16 (security, concurrency, i18n) | 6, 3.1, 5 |
| GHS-17 (operator setting) | 4, 5 |
| GHS-18 (turn to commit history) | 4 (`builder_repo_commits`) |
