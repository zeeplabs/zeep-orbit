## v1.13.0

Security release for per-app Google sign-in, plus builder network isolation checks and a few auth fixes. **If any app uses Google sign-in with the `redirect` parameter, read "Read this before upgrading" first.**

### Security

- **Per-app Google sign-in only delivers the JWT to allowed URLs.** `GET /{app}/auth/google/login` accepted any URL in `redirect`, and the callback sent the signed-in user's JWT there in the URL fragment. Apps now have a Google redirect allowlist (`redirect_allowlist`), checked at login and again on the callback before the code exchange. A URL that does not match is refused with `400 redirect URL not allowed` and nothing is redirected or issued.
- Entries are matched on the parsed URL (scheme, host, port, path), never by prefix. Two wildcards exist: `*` as the port of `127.0.0.1`, `[::1]` or `localhost`, and `*` as the whole last path segment. Hosts must be ASCII (punycode for internationalized domains) and IP addresses must be in canonical form. Invalid entries are refused on save.

### Read this before upgrading

1. **An empty allowlist refuses every `redirect`.** Logins without `redirect` (token returned as JSON) are unchanged. Pick one:
   - **No downtime:** before upgrading, store the list on the current version with `PUT /dashboard/api/apps/{id}/auth/providers`, sending the whole `google` object plus `redirect_allowlist`. Older versions keep the key but do not show it in GET responses, so check it in the Dashboard after the upgrade.
   - **Short window:** upgrade, then add the URLs in Dashboard, app, **Login**, Google, **Allowed redirect URLs**. Logins that pass `redirect` fail with `400 redirect URL not allowed` until then.
2. Use `https`, or `http` only for `127.0.0.1`, `[::1]` and `localhost`. An invalid stored entry makes every save of the app's Login tab fail with `400` until it is fixed in the Dashboard.
3. **`/{app}/auth/me` and `/logout` now refuse dashboard-issued app tokens** with `401` (they identify the app, not a user).
4. **The `PATCH /me` operation id in the generated API docs changes** from `auth_me_put_<app>` to `auth_me_patch_<app>`; `auth_me_put_<app>` now names the new `PUT` operation.

### What it adds

- **`role` in `/{app}/auth/me`** (GET, PATCH and PUT), read from the user's row so a change made in the dashboard shows up at once.
- **Dashboard: Allowed redirect URLs** field on the app Login tab, with a warning when empty. Also returned by `orbit_list_app_auth_providers`.
- **Builder network self-test.** From inside its container the builder checks, with plain TCP connects, that a public address and the Orbit Service are unreachable and that the registry proxy is reachable. State (`verified`, `unverified`, `failed`) shows for superadmins with a banner on the builder page.
- **Optional gate:** `BUILDER_REQUIRE_NETWORK_ISOLATION=true` (Helm `builder.requireNetworkIsolation`) makes the builder unavailable unless isolation is `verified`. Off by default. It blocks new sessions, messages, reverts and attaches; a running turn is never stopped.
- **Optional offline code steps:** `BUILDER_OFFLINE_STEPS=off|auto|on` restricts TCP `connect` and `bind` in `typecheck`, `lint` and `build` with Landlock (Linux 6.7 or newer, no extra capability). Off by default. This is defense in depth, not network isolation: non-TCP protocols are not covered.
- **Helm:** `builder.networkPolicy.dns.cidrs` for clusters whose DNS is not `kube-dns` pods (for example EKS Auto Mode), and `nodeSelector`, `tolerations`, `affinity` and `priorityClassName` for the builder and registry proxy. Defaults are empty and default renders are unchanged. NetworkPolicy still does nothing on a CNI that does not enforce it.

### Fixes

- `PUT /{app}/auth/me` answered `405`; it is now an alias of `PATCH`.
- `/me` and `/logout` answered `404` for apps with only Google sign-in; they now work.
- Saving an app with an invalid `auth_providers` payload no longer changes `auth_email_enabled` before failing.

### Known limitations

- The builder still runs AI-written code in a shared container: treat it as untrusted code and run it for people you trust.
- Network isolation is detected, not created, outside the shipped Helm, Kustomize and Compose manifests. Only Docker and Compose reachability were tested; other platforms are documented as untested.

The full history is in [CHANGELOG.md](https://github.com/zeeplabs/zeep-orbit/blob/main/CHANGELOG.md).
