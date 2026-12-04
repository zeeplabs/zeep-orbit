## v1.12.0-beta.8

> **Pre-release (beta).** It is published only under its own version: `latest`, `1.12` and the GitHub "Latest release" stay on v1.11.1, so nothing upgrades to it by accident. Use it in a controlled environment and report what you find; the stable v1.12.0 follows after real use.
>
> **Install it by version, and set the image tag explicitly.** The chart's default `image.tag` is `latest`, which is still v1.11.1:
>
> ```bash
> docker pull ghcr.io/zeeplabs/zeep-orbit:1.12.0-beta.8
> helm upgrade --install zeep-orbit <chart-1.12.0-beta.8.tgz from this release> --set image.tag=1.12.0-beta.8
> ```
>
> The builder and registry-proxy images use the chart `appVersion` by default (`1.12.0-beta.8`). The beta chart is attached to this release and is not in the Helm repository, so a plain `helm install` (including the `helm repo add` snippet that may appear below) never picks it up: use the attached `.tgz`.
>
> The dashboard of a beta install shows "New version available: v1.11.1", because the update banner only compares for equality. Ignore it.

Eighth beta of v1.12.0 (the **AI Frontend Builder**). It is [v1.12.0-beta.7](https://github.com/zeeplabs/zeep-orbit/releases/tag/v1.12.0-beta.7) plus a security fix for how credentials are encrypted, a registry check in the builder and the documentation moved to VitePress. **The builder and the GitHub sync are still off by default.** No schema change since beta.7.

### Read this before upgrading

1. **`DASHBOARD_BOOTSTRAP_SECRET` is now required.**
   - **Docker Compose:** every `docker compose` command (even `up db`, `down`, `logs`) fails until it is set in `.env`.
   - **Helm and EasyPanel:** they still install with the value empty. Without it the first-admin setup answers `503` and saving encrypted credentials answers `500`. The Helm install notes warn when it is empty.
2. **The all-zero encryption key is gone.** Google OAuth secrets, GitHub App credentials, deploy provider (Render) keys and the SSH keys of frontend-app sync are encrypted with `GOOGLE_OAUTH_ENCRYPTION_KEY`, falling back to `DASHBOARD_BOOTSTRAP_SECRET`. If an installation ran without either, what it saved was encrypted under the zero key and **cannot be read** with a real key. Enter it again, in this order:
   - Google and Render: save the credentials again in the dashboard.
   - GitHub App: saving over an unreadable config answers `500`, and the dashboard does not show a Disconnect button in that state. Disconnect with an authenticated request as a superadmin, `DELETE /dashboard/api/github/config`, then connect again.
   - Frontend apps with GitHub sync: set the sync key up again after reconnecting GitHub.
3. **Google login is fail-closed.** If the saved Google config (client, redirect URL, allowed domains) cannot be decrypted, Google login is off and the `GOOGLE_*` environment variables are **not** used as a substitute; the login button is hidden. Before upgrading an installation that depends on Google login, make sure at least one superadmin can sign in with a password, or note the Google config to enter it again.
4. **Builder:** before an `install` step the builder now probes `<BUILDER_NPM_REGISTRY>/healthz` (3 s, direct, no proxy, no credentials). An unreachable registry ends the step with `424 registry_unreachable`, without running npm and without counting as a build fix attempt. Update the Orbit and builder images together.
5. **Docs:** URLs now carry the language (`/en/...`, `/pt-BR/...`). Old `/docs/...` links redirect only where `_redirects` is honored (Cloudflare), not on GitHub Pages. A beta does not publish the docs or the Helm repository.

### Changed

- **Documentation moved from Docusaurus to VitePress**, in English (default) and Portuguese (Brazil), and a step-by-step guide to run Orbit with the AI Frontend Builder was added to the README.
- **Registry preflight in the builder** (see above).
- **Helm:** the install notes warn when `secrets.dashboardBootstrapSecret` is empty. No manifest change.

### Security

- Encryption at rest no longer falls back to an all-zero key (see above).
- Google login stays off when its saved config cannot be decrypted, instead of dropping the saved domain restriction.

### Fixed

- Frontend apps: creating or retrying GitHub sync with no GitHub App connected answers `400 github not connected` instead of using a missing client.
- More encryption failures are logged (they answered `500` or `400` with an empty log).
- Google login button hidden when its saved config cannot be decrypted.
- The registry preflight no longer follows `HTTP_PROXY` of the builder process; npm does not use it either.

The full list is in [CHANGELOG.md](https://github.com/zeeplabs/zeep-orbit/blob/release-v1.12.0/CHANGELOG.md).
