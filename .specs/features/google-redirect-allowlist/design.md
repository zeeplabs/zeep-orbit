# Google Login Redirect Allowlist Design

**Spec**: `.specs/features/google-redirect-allowlist/spec.md`
**Status**: Draft — pending approval (confirm D1 in spec before Execute)

> Do not push before the fix is released (see the disclosure note in `spec.md`).

---

## Architecture Overview

One new dependency-free package does all parsing and matching. Two callers use it: the dashboard write paths (validate entries on save) and the app Google handler (match the `redirect` at login and at callback).

```mermaid
flowchart LR
  UI[Dashboard Login tab] -->|PUT /dashboard/api/apps/:id\nauth_providers.google.redirect_allowlist| H[dashboard handler.go / app_providers.go]
  H -->|ParsePatterns: reject invalid| RA[internal/redirectallow]
  H -->|persist JSONB| DB[(zeep_system.apps.auth_providers)]
  DB --> REG[registry.App.AuthProviders]
  C[Client] -->|GET /app/auth/google/login?redirect=| L[auth.AppGoogleHandler.Login]
  L -->|Match| RA
  L -->|302 Google, signed state| G[Google]
  G -->|code + state| CB[auth.AppGoogleHandler.Callback]
  CB -->|verifyState, then Match again| RA
  CB -->|302 redirect#token=| C
```

Order in `Callback` changes: state verification and allowlist re-check run **before** the Google code exchange, user creation and JWT issuance. Today `verifyState` already runs first; the new check slots right after it.

---

## Code Reuse Analysis

### Existing Components to Leverage

| Component | Location | How to Use |
| --- | --- | --- |
| `getGoogleConfig` | `internal/auth/google.go:71` | Extend to also return the parsed allowlist (or add a sibling `getRedirectAllowlist`). |
| `checkAllowedDomain` | `internal/auth/google.go:349` | Same read pattern for a `[]any` field in `app.AuthProviders["google"]`. |
| `signState` / `verifyState` | `internal/auth/google.go:253-289` | Unchanged. The redirect stays in the signed payload. |
| `mergeAppAuthProviders` | `internal/dashboard/apps_store.go:157` | Unchanged. `[]` is neither `nil` nor `""`, so an explicit empty array already clears the stored list. Add a test that proves it. |
| `appProviderDisplayFields` | `internal/dashboard/apps_store.go:134` | Add `"redirect_allowlist": true` so GET, dashboard and MCP see it. |
| `normalizeDashboardReturnPath` | `internal/dashboard/google.go` | Reference only: platform login already uses relative paths. |
| Login tab save | `internal/dashboard/ui/src/pages/AppDetailsPage.tsx:346-378` | Add the field; always send `redirect_allowlist` explicitly, like `allowed_domains`. |
| `useFormDirtyGuard` | same file | Add the new field to the dirty-check values. |
| API doc generator | `internal/docs/generator.go:662-678` | Update the `/google/login` and `/google/callback` descriptions. |

### Integration Points

| System | Integration Method |
| --- | --- |
| App create (`handler.go:957`) | Validate `body.AuthProviders` **before** `CreateApp`, so a bad allowlist never leaves a half-created app. |
| App update (`handler.go:1125`) | Validate the merged result before `UpdateAppAuthProvidersRaw`. |
| Providers endpoint (`app_providers.go:45`, `UpdateAppAuthProviders`) | Validate the merged result before persisting. |
| Registry (`internal/registry/registry.go:33`) | No change. `AuthProviders map[string]any` already carries every config key; propagation to replicas is the same path `allowed_domains` uses today. |
| MCP (`orbit_list_app_auth_providers`) | No code change beyond the display allowlist. No write tool (auth providers stay REST/UI-only, `internal/mcpserver/tools.go:145`). |

---

## Components

### `internal/redirectallow` (new package)

