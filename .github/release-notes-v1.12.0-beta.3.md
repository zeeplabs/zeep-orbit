## v1.12.0-beta.3

> **Pre-release (beta).** It is published only under its own version: `latest`, `1.12` and the GitHub "Latest release" stay on v1.11.1, so nothing upgrades to it by accident. Use it in a controlled environment and report what you find; the stable v1.12.0 follows after real use.
>
> **Install it by version, and set the image tag explicitly.** The chart's default `image.tag` is `latest`, which is still v1.11.1:
>
> ```bash
> docker pull ghcr.io/zeeplabs/zeep-orbit:1.12.0-beta.3
> helm upgrade --install zeep-orbit <chart-1.12.0-beta.3.tgz from this release> --set image.tag=1.12.0-beta.3
> ```
>
> The builder and registry-proxy images use the chart `appVersion` by default (`1.12.0-beta.3`). The beta chart is attached to this release and is not in the Helm repository, so a plain `helm install` never picks it up.
>
> The dashboard of a beta install shows "New version available: v1.11.1", because the update banner only compares for equality. Ignore it.

Third beta of v1.12.0 (the **AI Frontend Builder**). It has the same scope as [v1.12.0-beta.2](https://github.com/zeeplabs/zeep-orbit/releases/tag/v1.12.0-beta.2) plus **projects without a backend** and **adding a backend to one later**. **The builder is still off by default.** An installation that does not set `BUILDER_URL` behaves as in v1.11.0.

### Added

- **Projects without a backend (sites, landing pages).** The chat home's backend selector offers "No backend (a site)" next to "New backend" and your existing apps. Such a project starts from a site template with no backend app, no login and no stored data. "New backend" stays the default.
- **Add a backend to a project that has none.** The builder header has **Add a backend**, and the plan card offers it next to **Approve**. A dialog asks for a new, empty app or one of your existing apps and says what happens: the data-access files and a guide for the assistant are added, the preview is rebuilt, and it cannot be undone (versions from before the step can no longer be restored). Afterwards the assistant plans the part that saves data without rebuilding the existing pages. New endpoint `POST /dashboard/api/builder/sessions/{id}/backend`.
- **Readable project names.** A new project is named from its first message (a short title and a short backend name).
- **`Chip` in the default template's kit**, and a CI job that builds both builder templates on every PR.

### Changed

- The default template ships Tailwind and a UI kit, a build plan must name a visual direction, and the core rules tell the agent to apply the plan's look (`orbit-frontend-design` skill v3).
- Chat home: suggestion chips fill a full example prompt.

### Fixed

- **Public `GET /healthz` on the builder** (port 8081) for orchestrator probes (a Kubernetes `httpGet` probe, a load balancer), which cannot sign a token. It answers a fixed `ok` and nothing else. `GET /v1/health` stays signed.
- The agent answers in the language the user writes in, not in the dashboard's.
- Plans no longer promise that visitors see data without an account, and screens of restricted tables sit behind sign-in.
- Chat home retry after a failed send, and a soft scrollbar in the simple-mode sidebar.

### Upgrade notes

- **Update the Orbit and builder images together.** The builder image now carries the `site` template and the backend overlay that Orbit relies on. A beta.3 Orbit with an older builder cannot create a project without a backend.
- One idempotent schema migration (`backend_app_id` becomes nullable and `backend_origin` accepts `none`) runs with the rest of the provisioning at boot. No manual step, no new environment variable.
- Behavior changes only with the builder on.
