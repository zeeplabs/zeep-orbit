## v1.12.0-beta.9

> **Pre-release (beta).** It is published only under its own version: `latest`, `1.12` and the GitHub "Latest release" stay on v1.11.1, so nothing upgrades to it by accident. Use it in a controlled environment and report what you find; the stable v1.12.0 follows after real use.
>
> **Install it by version, and set the image tag explicitly.** The chart's default `image.tag` is `latest`, which is still v1.11.1:
>
> ```bash
> docker pull ghcr.io/zeeplabs/zeep-orbit:1.12.0-beta.9
> helm upgrade --install zeep-orbit <chart-1.12.0-beta.9.tgz from this release> --set image.tag=1.12.0-beta.9
> ```
>
> The builder and registry-proxy images use the chart `appVersion` by default (`1.12.0-beta.9`). The beta chart is attached to this release and is not in the Helm repository, so a plain `helm install` (including the `helm repo add` snippet that may appear below) never picks it up: use the attached `.tgz`.
>
> The dashboard of a beta install shows "New version available: v1.11.1", because the update banner only compares for equality. Ignore it.

Ninth beta of v1.12.0 (the **AI Frontend Builder**). It is [v1.12.0-beta.8](https://github.com/zeeplabs/zeep-orbit/releases/tag/v1.12.0-beta.8) plus the fix for the GitHub repository name. **The builder and the GitHub sync are still off by default.** No schema change and no new configuration since beta.8: the upgrade notes of beta.8 (encryption key, Google login) still apply if you are coming from an earlier beta.

### What changes

- **The repository is named after the project.** It was created with the project, from the name the naming step had at that moment; when that step failed, the name was the first words of the first message (`tenho-uma-padaria-pequena-e`), while the approved plan later gave the project its real title. Now:
  - A project with no name of its own, with planning `required`, gets its repository **when its plan is approved**, named after the plan's title. Until then the project has no repository and the header says so; **Create GitHub repository** is not offered in that phase.
  - A project name typed on the chat home, or a repository name chosen in the new-project dialog, creates the repository right away. A typed name is kept: the plan no longer replaces it.
  - With planning `suggested` or `off` there is no plan to wait for: the repository is created with the project, and the title is kept so a plan approved later does not move it away from the repository's name.
  - If planning is turned off while a project is still being briefed, its next message creates the repository.
- **Chat home:** an optional **Project name** field under the message box.
- **Repositories that already exist are not renamed.** A repository a project already has keeps its name (renaming it on GitHub changes its URL); rename it on GitHub if you want to.
- The fallback project name no longer ends on a connector ("Tenho uma padaria pequena e" becomes "Tenho uma padaria pequena"), and a failed naming call is logged as a warning (`builder: project naming call failed, using the fallback`). If projects keep getting fallback names, that log line says why.

### Worth testing on your server

- Start a project without typing a name, approve the plan, and check the repository name on GitHub.
- Start one typing a name, and check the repository right after.
- The repository is now created after the approval is answered; if GitHub is slow the approval is not delayed, and the repository shows up a moment later.

The full list is in [CHANGELOG.md](https://github.com/zeeplabs/zeep-orbit/blob/release-v1.12.0/CHANGELOG.md).
