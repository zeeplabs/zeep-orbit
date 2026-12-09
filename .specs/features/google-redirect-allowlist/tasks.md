# Google Login Redirect Allowlist Tasks

## Execution Protocol (MANDATORY -- do not skip)

Implement these tasks with the `tlc-spec-driven` skill: **activate it by name and follow its Execute flow and Critical Rules.** Do not search for skill files by filesystem path. The skill is the source of truth for the full flow (per-task cycle, sub-agent delegation, adequacy review, Verifier, discrimination sensor).

**If the skill cannot be activated, STOP and tell the user - do not proceed without it.**

---

**Spec**: `.specs/features/google-redirect-allowlist/spec.md`
**Design**: `.specs/features/google-redirect-allowlist/design.md`
**Status**: T1–T7 implemented on local branch `fix/google-redirect-allowlist` (2026-12-09). D1 applied as recommended. Results and deviations: `validation.md`.

> Do not push the branch before the release that ships the fix (see disclosure note in `spec.md`). Commit only when Julio asks.

---

## Test Coverage Matrix

> Guidelines: `AGENTS.md` §3. Pure logic gets unit tests; HTTP handlers follow the existing `internal/auth/handler_test.go` / `internal/dashboard/*_handler_test.go` patterns; dashboard UI has vitest + Playwright.

| Code Layer | Required Test Type | Coverage Expectation | Location Pattern | Run Command |
| --- | --- | --- | --- | --- |
| `internal/redirectallow` | unit (table-driven) | Every parse rule and every edge case in spec; bypass table (userinfo, backslash, `%2F`/`%5C`/`%2E`, dot segments, suffix/prefix hosts, trailing dot, scheme tricks, `//host`, IPv6, default ports) | `internal/redirectallow/redirectallow_test.go` | `go test ./internal/redirectallow/...` |
| `internal/auth/google.go` Login/Callback | unit (httptest, no Google) | Login: allowed → 302 Google; disallowed/empty list → 400 no Location. Callback: valid state with now-disallowed redirect → 400, no exchange (fake exchanger never called) | `internal/auth/google_redirect_test.go` | `go test ./internal/auth/...` |
| Dashboard save validation | integration (real DB, existing pattern) | Create/update/providers endpoint: invalid entry → 400 + message; valid → stored normalized; `[]` clears; absent key keeps stored list | `internal/dashboard/app_providers_test.go`, `apps_store_test.go` | `go test -p 1 ./internal/dashboard/...` |
| Redaction allowlist | unit | `redirect_allowlist` survives `redactAuthProviderSecrets` | `internal/dashboard/apps_store_test.go` | same |
| Docs generator | unit | Updated description text present | `internal/docs/generator_test.go` | `go test ./internal/docs/...` |
| Login tab UI | e2e | Add two URLs, save, reload, see both; clear, save, reload, empty; invalid entry shows toast | `internal/dashboard/ui/e2e/app-login-redirects.spec.ts` | `cd internal/dashboard/ui && npx playwright test app-login-redirects` |

## Gate Check Commands

| Gate Level | When to Use | Command |
| --- | --- | --- |
| Quick | Backend-only task | `go build ./... && go test -p 1 -parallel 4 ./internal/redirectallow/... ./internal/auth/... ./internal/dashboard/... ./internal/docs/... && go vet ./... && gofmt -l <changed .go files>` |
| Full | Task touches UI or locales | Quick + `cd internal/dashboard/ui && npx tsc -b && npm test && npm run build` + JSON check of `en.json`/`pt-BR.json` |
| Build | Feature done | `go test -p 1 -parallel 4 ./...` + Full + Playwright spec above |

---

## Execution Plan

```
Phase 1 (core):      T1
Phase 2 (parallel):  T1 ──┬→ T2 [P] (runtime enforcement)
                          ├→ T3 [P] (save validation + redaction)
                          └→ T4 [P] (docs generator)
Phase 3:             T3 ──→ T5 (dashboard UI + i18n + e2e)
Phase 4:             T2,T3,T4,T5 ──→ T6 (CHANGELOG, docs, release notes draft, skill ref)
Phase 5:             T6 ──→ T7 (manual verification against a local instance)
```

---

## Task Breakdown

### T1: `internal/redirectallow` package

**What**: Implement `ParsePattern`, `ParsePatterns`, `Match`, `FromConfig` exactly per design "Pattern parsing rules" and "Matching rules".
**Where**: `internal/redirectallow/redirectallow.go`, `redirectallow_test.go` (new)
**Depends on**: None
**Reuses**: stdlib only
**Requirement**: GRA-04, GRA-05, GRA-06 (parsing part), GRA-09

**Done when**:
- [ ] Table tests cover every spec edge case and the bypass list; each rejected case asserts `false`/error, each accepted case asserts `true`.
- [ ] `ParsePatterns` normalizes (trim, lowercase scheme+host, dedupe) and enforces 20 entries / 2048 chars.
- [ ] Package has no imports outside stdlib.
- [ ] Gate: Quick.

**Tests**: unit
**Gate**: quick

---

### T2: Enforce allowlist in Google Login and Callback [P]

**What**: In `Login`, reject a non-matching `redirect` with `400 redirect URL not allowed` before `signState`. In `Callback`, re-check right after `verifyState`, before the `error` param, code exchange, user creation and `IssueJWT`; respond with plain `http.Error` (never `redirectOrError`). Warn log with app name + scheme + host.
**Where**: `internal/auth/google.go`; tests in `internal/auth/google_redirect_test.go` (new)
**Depends on**: T1
**Reuses**: `getGoogleConfig`, `checkAllowedDomain` read pattern, `verifyState`
**Requirement**: GRA-01, GRA-02, GRA-03

