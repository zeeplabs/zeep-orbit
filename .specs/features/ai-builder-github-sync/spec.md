# AI Builder GitHub Sync Specification

> Status: **Draft, 2026-11-19. Not approved.** Child of `.specs/features/ai-frontend-builder/`. Requested by the maintainer on 2026-11-19: when the administrator has connected GitHub to Orbit, a project created in the builder gets its repository at creation, and every finished turn is committed and pushed there, so the code is always saved in the administrator's GitHub. Publish stops creating repositories and only publishes to the deploy provider. **The maintainer confirmed on 2026-11-19 that this reverses the parent spec's decision of 2026-10-26 (Assumption 2).** Open Questions 3 to 5 still block the design.

> **Implementation status (2026-12-01).** Implemented on `develop` for the `v1.12.0-beta.4` candidate (PRs #93 to #104); the beta test script is `beta-test-script.md`, and per-task status is in `tasks.md`. The Draft status above is kept as history. **Nothing here was observed against a real GitHub organization yet.** What differs from this spec as written:
> - **Default is `off`, not `auto`** (Assumption 8, GHS-17): `builder_settings.github_sync` is `off` until a superadmin sets it to `auto` in **Integrations → AI Builder → "Save AI Builder projects to GitHub"** (not on the GitHub integration page). No settings row also means `off`.
> - **GHS-08.3** (deviation): Publish answers `no_repository` only when the sync is `auto` and GitHub is ready; a project with no repository row and the sync `off` keeps the previous flow (the repository is created at the first Publish); a project that already has a row while the sync is `off` is refused with `sync_off`.
> - **`main`** is created with the project's first (template) commit on the first sync pass and afterwards moves only on Publish, by fast-forward with `force:false`. An empty repository gets a `.orbit-init` placeholder commit first ("Initialize repository").
> - **`diverged` retry is read-only** (#103): the repository goes back to `pending` only when `orbit/work` is at the recorded `remote_sha`; otherwise 409 `diverged` and nothing is written. A divergence found on the first push has no recorded `remote_sha` and cannot be resumed.
> - **Routes are owner-only** (`GetSession` filters by `owner_user_id`); there is no administrator access.
> - **S1 spike (T1) was dropped** for the beta (decision 2026-11-30); what it would have measured (write limits, default branch of an empty repository) is measured with the beta test script.
> - **Not built:** the per-turn commit link (GHS-18, T24).

## Problem Statement

Today a builder project lives in two places, and neither is the company's GitHub. The working copy is a git repo on the builder volume (a cache). The durable copy is a set of git bundles in Postgres (`zeep_system.builder_snapshots`). A GitHub repository only appears when the user presses Publish for the first time, and then it receives one commit per publish, not the turn history.

That leaves the administrator without the code in their own GitHub until someone publishes, and a project that is never published (or is published once and then changed for weeks) exists only inside Orbit. The administrator also cannot browse, review, fork or back up the code with the tools the company already uses.

Publish also has a defect against its own spec: `ai-frontend-builder` AFB-22 (criterion 4) says the action SHALL be disabled when GitHub or the deploy provider is not configured. Today `SessionActions.tsx` disables it only for archived, builder unavailable, running, awaiting confirmation, nothing to publish, failed build and up to date. The "not configured" case is learned only from the 409 after the click (`github_not_configured`, `deploy_not_configured` in `api.ts`). The button is enabled when it cannot work.

The GitHub App is already configured by the administrator for frontend apps. The pieces to create a repository and write a commit exist (`internal/github`, `internal/dashboard/builder_publish.go`). What is missing is using them at project creation and at the end of every turn, without deploying half-finished work.

## Goals

- [ ] With GitHub configured, a new builder project has a private repository in the administrator's organization before its first plan, with a name the user confirmed or changed.
- [ ] Every turn that changes the code is mirrored to that repository, one GitHub commit per turn, without the user pressing anything.
- [ ] A GitHub failure never fails a turn, never loses work and never blocks building. Postgres snapshots stay the durable copy and the source for restore.
- [ ] Mirroring never deploys. A deploy still happens only when the user publishes.
- [ ] Without GitHub configured, the builder says so, says what to do, and lets a superadmin reach the configuration in one click.
- [ ] Cost of mirroring a turn grows with the files that turn changed, not with the size of the project.

## Out of Scope

| Feature | Reason |
| --- | --- |
| Restoring a session from GitHub instead of Postgres | The mirror can be behind or disagree (Assumption 1). Restore from the repository is a separate spec with its own consistency rules. |
| Two-way sync (importing commits made on GitHub into the session) | The builder is the only writer of its branch (Assumption 4). Resolving a repository that moved is the "separate future feature" already named in `ai-frontend-builder` design §12. |
| Pull requests, branches per feature, merge from the builder | One work branch per project. Collaboration workflow is a different product decision. |
| User (non-organization) GitHub accounts | `CreateEmptyRepo` uses `POST /orgs/{org}/repos` and documents that user accounts are not supported. |
| Deleting a repository when a project is deleted or abandoned | Destructive and outward-facing. At most archive, with confirmation, and not in this spec. |
| Secret scanning of generated code before the push | Valuable, but publish does not do it today either (it only excludes `.env*`). Listed as Open Question 6. |
| Publishing without GitHub | Already a separate spec per `ai-frontend-builder` out-of-scope table. |

---

## Assumptions & Open Questions

| # | Decision | Chosen default | Rationale | Confirmed? |
| --- | --- | --- | --- | --- |
| 1 | Source of truth | Postgres snapshots stay the durable copy and the only restore source. GitHub is a mirror. A turn is "saved" in GitHub only after its sync reports `synced`. | A push can fail (outage, rate limit, permission revoked, repository deleted). If the turn depended on it, a GitHub incident would stop every build. A mirror also lets GitHub be connected later and the history backfilled. | No |
| 2 | **Reverses** `ai-frontend-builder` decision of 2026-10-26 ("later turns do not push automatically") and the design §12 / decision row "one commit per publish". | Turns are pushed automatically, **one commit per turn**, to a **work branch**. Publish no longer pushes a tree: it moves the deploy branch (`main`) to the work branch head. | The old rule existed to avoid deploying half-finished work (every push to `main` auto-deploys on Render, `AutoDeploy: "yes"`). A separate work branch keeps that protection and adds durability. The "Git Data API cost per commit" reason is addressed by GHS-12 (incremental commits). Publish does not create repositories any more: the repository exists from project creation and publish only publishes to the deploy provider. The provider interface has no manual-deploy call (`CreateService` and `DeleteService` only, auto-deploy on push), so keeping a work branch and moving `main` needs no provider change. | **Yes, maintainer, 2026-11-19** |
| 3 | When the repository is created | When the user **confirms the name** on the new-project step, which comes before the briefing. Not when the page opens, not at the first message. | Opening the page and leaving must not create repositories. Creating after the name is confirmed gives the user the "choose the name" moment before the plan, as requested. | No |
| 4 | Branches | `main` is the default and deploy branch and receives only an initial commit and publishes. The work branch is `orbit/work`. The builder is the only writer of `orbit/work`. **The default branch is always `main`** (maintainer, 2026-11-19). | Render deploys from the repository's branch on push. [Incerto] I did not find in `internal/deploy/render/render.go` which branch the service watches. It must be confirmed in the design before the first line of code. | No |
| 5 | Name suggestion | Deterministic, no model call: the slug of the project title (existing `freeSlug` / `maxPublishSlugLen`), checked against GitHub for a clash. The user edits it. A clash with the user's own name is an error asking for another name, never a silent suffix. | A model call for a name costs tokens and can be wrong. The suffix retry in `createPublishRepo` stays only for the publish path that creates a repository without the user choosing. | No |
| 6 | Visibility | Always private. | The generated code may hold values the user typed in chat. | No |
| 7 | Who pushes | Orbit, with the installation token it already holds. The builder sandbox never receives a GitHub credential. | The builder runs on an isolated network by design (`ai-frontend-builder` T10). A token inside it would widen that surface. | No |
| 8 | Operator control | Setting `builder_github_sync`: `auto` or `off`. **Implemented with default `off`** (see the implementation status above); lives in Integrations → AI Builder, not on the GitHub integration page. *(Original text: `auto` as the default when GitHub is configured, on the GitHub integration page.)* | Each project creates a repository in the company's organization. The administrator must be able to turn that off. | No |
| 9 | Projects that exist before this feature | Not touched automatically. A project without a repository shows a "Create repository" action that creates it and backfills the history (GHS-13). | Creating dozens of repositories on upgrade, unasked, is the kind of outward-facing surprise to avoid. | No |
| 10 | Access to the repository | The repository link is shown to the project owner and administrators. Who can open the repository on GitHub is decided by GitHub, not by Orbit. | A project owner may not be a member of the GitHub organization. Orbit does not manage GitHub membership. | No |

**Open questions for the maintainer** (not blocking the draft, blocking the design):

1. ~~Assumption 2: confirm the reversal of the 2026-10-26 decision.~~ Confirmed 2026-11-19.
2. Assumption 4: which branch does the Render service watch? (to be read from `render.go` and the service creation, not guessed)
3. ~~Default branch while the repository has no publish.~~ Decided by the maintainer 2026-11-19: the default branch of every repository is always `main`. Consequence for the design: `main` must exist from creation, so the repository starts with an initial commit on `main` (the empty-repository limitation of the Git Data API already forces one) and `orbit/work` is created from it. Until the first publish `main` holds only that initial commit.
4. `CommitTree` rebuilds the full tree on every call and, for an empty repository, makes a placeholder commit first ("[Incerto, verify against live GitHub]" in `writer.go`). With Question 3 decided, that initial commit on `main` is required rather than an artifact. Still to decide in the design: what it contains (for example a README and `.gitignore`) and whether the existing placeholder behavior is reused.
5. Which rate budget is acceptable for mirroring? An installation has a finite hourly API budget shared with every other GitHub use in Orbit.
6. Should a detected secret in a changed file hold the push (state `held`), as a v1 requirement or later?

---

## User Stories

### P1: Repository at project creation, with the name chosen ⭐ MVP

**User Story**: As a user creating a project in the builder, I want to see and change the repository name before the plan, so that the code lands in a repository I recognize.

**Why P1**: Without the repository there is nothing to mirror to. The name step is the user's only say in how it appears in the company's GitHub.

**Acceptance Criteria**:

1. WHEN GitHub is configured, eligible (organization installation) and `builder_github_sync` is `auto`, AND the user starts a new project THEN the system SHALL show a repository-name step before the briefing, pre-filled with the suggested name (Assumption 5) and the organization it will be created in.
2. WHEN the user confirms a name THEN the system SHALL validate it against GitHub's naming rules and the project's length limit, create a private empty repository in the organization, store the link on the session, and continue to the briefing.
3. WHEN the confirmed name is already taken in the organization THEN the system SHALL keep the user on the step with a localized message and SHALL NOT create anything.
4. WHEN repository creation fails for any other reason (permission, rate limit, organization not found) THEN the system SHALL let the user continue building without a repository, SHALL record the sync state as `failed` with a localized reason, and SHALL offer "Try again".
5. WHEN the user closes the page on the name step without confirming THEN the system SHALL NOT have created a repository.

**Independent Test**: With GitHub configured, start a project, change the suggested name, confirm: the private repository exists in the organization with that name and the project shows its link. Repeat with a name that exists: the step shows the error and no repository is created.

---

### P1: Every finished turn is mirrored ⭐ MVP

**User Story**: As an administrator, I want each turn that changed the code to appear as a commit in the project's repository, so that the code is in our GitHub without anyone remembering to publish.

**Why P1**: This is the durability the feature exists for.

**Acceptance Criteria**:

1. WHEN a turn ends having created a commit (`turn_finished` with a sha) AND the project has a repository THEN the system SHALL push one commit for that turn to `orbit/work`, whose message identifies the turn, and SHALL store the resulting remote sha next to the turn.
2. WHEN a turn changed no file THEN the system SHALL NOT create a commit on GitHub.
3. WHEN the sync runs THEN the turn SHALL already be `completed` (or `limit_reached`) and the user SHALL be able to send the next message; the sync SHALL NOT hold the turn, its lease or its budget.
4. WHEN a sync fails (GitHub error, rate limit, network) THEN the turn SHALL keep its status, the snapshot SHALL stay saved in Postgres, the sync state SHALL become `failed` with a localized reason, and the system SHALL retry with backoff, honoring the rate-limit reset time when GitHub reports one.
5. WHEN several turns are waiting to sync THEN the system SHALL push them in turn order, one commit each, and SHALL NOT skip or reorder.
6. WHEN the user reverts a turn THEN the revert commit SHALL be mirrored like any other turn (history is kept, per the existing revert behavior).
7. WHEN files are mirrored THEN the system SHALL apply the same exclusions as publish (`treeExcluded`: `.git`, `node_modules`, `dist`, `.orbit`, `.env*`) and the same size and file-count limits.

**Independent Test**: Run three turns, one of them changing nothing. The repository shows two commits on `orbit/work` in order. Take GitHub away (revoke the installation) during the third: the turn completes, the state shows `failed`, the next message works; restore access and the commit appears.

---

### P1: No GitHub, clear notice, shortcut ⭐ MVP

**User Story**: As a user, I want to know when my project is not being saved to GitHub and what to do about it, so that I am not surprised later.

**Why P1**: Silence here would look like safety that is not there.

**Acceptance Criteria**:

1. WHEN GitHub is not configured, or the installation is not an organization, or `builder_github_sync` is `off` THEN the builder SHALL show a persistent, dismissible-per-session notice saying the project is saved in Orbit only, and SHALL NOT block creating the project or building.
2. WHEN the viewer is a superadmin THEN the notice SHALL link to the GitHub integration page (`/integracoes/github`) or, when configured but turned off, to the setting.
3. WHEN the viewer is not a superadmin THEN the notice SHALL say that an administrator must connect GitHub, and SHALL NOT show a link the viewer cannot use.
4. WHEN a project already has a repository AND GitHub later becomes unconfigured or loses access THEN the notice SHALL appear, the sync state SHALL be `failed`, and building SHALL continue.

**Independent Test**: With GitHub disconnected, create a project as a superadmin and as a regular user. Both build; the first sees the link, the second sees the "ask an administrator" text.

---

### P1: Publish only publishes, from the project repository ⭐ MVP

**User Story**: As a user, I want Publish to deploy what I built from the repository the project already has, so that Publish is only about going live.

**Why P1**: Without it the feature produces a second, unrelated repository at first publish. This is the change to the existing publish flow: it stops creating repositories.

**Acceptance Criteria**:

1. WHEN the user publishes a project that has a repository THEN the system SHALL NOT create a repository; it SHALL make sure the work branch is fully synced, move `main` to the work branch head, and the existing frontend-app pipeline SHALL create or deploy the service from this repository.
2. WHEN publish runs and the work branch is behind the session head THEN the system SHALL sync the missing turns first and publish the head, or refuse with a localized message if it cannot.
3. WHEN a project has no repository AND was never published THEN publish SHALL be unavailable with the reason "this project has no repository" and the "Create repository" action (GHS-13). Publish SHALL NOT create the repository itself. The ZIP download stays available.
3a. WHEN a project was already published by the previous flow (it has a linked frontend app and a repository created by publish, but no project repository record) THEN publish SHALL keep working for it exactly as today (one tree commit per publish to `main`, `expectedParent` = last published commit), and the sync SHALL be `off` for it. Adopting such a repository into the sync is a separate, later spec (GHS-20).
4. WHEN a turn is mirrored THEN no deploy SHALL start. A deploy SHALL start only when `main` moves.
5. WHEN `main` has been moved by someone outside the builder THEN publish SHALL refuse as today (`remote_moved`, 409) and SHALL NOT overwrite.

**Independent Test**: Create a project (repository exists), run three turns, confirm nothing deployed, publish: `main` equals the work head, one frontend app points at the repository, one deploy ran. Run another turn: nothing deploys. Publish again: a new deploy.

---

### P1: Publish is disabled when it cannot work (bug fix) ⭐ MVP

**User Story**: As a user, I want the Publish button to be disabled, with the reason, when GitHub or a deploy provider is not configured, so that I do not click and get an error.

**Why P1**: Defect against `ai-frontend-builder` AFB-22 criterion 4 (see Problem Statement). The maintainer decided on 2026-11-19 that it is fixed as part of this feature's development, not as a separate earlier fix.

**Acceptance Criteria**:

1. WHEN GitHub is not configured, or its installation has no organization, THEN the Publish button SHALL be disabled with a localized reason, before any click.
2. WHEN no deploy provider is configured and the project is not yet published THEN the Publish button SHALL be disabled with a localized reason, before any click. (A republish of a linked frontend app does not need to read the provider configuration today and SHALL keep working.)
3. WHEN the viewer is a superadmin THEN the reason SHALL link to the integration page that fixes it; otherwise it SHALL say an administrator must configure it.
4. WHEN the configuration changes while the page is open THEN the button SHALL follow it on the next status refresh, without a reload.
5. The 409 reasons (`github_not_configured`, `deploy_not_configured`) SHALL stay as the server-side guard.

**Independent Test**: With no deploy provider connected, open a project that is ready to publish: the button is disabled and names what is missing. Connect the provider: the button enables.

---

### P2: The work branch moved outside the builder

**User Story**: As an administrator, I want Orbit to stop and tell me when someone changed the work branch on GitHub, so that nothing is overwritten.

**Why P2**: A human commit on `orbit/work` breaks the single-writer rule. Pushing with force would destroy it. It is rare but destructive.

**Acceptance Criteria**:

1. WHEN a sync finds that the remote head of `orbit/work` is not the last commit the builder pushed THEN the system SHALL NOT write, SHALL set the state to `diverged`, and SHALL show a localized notice to the owner and administrators.
2. WHILE a project is `diverged` THEN the system SHALL keep saving snapshots to Postgres and SHALL NOT retry the push automatically.
3. WHEN the repository is deleted or the installation lost access (`ErrRepoNotFound`) THEN the state SHALL be `failed` with its own reason, not `diverged`.

**Independent Test**: Push a commit to `orbit/work` by hand, run a turn: no write, state `diverged`, notice visible, the turn completed.

---

### P2: Retry, status and backfill

**User Story**: As a user or administrator, I want to see whether the repository is up to date and to fix a stuck one, so that I can trust the state.

**Why P2**: The mirror is only trustworthy if its state is visible and recoverable.

**Acceptance Criteria**:

1. WHEN a project has a repository THEN the builder SHALL show its link and a sync state: `synced`, `pending`, `failed`, `diverged` or `off`, with the time of the last successful sync.
2. WHEN the state is `failed` THEN the owner or an administrator SHALL be able to trigger a retry.
3. WHEN a project has no repository AND GitHub is available THEN the builder SHALL offer "Create repository" with the same name step, and after creation SHALL push the whole history, one commit per turn, in order (Assumption 9).
4. WHEN a backfill is running THEN new turns SHALL queue behind it and SHALL NOT interleave.

**Independent Test**: A project from before the feature: press Create repository, choose a name; the repository shows one commit per past turn, in order.

---

### P2: Operator control

**User Story**: As an administrator, I want to turn automatic repository creation off, so that Orbit does not create repositories in our organization unless we want it.

**Why P2**: Assumption 8. The original default was on because GitHub was connected on purpose; the implemented default is `off` (a superadmin turns it on).

**Acceptance Criteria**:

1. WHEN a superadmin sets `builder_github_sync` to `off` THEN new projects SHALL NOT get a repository, existing repositories SHALL stop receiving turns (state `off`), and nothing SHALL be deleted.
2. WHEN it is set back to `auto` THEN projects with a repository SHALL catch up from the last synced turn.

**Independent Test**: Turn it off, create a project: no repository and the P1 notice appears. Turn it on: an existing project catches up.

---

### P3: Sync history

**User Story**: As an administrator, I want to see which turn became which GitHub commit, so that I can match a commit to what the agent did.

**Why P3**: Useful for support, not needed for durability.

**Acceptance Criteria**:

1. WHEN a project has synced turns THEN the builder SHALL show, per turn, the remote commit link.

---

## Non-functional requirements

- **GHS-12 (cost)**: WHEN a turn is mirrored THEN the number of GitHub API calls SHALL grow with the files that turn added, changed or removed, not with the project size. Today `CommitTree` builds the tree from scratch and creates a blob per file (up to `maxPublishFiles` = 4000); mirrored as is, a turn on a large project would spend the installation's hourly budget quickly. The design must add an incremental commit (base tree plus changed files) or prove the budget is enough.
- **GHS-14 (security)**: the GitHub token SHALL never be sent to, stored in, or reachable from the builder sandbox. Errors reaching the user SHALL be the generic localized ones; raw GitHub responses stay in server logs only (AGENTS.md section 4).
- **GHS-15 (concurrency)**: sync, backfill and publish for one project SHALL be mutually exclusive (the same advisory-lock approach publish uses today), and a sync SHALL survive a restart of the Orbit process: pending turns are found again from stored state, not from memory (AGENTS.md section 4: multiple replicas, non-sticky).
- **GHS-16 (i18n)**: every new user-facing string SHALL be in `en.json` and `pt-BR.json`.

---

## Edge Cases

- WHEN two Orbit replicas both see a pending turn THEN exactly one SHALL push it.
- WHEN the process stops between creating the GitHub commit and storing its sha THEN the next attempt SHALL find that the remote head already has the turn's commit and SHALL record it instead of pushing a duplicate.
- WHEN a turn's tree exceeds the publish limits THEN the sync SHALL be `failed` with a localized reason for that turn and SHALL NOT block snapshots.
- WHEN a project title produces an empty or invalid slug THEN the suggestion SHALL fall back to a generic valid name the user can edit.
- WHEN the installation is an organization but the app has no Administration permission THEN repository creation SHALL fail with a message naming the missing permission (the existing client already distinguishes it) and building SHALL continue.
- WHEN a project is archived or deleted THEN its repository SHALL be left untouched.

---

## Requirement Traceability

| Requirement ID | Story | Phase | Status |
| --- | --- | --- | --- |
| GHS-01 | P1: Name step before the briefing, suggestion, editable | Design | Pending |
| GHS-02 | P1: Create private repository on confirmed name, link on session | Design | Pending |
| GHS-03 | P1: Name clash and create failure handling | Design | Pending |
| GHS-04 | P1: One commit per turn to `orbit/work`, in order, no empty commits | Design | Pending |
| GHS-05 | P1: Sync never blocks or fails the turn; retry with backoff | Design | Pending |
| GHS-06 | P1: Same exclusions and limits as publish | Design | Pending |
| GHS-07 | P1: Notice when not configured / not eligible / off, with role-aware shortcut | Design | Pending |
| GHS-08 | P1: Publish only publishes: reuses the repository, moves `main`, never creates a repository | Design | Pending |
| GHS-20 | P1: Projects already published by the previous flow keep publishing as today; sync `off` for them | Design | Pending |
| GHS-19 | P1: Publish button disabled with reason when GitHub / deploy provider is not configured (bug fix, delivered with this feature) | Design | Pending |
| GHS-09 | P1: Mirroring never deploys | Design | Pending |
| GHS-10 | P2: Diverged work branch stops the sync, never forces | Design | Pending |
| GHS-11 | P2: Status, retry, link | Design | Pending |
| GHS-12 | NFR: Incremental cost per turn | Design | Pending |
| GHS-13 | P2: Create repository + backfill for existing projects | Design | Pending |
| GHS-14 | NFR: Token never reaches the sandbox; generic errors | Design | Pending |
| GHS-15 | NFR: Mutual exclusion, restart and replica safe | Design | Pending |
| GHS-16 | NFR: i18n en + pt-BR | Design | Pending |
| GHS-17 | P2: `builder_github_sync` operator setting | Design | Pending |
| GHS-18 | P3: Per-turn remote commit link | - | Pending |

**Coverage:** 20 total, 0 mapped to tasks, 20 unmapped (design written, tasks not started).

---

## Success Criteria

- [ ] A project created with GitHub configured has its repository and every code-changing turn on `orbit/work` without the user pressing anything.
- [ ] Taking GitHub away during a turn never changes that turn's status or loses its snapshot.
- [ ] A project that is never published still has all its code in the administrator's GitHub.
- [ ] Zero deploys are caused by a mirrored turn.
- [ ] After a publish, the project has exactly one repository.
- [ ] A turn that changes N files costs a number of GitHub calls proportional to N (measured in the design spike, not assumed).
