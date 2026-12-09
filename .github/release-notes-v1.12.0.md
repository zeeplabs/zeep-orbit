## v1.12.0

Minor release that adds the **AI Frontend Builder**: describe a frontend in a chat, preview it live against a backend app, and publish it. It was published as `v1.12.0-beta.1` to `v1.12.0-beta.9` and is promoted unchanged from beta.9: no code was added after it. **The builder and the GitHub sync are off by default.** An installation that does not set `BUILDER_URL` behaves as in v1.11.1, apart from the points under "Read this before upgrading".

### What it adds

- **AI Frontend Builder.** An agent asks questions, proposes a build plan you approve, then builds the frontend in milestones. The preview is served through Orbit and publishing goes through your connected Render account. Superadmins configure it under **Integrations → AI Builder** (provider, model, token and cost budgets, persona and rules, skills, GitHub templates).
- **Chat home and My projects.** When the builder is available, `/dashboard/` opens a chat-style home with an optional **Project name** field, and **My projects** lists your sessions and backend apps. A switch moves between this simple interface and the advanced one (the existing screens).
- **Projects without a backend** (sites, landing pages), with the option to add a backend later.
- **Cost accounting.** Every model call is recorded with its token classes and cost in USD. The chat shows the cost of each step, **AI usage** reports a date range, and budgets cap each session and each user per month. Providers: `openai`, `openai_compatible` (with a base URL) and `anthropic`. OpenAI and Anthropic models and prices come from a catalog shipped with Orbit.
- **GitHub sync (off by default).** With `github_sync` set to `auto`, each project gets a private repository in the organization where the GitHub App is installed, named after the project, and every turn is saved as a commit. Postgres stays the source of truth. A project with no name of its own gets its repository when its plan is approved; a name typed on the chat home creates it right away. Repositories that already exist are not renamed.
- **Deployment.** Docker Compose `builder` profile, Helm `builder.enabled` and a Kustomize `k8s/builder` component. CI publishes two extra images next to the main one: `zeep-orbit-builder` and `zeep-orbit-registry-proxy`.
- **Documentation** moved to VitePress, in English and Portuguese (Brazil), with a step-by-step guide in the README to run Orbit with the builder.

### Read this before upgrading

1. **`DASHBOARD_BOOTSTRAP_SECRET` is now required.**
   - **Docker Compose:** every `docker compose` command (even `up db`, `down`, `logs`) fails until it is set in `.env`.
   - **Helm and EasyPanel:** they still install with the value empty. Without it the first-admin setup answers `503` and saving encrypted credentials answers `500`. The Helm install notes warn when it is empty.
2. **The all-zero encryption key is gone.** Google OAuth secrets, GitHub App credentials, deploy provider (Render) keys and the SSH keys of frontend-app sync are encrypted with `GOOGLE_OAUTH_ENCRYPTION_KEY`, falling back to `DASHBOARD_BOOTSTRAP_SECRET`. If an installation ran without either, what it saved was encrypted under the zero key and **cannot be read** with a real key. Enter it again, in this order:
   - Google and Render: save the credentials again in the dashboard.
   - GitHub App: saving over an unreadable config answers `500`, and the dashboard does not show a Disconnect button in that state. Disconnect with an authenticated request as a superadmin, `DELETE /dashboard/api/github/config`, then connect again.
   - Frontend apps with GitHub sync: set the sync key up again after reconnecting GitHub.
3. **Google login is fail-closed.** If the saved Google config (client, redirect URL, allowed domains) cannot be decrypted, Google login is off and the `GOOGLE_*` environment variables are **not** used as a substitute; the login button is hidden. Before upgrading an installation that depends on Google login, make sure at least one superadmin can sign in with a password, or note the Google config to enter it again.
4. **Nothing else changes unless you turn the builder on.** It needs `BUILDER_URL` and `BUILDER_SHARED_SECRET` (at least 16 bytes), the `builder` Compose profile or `builder.enabled` in Helm, and a configured provider and budgets (otherwise `GET /dashboard/api/builder/status` answers `available: false`). See the AI Frontend Builder page in the documentation.
5. **Behavior changes, only with the builder on:**
   - `planning_mode` defaults to `required`: new sessions start with questions and a plan to approve. Set **Planning** to `suggested` or `off` for the previous behavior.
   - `openai` and `anthropic` accept only catalog models and costs are in USD. A provider left on a model outside the catalog makes the builder unavailable (`model_not_in_catalog`) until a superadmin picks one.
   - Changing the `openai_compatible` base URL without a new key drops the stored key.
6. **Builder:** before an `install` step the builder probes `<BUILDER_NPM_REGISTRY>/healthz` (3 s, direct, no proxy, no credentials). An unreachable registry ends the step with `424 registry_unreachable`, without running npm and without counting as a build fix attempt. Update the Orbit and builder images together.
7. **Landing change:** for users in simple mode on an installation where the builder is available, login and `/dashboard/` open the chat home instead of `/dashboard/apps`. Advanced-mode users and installations without the builder still land on `/apps`.
8. **Docker Compose:** the `zeep` service now joins `default` and `builder_internal`. Without the `builder` profile nothing else runs.
9. **Documentation URLs** now carry the language (`/en/...`, `/pt-BR/...`). Old `/docs/...` links redirect only where `_redirects` is honored (Cloudflare), not on GitHub Pages.
10. **Migrations run automatically at boot.** The ones listed in the CHANGELOG add tables and columns (`builder_*`, `ai_usage_ledger`, `ai_providers.base_url`, `builder_sessions.title_locked`, the skills tables) and make `builder_sessions.backend_app_id` nullable.

### Known limitations

- **The builder runs code written by an AI, so treat it as untrusted code.** All sessions share one builder container, user and volume, so there is no isolation between hostile users: run it for people you trust.
- Code the agent writes (`npm run lint`, the Vite config) still executes inside the builder container.
- Egress from the registry proxy can still be abused through DNS; this residual channel is documented.
- NetworkPolicy needs a CNI that enforces it. Isolation on Easypanel and Swarm is unverified.
- A GitHub repository a project already has keeps its name when the project is renamed (renaming a repository on GitHub changes its URL); rename it on GitHub if you want to.

The full history, beta by beta, is in [CHANGELOG.md](https://github.com/zeeplabs/zeep-orbit/blob/main/CHANGELOG.md).