**Done when**:
- [ ] Login: matching → 302 to `accounts.google.com` with state; non-matching or empty list → 400, no `Location`; no `redirect` → 302 (unchanged).
- [ ] Callback: state signed with a redirect that is not in the current allowlist → 400, exchange function not called (inject a fake via the existing HTTP client field or a small seam; no real Google calls).
- [ ] Existing `google_state_test.go` still passes.
- [ ] Gate: Quick.

**Tests**: unit
**Gate**: quick

---

### T3: Validate and expose the allowlist on save [P]

**What**: Add `validateAuthProviders` in `app_providers.go` (requires `[]string`, runs `ParsePatterns`, writes the normalized list back). Call it in app create (before `CreateApp`), app update (after merge) and `UpdateAppAuthProviders` (after merge). Return `400 {"error": "invalid redirect_allowlist entry \"…\": <reason>"}`. Add `redirect_allowlist` to `appProviderDisplayFields`.
**Where**: `internal/dashboard/app_providers.go`, `internal/dashboard/handler.go` (~957, ~1125), `internal/dashboard/apps_store.go:134`; tests in `app_providers_test.go`, `apps_store_test.go`
**Depends on**: T1
**Reuses**: `mergeAppAuthProviders`, `redactAuthProviderSecrets`
**Requirement**: GRA-06, GRA-07 (backend side), GRA-10 (MCP read via redaction allowlist)

**Done when**:
- [ ] Invalid entry on each of the 3 write paths → 400, nothing persisted, no app created on the create path.
- [ ] Valid list stored normalized; GET returns it; `[]` clears; omitted key keeps the stored list.
- [ ] `orbit_list_app_auth_providers` output includes `redirect_allowlist` (existing MCP test extended or new assertion).
- [ ] Gate: Quick (`-p 1`, uses `TEST_DATABASE_URL`).

**Tests**: integration + unit
**Gate**: quick

---

### T4: Update generated API docs [P]

**What**: Update `/google/login` and `/google/callback` descriptions: `redirect` must match the app's allowlist; mismatch returns `400`; no `redirect` returns JSON.
**Where**: `internal/docs/generator.go:662-678`, `internal/docs/generator_test.go`
**Depends on**: T1 (wording only; can start anytime)
**Requirement**: GRA-10

**Done when**:
- [ ] Test asserts the new description mentions the allowlist.
- [ ] Gate: Quick.

**Tests**: unit
**Gate**: quick

---

### T5: Dashboard Login tab field

**What**: Add "Allowed redirect URLs" textarea, load/save (always send `redirect_allowlist`, even empty), empty-list warning when Google is enabled, server error via toast, dirty-guard field. Add i18n keys to `en.json` and `pt-BR.json`. Playwright spec.
**Where**: `internal/dashboard/ui/src/pages/AppDetailsPage.tsx`, `src/locales/en.json`, `src/locales/pt-BR.json`, `e2e/app-login-redirects.spec.ts` (new)
**Depends on**: T3
**Reuses**: `allowed_domains` handling in the same component; `useFormDirtyGuard`
**Requirement**: GRA-07 (UI side), GRA-08

**Done when**:
- [ ] No hardcoded strings; both locale files valid JSON.
- [ ] E2E: add/save/reload/see; clear/save/reload/empty; invalid entry → toast with server message.
- [ ] Gate: Full + Playwright spec.

**Tests**: e2e
**Gate**: build (for this spec only)

---

### T6: Documentation and release material

**What**:
- `CHANGELOG.md` `[Unreleased]` → `### Security` entry + explicit breaking-change note and migration steps (design "Migration / Rollout"). Keep the wording factual, no exploit walkthrough.
- `docs/en/dashboard/apps.md` and `docs/pt-BR/dashboard/apps.md`: allowlist field, wildcard rules, loopback example.
- `.agents/skills/orbit-usage/references/rest-api.md`: `redirect` must be allowlisted.
- `examples/todo-app`: README/comment saying its origin must be allowlisted.
- README feature tables: no change expected (not a new feature row); confirm, and if a row changes mirror it in the 3 translations (AGENTS.md §6).
**Where**: files above
**Depends on**: T2, T3, T4, T5
**Requirement**: GRA-11

**Done when**:
- [ ] All files updated in the same change set.
- [ ] Gate: Full (docs don't affect build, but locales may).

**Tests**: none
**Gate**: full

---

### T7: Manual verification

**What**: Run Orbit locally with one app with Google configured (test OAuth client). Check:
1. `/myapp/auth/google/login?redirect=https://orbit-redirect-test.invalid/` → 400, no `Location`.
2. Allowlist `http://127.0.0.1:*/cb/*`; start a local listener on a random port; full login → token arrives at `http://127.0.0.1:<port>/cb/<nonce>#token=…`.
3. Remove the entry mid-flow (between login and callback) → callback 400, no token.
**Where**: local only; record results in `.specs/features/google-redirect-allowlist/validation.md`
**Depends on**: T6
**Requirement**: all P1

**Done when**:
- [ ] 3 checks recorded with outcomes.
- [ ] Gate: Build.

**Tests**: manual
**Gate**: build

---

## Parallel Execution Map

```
Phase 1: T1
Phase 2: T2 [P], T3 [P], T4 [P]   (T2/T3 touch different packages; T3 runs DB tests with -p 1)
Phase 3: T5
Phase 4: T6
Phase 5: T7
```

## Requirement Coverage

| Requirement | Tasks |
| --- | --- |
| GRA-01, GRA-02, GRA-03 | T2 |
| GRA-04, GRA-05, GRA-09 | T1 |
| GRA-06 | T1, T3 |
| GRA-07 | T3, T5 |
| GRA-08 | T5 |
| GRA-10 | T3, T4 |
| GRA-11 | T6 |

All 11 requirements mapped.
