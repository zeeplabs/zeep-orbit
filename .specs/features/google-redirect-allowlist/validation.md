# Google Login Redirect Allowlist — Validation

**Date**: 2026-12-09
**Branch**: `fix/google-redirect-allowlist` (local, not pushed — see disclosure note in `spec.md`)
**D1**: applied as recommended (empty allowlist denies every `redirect`).

## Gates

| Gate | Result |
| --- | --- |
| `go build ./...`, `go vet ./...`, `gofmt -l` (changed files) | Clean |
| `go test -p 1 -parallel 4 ./...` (Postgres 16 local, `TEST_DATABASE_URL` + `DASHBOARD_BOOTSTRAP_SECRET`, as in CI) | All packages pass. `internal/dashboard` took 550s locally (passed alone with `-timeout 30m`; in a run sharing Docker with the e2e server it hit the default 10m limit). The first run without `DASHBOARD_BOOTSTRAP_SECRET` failed only the webhook tests in `internal/server` (missing encryption key, expected). |
| `internal/redirectallow` unit tests | Pass (parse valid/invalid tables, match table with ~65 bypass/edge cases, limits, FromConfig) |
| `internal/auth` redirect tests (`google_redirect_test.go`) | Pass (16 subtests; no outbound call on any rejection) |
| `internal/dashboard` redirect tests (`app_providers_redirect_test.go`) | Pass (unit + integration on all 3 write paths) |
| `internal/docs` | Pass |
| `npx tsc -b` | No errors |
| `npm test` | 35 files, 328 tests passed |
| `npm run build` | OK (usual chunk-size warning) |
| Locale JSON check | OK |
| Playwright `app-login-redirects` (chromium) | Pass |
| Playwright full chromium project | 59 passed, 6 skipped, 1 failed: `app-users.spec.ts` phone round-trip. Re-run of `app-users` alone: 4/4 passed. Flaky and unrelated (Users tab, not touched). |

## Manual checks (T7)

Local server (`zeep serve`, own DB), app `manualapp` with Google configured with a dummy client:

| # | Check | Result |
| --- | --- | --- |
| 1 | Create app with `redirect_allowlist: ["http://evil.example/"]` | `400 invalid redirect_allowlist entry "http://evil.example/": http is only allowed for 127.0.0.1, [::1] and localhost; use https`; no app created |
| 2 | Empty allowlist, `login?redirect=https://orbit-redirect-test.invalid/` | `400 redirect URL not allowed`, no `Location` |
| 3 | Empty allowlist, login without `redirect` | `302` to Google (unchanged) |
| 4 | Allowlist `http://127.0.0.1:*/cb/*`, `redirect=http://127.0.0.1:53127/cb/Zx9_aB-3` | `302` to Google, state carries the redirect |
| 5 | Same list, `http://localhost:53127/cb/abc` | `400` |
| 6 | Same list, `http://127.0.0.1:1@evil.example/cb/abc` | `400` |
| 7 | Entry removed after step 4, callback with step 4's state | `400 redirect URL not allowed`, no `Location`, no code exchange |
| 8 | Logs | `rejected redirect for app "manualapp" to "http://localhost:53127"` (scheme+host only, no path/nonce) |

**Not verified**: a full Google sign-in delivering a real JWT to a loopback listener. No real Google OAuth client was available locally. The callback success path is unchanged code; the redirect check before it is covered by tests and check 7. Validate once in staging with the desktop client before release.

## Deviations from spec/design

- UI loads `redirect_allowlist` even while Google is disabled (other Google fields are only loaded when enabled), so saving the Login tab with Google off does not wipe the stored list. `allowed_domains` keeps its existing behavior (out of scope).
- `.agents/skills/orbit-usage/references/rest-api.md` not edited: it is a vendored third-party skill with an upstream hash in `skills-lock.json` (AGENTS.md §9). Update upstream in `zeeplabs/zeep-orbit-agent-skills` instead.
- Also fixed (found during T3): `PUT /dashboard/api/apps/{id}` wrote `auth_email_enabled` before validating `auth_providers`, so a rejected payload half-applied. Merge + validation now run before any write. In CHANGELOG under Fixed.

## Independent review (2026-12-09)

| Severity | Finding | Action |
| --- | --- | --- |
| High | Non-ASCII hosts accepted: Go `strings.ToLower` folds `İ` (U+0130) to ASCII `i`, so `https://fİxed.example.com` matched `https://fixed.example.com` while browsers resolve it to a different (punycode) domain. Same for saved entries. | Fixed: hosts must be ASCII in `ParsePattern` and `Match`; tests added and confirmed to fail without the fix. |
| Medium | CHANGELOG told admins to fill a dashboard field that only exists after the upgrade. | Rewritten: pre-configure via `PUT .../auth/providers` before upgrading, or accept a short window. |
| Low | An invalid stored entry (e.g. pre-configured via API) blocks later Google saves with 400. | Documented in the CHANGELOG migration note. |
| Low | `orbit-usage` skill reference not updated. | Kept out on purpose (vendored skill); update upstream. |
| Nit | Log has no level; one line per rejected request. Merge reads `current` before `UpdateApp`. e2e selects Google switch by index (switches have no accessible name). | Not changed. |

## Real Google sign-in (2026-12-09)

Local `zeep serve` built from `2749bf6`, own Postgres, app `redirtest`, Google OAuth test client (consent screen in Testing), allowlist `http://127.0.0.1:*/cb/*`, `allowed_domains: [starbem.app]`. A loopback listener on a random port and per-login nonce stood in for the desktop client (RFC 8252); the page read `location.hash` and posted it back to the listener.

| # | Case | Result |
| --- | --- | --- |
| 1 | Login with loopback redirect | JWT delivered to `127.0.0.1:<port>/cb/<nonce>`; claims `role=member`, correct email |
| 2 | Repeat with new port and nonce | JWT delivered; `GET /{app}/auth/me` = 200 |
| 3 | Login started while allowed, allowlist cleared before the Google callback | Callback `400 redirect URL not allowed` in 8 ms (no code exchange; exchanges took ~330 ms), nothing reached the listener, `last_sign_in_at` unchanged |
| 4 | `allowed_domains` set to another domain | Listener received `#error=Email domain not allowed`, no token |
| neg | `.invalid`, `localhost` not listed, empty nonce, `@` userinfo, non-ASCII host | `400` at login, no redirect to Google |
| log | Rejections | Scheme and host only, e.g. `http://127.0.0.1:57299` |

Found during this run:

- **Pre-existing, not part of this fix:** `GET /{app}/auth/me` answers 404 for apps with only Google enabled. `Me` goes through `appWithEmail` (`internal/auth/handler.go`), which requires the email provider. Google-only apps (e.g. a desktop client) cannot read the current user. Case 2 enabled email on the test app to validate the token. Track separately (related to #80).
- **Fixed:** `RedactedTarget` lowercased the host with `strings.ToLower`, so a rejected `127.0.0.İ` was logged as the lookalike `127.0.0.i`. It now lowercases ASCII only.