- **Purpose**: Parse allowlist entries into patterns and match candidate redirect URLs against them. No I/O, no logging, no dependencies outside stdlib.
- **Location**: `internal/redirectallow/redirectallow.go`, `internal/redirectallow/redirectallow_test.go`
- **Interfaces**:
  - `type Pattern struct { Scheme, Host string; Port string /* "" = default, "*" = any */; Path string; WildcardLastSegment bool }`
  - `func ParsePattern(entry string) (Pattern, error)` — save-time rules (spec P1 "Validate on save", AC1-2). Errors are English, wrap a sentinel `ErrInvalidPattern`.
  - `func ParsePatterns(entries []string) ([]Pattern, []string, error)` — enforces max 20 entries / 2048 chars, returns normalized strings (trimmed, lowercased scheme+host, deduped) for storage.
  - `func Match(patterns []Pattern, redirect string) bool` — runtime check. Returns false on any parse problem.
  - `func FromConfig(raw any) []Pattern` — reads the `[]any` stored in `AuthProviders["google"]["redirect_allowlist"]`; drops entries that fail `ParsePattern` (stored data should already be valid; malformed → deny).
- **Dependencies**: `net/url`, `net/netip`, `strings`, `regexp` (only for the fixed segment charset).
- **Reuses**: nothing; dependency-free by design so both `internal/auth` and `internal/dashboard` can import it without a cycle.

#### Pattern parsing rules (`ParsePattern`)

1. Trim; reject empty, > 2048 chars, any ASCII control char, whitespace, or `\`.
2. Pull out the port wildcard before parsing: if the authority ends with `:*`, replace with no port and set `Port = "*"`. Any other `*` in the authority → error.
3. `url.Parse`; require `IsAbs()`, `Opaque == ""`, `User == nil`, `RawQuery == ""`, `Fragment == ""` and no trailing `#`/`?` in the raw entry.
4. Scheme (lowercased) is `https`, or `http` only with a loopback host.
5. Host: lowercase; reject empty, trailing dot, and `*`. Loopback hosts are exactly `127.0.0.1`, `::1` (written `[::1]`) and `localhost`.
6. `Port = "*"` only allowed on loopback hosts. A numeric port must be 1-65535.
7. Path: `""` is normalized to `/`. Reject `.`/`..` segments, empty inner segments (`//`), and any `%` escape (`url.Parse` decodes; compare `RawPath`/`EscapedPath()` to the raw input and reject if escapes are present). If the last segment is exactly `*`, set `WildcardLastSegment` and drop it from `Path`. A `*` anywhere else → error.

#### Matching rules (`Match`)

1. Reject candidate if empty, > 2048 chars, contains control chars, whitespace or `\`.
2. `url.Parse`; require absolute, no opaque, no userinfo, no fragment (and no raw `#`).
3. Scheme and host compared lowercased and exactly; trailing-dot host rejected. Compare `u.Hostname()` (strips IPv6 brackets) against the pattern host stored the same way.
4. Port: pattern `"*"` matches any numeric port (or none); pattern `""` matches no port or the scheme's default (`443`/`80`); numeric pattern matches exactly.
5. Path: reject any `%` escape in `u.EscapedPath()`; reject `.`/`..` and empty inner segments. Without wildcard: exact equality (`""` ≡ `/`). With wildcard: candidate must be `Path + "/" + seg` (or `Path + seg` when `Path` ends with `/`), where `seg` matches `^[A-Za-z0-9_-]{1,128}$` and contains no further `/`.
6. Query is ignored for matching and preserved by the caller.

### `internal/auth/google.go` changes

- **Login**: after `getGoogleConfig`, if `redirect != ""` and `!redirectallow.Match(patterns, redirect)` → log warn (`app`, rejected scheme+host only) and `http.Error(w, "redirect URL not allowed", 400)`. No `signState`, no redirect to Google.
- **Callback**: right after `verifyState`, if `frontendRedirect != ""` and it no longer matches → `http.Error(..., "redirect URL not allowed", 400)` directly (not `redirectOrError`, which would redirect to the rejected URL — D5). This runs before the `error` param, code exchange, user creation and `IssueJWT`.
- **`redirectOrError`**: unchanged; every caller now only reaches it with a `frontendRedirect` that passed `Match` (or empty).
- **Token append**: fragment is rejected up front, so `frontendRedirect+"#token="` is always well-formed.

### Dashboard save validation

- **Location**: new helper `validateAuthProviders(raw json.RawMessage) (json.RawMessage, error)` in `internal/dashboard/app_providers.go`.
- **Purpose**: if `google.redirect_allowlist` is present, require `[]string`, run `redirectallow.ParsePatterns`, write the normalized list back into the JSON. Other fields untouched.
- **Callers**: create (`handler.go` before `CreateApp`), update (`handler.go` after merge), `UpdateAppAuthProviders` (after merge).
- **Errors**: `400` with `{"error": "invalid redirect_allowlist entry \"<entry>\": <reason>"}` — English, safe to expose (input echo, no internals), same exception class as `provisioner.TypeChangeError` (AGENTS.md §4).

