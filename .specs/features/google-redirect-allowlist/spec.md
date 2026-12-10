# Google Login Redirect Allowlist Specification

> **Disclosure note:** this spec describes an unfixed vulnerability in a public repository. Do not push it (or any branch containing it) before the fix ships in a release. Follow `SECURITY.md` (private disclosure).

## Problem Statement

`GET /{app}/auth/google/login` accepts any URL in the `redirect` query parameter and, after a successful Google sign-in, `GET /{app}/auth/google/callback` sends the browser to that URL with the app JWT in the fragment (`<redirect>#token=<jwt>`). Nothing checks the destination (`internal/auth/google.go`, `Login` and `Callback`).

An attacker can send a user of any Orbit app with Google login a link on the app's real Orbit host, for example `https://orbit.example.com/myapp/auth/google/login?redirect=https://attacker.example/`. The user sees the real Google consent screen, signs in, and their JWT (valid 1h) lands on the attacker's page. `allowed_domains` does not help: it restricts who may sign in, and the victim is exactly such a user.

The signed OAuth `state` (HMAC with the app JWT secret, 10 min expiry) stops anyone from *changing* the redirect between login and callback, but `Login` signs whatever it receives, so the signature protects an unvalidated value.

Native/desktop clients following RFC 8252 need a legitimate way to receive the token on a loopback listener with a random port (`http://127.0.0.1:<port>/cb/<nonce>`), so a plain exact-match list is not enough.

## Goals

- [ ] No app JWT is ever delivered to a URL that the app's admin did not authorize.
- [ ] Desktop clients can use RFC 8252 loopback redirects with a random port.
- [ ] A request with a disallowed `redirect` fails with a 4xx before any redirect to Google and before any token is issued.
- [ ] Apps that use `redirect` today can be migrated by adding their URLs in the dashboard, with no code change on their side.

## Decisions

| ID | Decision | Rationale |
| --- | --- | --- |
| D1 | **Empty allowlist denies every `redirect`.** No `redirect` param keeps today's behavior (token returned as JSON). | Secure by default. Falling back to "same origin as Orbit" would still let any app on the same host receive another app's token. Breaking change: called out in CHANGELOG/release notes with migration steps. **Confirm before Execute.** |
| D2 | The allowlist lives per app, inside the Google provider config (`auth_providers.google.redirect_allowlist`), next to `allowed_domains`. | Same storage, merge, redaction and registry path as the existing fields. No migration DDL. |
| D3 | Entries are URL patterns, not regexes. Only two wildcards: port `*` (loopback hosts only) and a trailing path segment `*`. | Regexes in admin config are a known source of bypasses. Two narrow wildcards cover the web and RFC 8252 cases. |
| D4 | Validate in `Login` **and** again in `Callback` against the current allowlist. | Removing an entry takes effect for in-flight logins (states live 10 min); defense in depth if the JWT secret ever signs an unvalidated value again. |
| D5 | On rejection, respond with an error and never redirect to the rejected URL (not even with `#error=`). | Redirecting with an error still turns the endpoint into an open redirect. |

## Out of Scope

