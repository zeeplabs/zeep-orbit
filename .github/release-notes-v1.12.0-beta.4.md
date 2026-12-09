## v1.12.0-beta.4

> **Pre-release (beta).** It is published only under its own version: `latest`, `1.12` and the GitHub "Latest release" stay on v1.11.1, so nothing upgrades to it by accident. Use it in a controlled environment and report what you find; the stable v1.12.0 follows after real use.
>
> **Install it by version, and set the image tag explicitly.** The chart's default `image.tag` is `latest`, which is still v1.11.1:
>
> ```bash
> docker pull ghcr.io/zeeplabs/zeep-orbit:1.12.0-beta.4
> helm upgrade --install zeep-orbit <chart-1.12.0-beta.4.tgz from this release> --set image.tag=1.12.0-beta.4
> ```
>
> The builder and registry-proxy images use the chart `appVersion` by default (`1.12.0-beta.4`). The beta chart is attached to this release and is not in the Helm repository, so a plain `helm install` never picks it up.
>
> The dashboard of a beta install shows "New version available: v1.11.1", because the update banner only compares for equality. Ignore it.

Fourth beta of v1.12.0 (the **AI Frontend Builder**). It has the scope of [v1.12.0-beta.3](https://github.com/zeeplabs/zeep-orbit/releases/tag/v1.12.0-beta.3) plus the **GitHub sync**. **The builder is still off by default, and so is the GitHub sync.** An installation that does not set `BUILDER_URL` behaves as in v1.11.0.

### Added

- **GitHub sync (off by default).** With **Integrations, AI Builder, "Save AI Builder projects to GitHub"** set to `Auto`, each project gets a private repository in the GitHub organization where the GitHub App is installed, and every turn is one commit on the `orbit/work` branch. `main` is created with the project's first commit and moves only on Publish, by fast-forward (never a force push). Postgres stays the source of truth: if GitHub is slow or down the turn still finishes and the repository catches up. A personal GitHub account is not supported (the App must be installed on an organization).
- **Repository actions in the project header:** **Create GitHub repository** (it asks for the name and checks it against GitHub), **Retry sync**, **Check and resume sync** for a repository changed outside Orbit, and **Create a new repository** when the old one cannot be resumed or was deleted on GitHub (the old repository is never changed or deleted by Orbit).
- New routes `POST /dashboard/api/builder/sessions/{id}/repo` and `.../repo/sync`, and the metrics `builder_github_sync_total{result}`, `builder_github_sync_pending`, `builder_github_sync_duration_seconds` and `builder_github_write_requests_total`.

### Changed

- **Publish** uses the project's repository instead of creating one. New `409` reasons explain a refused Publish: `no_repository`, `sync_off`, `sync_failed`, `sync_diverged`, `sync_pending`. Projects published before the sync, and any project while the sync is `off`, keep the previous flow.
- Simple mode: "Recent" shows a placeholder when there are no projects.

### Not validated yet

- This beta is the first to run the GitHub sync against a real GitHub organization. GitHub's write limits, whether `main` is the default branch of a new empty repository, and how GitHub answers a branch update rejected by a protection rule were not measured. Please report what you see; the test script is in `.specs/features/ai-builder-github-sync/beta-test-script.md`.

### Upgrade notes

- **Update the Orbit and builder images together**, as in beta.3.
- Additive schema changes (tables for the repository and its turn records, the `github_sync` setting, default `off`) run with the rest of the provisioning at boot. No manual step, no new environment variable.
- Rolling deploy: the project lock key changed from `builder-publish:` to `builder-repo:`, so while old and new replicas run together two publishes of one project can overlap; GitHub stays protected (the expected parent is checked and `force:false` is always used).