### Dashboard UI (`AppDetailsPage.tsx`)

- **Field**: `Textarea`, one URL per line, under "Allowed domains". State `googleRedirectAllowlist: string`.
- **Load**: `(providers.google.redirect_allowlist || []).join("\n")`.
- **Save**: `redirect_allowlist: lines.map(trim).filter(Boolean)` — always sent, even when empty (AGENTS.md §4).
- **Warning**: when `googleEnabled && list empty`, an inline notice (existing alert component) that any `redirect` will be rejected.
- **Errors**: existing `catch` shows the server message; also `toast.error(error.message)` per AGENTS.md §5 if the mutation hook lacks `onError`.
- **i18n keys** (both `en.json` and `pt-BR.json`), flat style like the existing `settings.allowedDomains`: `settings.redirectAllowlist`, `settings.redirectAllowlistHelp`, `settings.redirectAllowlistPlaceholder`, `settings.redirectAllowlistEmptyWarning`.

---

## Data Models

Stored inside the existing JSONB column `zeep_system.apps.auth_providers` (no DDL):

```json
{
  "google": {
    "enabled": true,
    "client_id": "…",
    "client_secret": "…",
    "redirect_url": "/myapp/auth/google/callback",
    "allowed_domains": ["example.com"],
    "redirect_allowlist": [
      "https://app.example.com/auth/done",
      "http://127.0.0.1:*/cb/*"
    ]
  }
}
```

**Relationships**: none new. Absent key ≡ empty list ≡ deny every `redirect` (D1).

---

## Error Handling Strategy

| Error Scenario | Handling | User Impact |
| --- | --- | --- |
| `/login` with disallowed `redirect` | `400 redirect URL not allowed`, warn log (app, scheme, host) | Client sees error page; no Google round-trip |
| `/callback` state redirect no longer allowed | `400 redirect URL not allowed` before code exchange | Login fails; no token issued |
| `/callback` other errors with allowed redirect | Unchanged (`302 redirect#error=…`) | Same as today |
| Save with invalid entry | `400 invalid redirect_allowlist entry "…": <reason>` | Toast with the message |
| Save with > 20 entries / > 2048 chars | `400` with fixed message | Toast |
| Stored allowlist malformed | Treated as empty (deny), warn log | Redirect logins fail until fixed in dashboard |

---

## Tech Decisions

| Decision | Choice | Rationale |
| --- | --- | --- |
| Matching engine | Hand-written structured match on `net/url` output | Regex and string-prefix matching are the classic open-redirect bypasses. |
| Loopback hosts | Exact entries for `127.0.0.1`, `[::1]`, `localhost`, each opt-in | RFC 8252 §8.3 prefers IP literals; `localhost` resolution can be redirected. |
| Wildcard segment charset | `[A-Za-z0-9_-]{1,128}` | Covers base64url nonces; excludes `.`, `%`, `/`. |
| Empty list | Deny (D1) | Secure default; migration documented. |
| Rejection response | Plain `http.Error` text, consistent with other `Login` errors | `Login` already answers plain text for 404/503. |
| Log content | Scheme + host only | Path may carry a client nonce; no reason to keep it in logs. |

---

## Migration / Rollout

1. Release notes and CHANGELOG (`### Security` + breaking note): "Google login now rejects `redirect` URLs not listed in the app's allowlist. Before upgrading, add every URL your frontends pass as `redirect` in Dashboard → App → Login → Allowed redirect URLs."
2. Before upgrading a deployment, find current `redirect` values in ingress/access logs for `/auth/google/login` and pre-fill the allowlists (the field can be saved on the old version: unknown keys are merged and stored, then enforced after upgrade). **Verify** this pre-fill path in Execute (the old UI cannot set the field; use the REST API).
3. `examples/todo-app` passes `window.location.origin`: document that its origin (e.g. `http://localhost:5173`) must be listed. Note: a non-loopback `http` origin is not allowed; the example's dev origin is loopback.
4. Ship as beta first (project rule: no `latest` without explicit authorization).

---

## Open Follow-ups (not in this feature)

- Bind `state` to the initiating browser and make it one-time.
- Private-use URI schemes for mobile clients.
- Audit-log entry for allowlist changes (check whether the generic app-update audit already covers it).