| Feature | Reason |
| --- | --- |
| Wildcard subdomains (`https://*.example.com`) | Not needed by current callers; widens attack surface. Revisit with a concrete use case. |
| Private-use URI schemes (`com.example.app:/cb`, RFC 8252 §7.1) | No current caller. Separate spec if a mobile client needs it. |
| Binding `state` to the initiating browser (cookie/nonce, one-time use) | Real hardening (login CSRF, state replay) but independent of this fix. Track as follow-up. |
| Refresh tokens for Google login (#76) | Separate issue. |
| Platform (dashboard) Google login | Already restricted to relative paths by `normalizeDashboardReturnPath` (`internal/dashboard/google.go`). |
| Email/password login | Has no redirect parameter. |
| Global/env-var allowlist | Per-app config covers the need; avoids a new undocumented config surface (AGENTS.md §8). |

---

## User Stories

### P1: Reject unauthorized redirect destinations ⭐ MVP

**User Story**: As an app admin, I want Orbit to refuse to deliver my app's tokens anywhere I have not listed, so that a phishing link on my real Orbit host cannot steal my users' sessions.

**Why P1**: This is the vulnerability.

**Acceptance Criteria**:

1. WHEN `GET /{app}/auth/google/login` has a `redirect` that matches no allowlist entry THEN the system SHALL respond `400` with body `redirect URL not allowed` and SHALL NOT redirect to Google.
2. WHEN the app's allowlist is empty or absent AND `redirect` is present THEN the system SHALL reject it as in AC1 (D1).
3. WHEN `redirect` is absent or empty THEN the system SHALL keep today's flow (callback returns `{"token": ...}` as JSON).
4. WHEN `redirect` matches an entry THEN the system SHALL continue to Google exactly as today, carrying the redirect in the signed state.
5. WHEN the callback receives a valid state whose redirect no longer matches the current allowlist THEN the system SHALL respond `400` with `redirect URL not allowed`, SHALL NOT exchange the code, SHALL NOT create the user, and SHALL NOT issue a JWT.
6. WHEN any callback error happens with an allowed redirect THEN the system SHALL keep today's `#error=` redirect (only for allowed URLs).
7. WHEN a redirect is rejected THEN the system SHALL log the app name and the rejected URL's scheme and host (not the full URL) at warn level.

**Independent Test**: Configure Google on an app with an empty allowlist; call `/login?redirect=https://orbit-redirect-test.invalid/` and get `400` with no `Location` header. Add `https://app.example.com/auth` to the allowlist; the same call with that URL returns `302` to `accounts.google.com`.

---

### P1: RFC 8252 loopback redirects for desktop clients ⭐ MVP

**User Story**: As a developer of a desktop client, I want to receive the token on `http://127.0.0.1:<random port>/cb/<nonce>` so that I can follow RFC 8252 without registering every port.

**Why P1**: Without it the fix blocks the desktop client that triggered this report.

**Acceptance Criteria**:

1. WHEN the allowlist has `http://127.0.0.1:*/cb/*` AND `redirect` is `http://127.0.0.1:53127/cb/Zx9_aB-3` THEN the system SHALL accept it.
2. WHEN the same entry exists AND `redirect` uses another host (`localhost`, `127.0.0.2`, `[::1]`) THEN the system SHALL reject it (hosts match exactly; each loopback host needs its own entry).
3. WHEN an entry has port `*` on a non-loopback host THEN saving the config SHALL fail (`400`, see P1 "Validate allowlist on save").
4. WHEN the trailing `*` segment in the redirect is empty, contains `/`, or has characters outside `[A-Za-z0-9_-]`, or is longer than 128 characters THEN the system SHALL reject it.
5. WHEN `redirect` is `http://127.0.0.1:53127/cb/x/extra` against `.../cb/*` THEN the system SHALL reject it (`*` matches exactly one segment).

**Independent Test**: Allowlist `http://127.0.0.1:*/cb/*`; three logins with random ports and nonces all reach Google; `http://localhost:5000/cb/abc` and `http://127.0.0.1:5000/cb/` both get `400`.

---

### P1: Validate allowlist entries on save ⭐ MVP

**User Story**: As an app admin, I want invalid or dangerous entries refused when I save, so that I cannot open a hole by mistake.

**Why P1**: A permissive pattern (`http://*`, `https://evil`) saved silently would recreate the bug.

**Acceptance Criteria**:

1. WHEN an entry is saved THEN the system SHALL accept only: scheme `https` with any host; or scheme `http` with host `127.0.0.1`, `[::1]` or `localhost`.
2. WHEN an entry has userinfo, a fragment, a query, a backslash, whitespace, a wildcard in the host, or a `*` anywhere other than the port or the whole last path segment THEN saving SHALL fail with `400` and an English message naming the entry (`invalid redirect_allowlist entry "<entry>": <reason>`).
3. WHEN the list has more than 20 entries or an entry exceeds 2048 characters THEN saving SHALL fail with `400`.
4. WHEN the admin clears the list in the dashboard THEN the UI SHALL send `redirect_allowlist: []` explicitly so the stored list is cleared (AGENTS.md §4 merge rule).
5. WHEN entries are saved THEN the system SHALL store them trimmed, with the scheme and host lowercased, and duplicates removed.

**Independent Test**: `PUT` the app with `redirect_allowlist: ["http://example.com/cb"]` → `400`; with `["https://app.example.com/auth", "http://127.0.0.1:*/cb/*"]` → `200` and the GET returns both.

---

### P1: Manage the allowlist in the dashboard ⭐ MVP

**User Story**: As an app admin, I want a field on the app's Login tab to list the allowed redirect URLs, so that I can configure this without the API.

**Why P1**: Apps are managed only through the dashboard (AGENTS.md §1); without UI the migration in D1 is impractical.

**Acceptance Criteria**:

1. WHEN Google is enabled on the Login tab THEN the dashboard SHALL show an "Allowed redirect URLs" field (one URL per line) with help text explaining the two wildcards and that an empty list blocks every `redirect`.
2. WHEN the save returns `400` THEN the dashboard SHALL show the server message via `toast.error`.
3. WHEN the page loads THEN the field SHALL show the stored list (the field is included in the redaction allowlist, so GET returns it).
4. WHEN Google is enabled, the allowlist is empty THEN the dashboard SHALL show a warning that apps passing `redirect` will fail.
5. All new strings SHALL exist in `en.json` and `pt-BR.json`.

**Independent Test**: Playwright: open an app's Login tab, add two URLs, save, reload, see both; clear, save, reload, see empty.

---

### P2: Expose the allowlist to MCP and generated API docs

**User Story**: As an agent/integrator, I want to read the allowlist through `orbit_list_app_auth_providers` and see the rule in the generated API docs, so that I can diagnose a rejected redirect.

**Acceptance Criteria**:

1. WHEN `orbit_list_app_auth_providers` runs THEN the Google entry SHALL include `redirect_allowlist` (read-only; no new MCP write tool).
2. WHEN the API docs are generated for an app with Google THEN `/google/login` SHALL document that `redirect` must match the app's allowlist and that a mismatch returns `400`.

**Independent Test**: Call the MCP tool on an app with entries and see them; check the generated spec text.

---

## Edge Cases

- WHEN `redirect` does not parse as an absolute URL (relative path, `//host/path`, `javascript:alert(1)`, `data:`) THEN the system SHALL reject it.
- WHEN `redirect` has userinfo (`https://app.example.com@attacker.example/`) THEN the system SHALL reject it, even if the host part would match.
- WHEN `redirect` has a fragment THEN the system SHALL reject it (the token is appended as a fragment).
- WHEN `redirect` has a query string THEN the system SHALL match on scheme/host/port/path only and preserve the query in the final redirect.
- WHEN `redirect` has a backslash, a control character, or percent-encoded `/`, `\`, `.` in the path (`%2F`, `%5C`, `%2E`) THEN the system SHALL reject it.
- WHEN `redirect` path contains `.` or `..` segments THEN the system SHALL reject it.
- WHEN the host differs only in case (`APP.Example.com`) THEN the system SHALL match case-insensitively; WHEN it has a trailing dot (`app.example.com.`) THEN the system SHALL reject it.
- WHEN the entry has no explicit port THEN only the scheme's default port SHALL match (`https://app.example.com` does not match `https://app.example.com:8443`); an explicit default port in the redirect (`:443`) SHALL match.
- WHEN the entry path is `/` or empty THEN only `/` or an empty path SHALL match (no prefix matching).
- WHEN `redirect` is longer than 2048 characters THEN the system SHALL reject it.
- WHEN the stored config has a malformed `redirect_allowlist` (not an array of strings) THEN the system SHALL treat it as empty (deny) and log a warning once per request.

---

## Requirement Traceability

| Requirement ID | Story | Phase | Status |
| --- | --- | --- | --- |
| GRA-01 | P1: Reject at login (AC1-4) | Design | Pending |
| GRA-02 | P1: Re-validate at callback before code exchange (AC5-6) | Design | Pending |
| GRA-03 | P1: Rejection logging (AC7) | Design | Pending |
| GRA-04 | P1: Loopback port wildcard (loopback AC1-3) | Design | Pending |
| GRA-05 | P1: Trailing segment wildcard (loopback AC4-5) | Design | Pending |
| GRA-06 | P1: Save-time validation and normalization (save AC1-3, AC5) | Design | Pending |
| GRA-07 | P1: Explicit clear from UI (save AC4) | Design | Pending |
| GRA-08 | P1: Dashboard field, warning, i18n (dashboard AC1-5) | Design | Pending |
| GRA-09 | P1: Edge-case URL parsing rules | Design | Pending |
| GRA-10 | P2: MCP read + generated docs | Design | Pending |
| GRA-11 | Docs: CHANGELOG (Security + breaking), release notes migration, docs site, orbit-usage skill reference | Design | Pending |

**Coverage:** 11 total, 11 mapped to tasks (see `tasks.md` → Requirement Coverage).

---

## Success Criteria

- [ ] `/login?redirect=https://orbit-redirect-test.invalid/` returns `400` on every app whose allowlist does not list it, with no `Location` header.
- [ ] A desktop client using `http://127.0.0.1:*/cb/*` completes Google login and receives the JWT on its loopback listener.
- [ ] The bypass test table in `redirect_allowlist_test.go` (userinfo, backslash, encoded slashes, suffix/prefix hosts, scheme tricks, dot segments) is all rejected.
- [ ] Release notes tell existing apps exactly which URLs to add before upgrading.
