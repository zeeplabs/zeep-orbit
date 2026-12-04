## v1.12.0-beta.6

> **Pre-release (beta).** It is published only under its own version: `latest`, `1.12` and the GitHub "Latest release" stay on v1.11.1, so nothing upgrades to it by accident. Use it in a controlled environment and report what you find; the stable v1.12.0 follows after real use.
>
> **Install it by version, and set the image tag explicitly.** The chart's default `image.tag` is `latest`, which is still v1.11.1:
>
> ```bash
> docker pull ghcr.io/zeeplabs/zeep-orbit:1.12.0-beta.6
> helm upgrade --install zeep-orbit <chart-1.12.0-beta.6.tgz from this release> --set image.tag=1.12.0-beta.6
> ```
>
> The builder and registry-proxy images use the chart `appVersion` by default (`1.12.0-beta.6`). The beta chart is attached to this release and is not in the Helm repository, so a plain `helm install` never picks it up.
>
> The dashboard of a beta install shows "New version available: v1.11.1", because the update banner only compares for equality. Ignore it.

Sixth beta of v1.12.0 (the **AI Frontend Builder**). It is [v1.12.0-beta.5](https://github.com/zeeplabs/zeep-orbit/releases/tag/v1.12.0-beta.5) plus fixes for app admins who are not superadmins and for apps that only use Google login. **The builder and the GitHub sync are still off by default.**

### Fixed

- **Members tab for an app admin who is not a superadmin.** Every member showed as a bare user id, because names were looked up in `GET /dashboard/api/users` (superadmin-only). The members list now returns `user_name` and `user_email`. The **Add member** picker was empty for the same reason: a new `GET /dashboard/api/apps/{id}/member-candidates` (and `.../frontend-apps/{id}/member-candidates`) gives an admin of that app, or a superadmin, the users who are not members yet, with only `id`, `name` and `email`. Who can list or add members is unchanged. Note: this gives an app admin the name and email of the installation's dashboard users.
- **End-user roles for apps that only use Google login.** The panel (define roles, pick the default) now shows when email/password or any login provider is on. UI only.
- **Restricted access (RLS) for apps that only use Google login.** Creating tables, changing a table's access, the "Require RLS by default" setting, the table editor and the AI Builder plan validation now accept restricted access and the `_auth_users` foreign key when email/password **or any login provider** is on, instead of email only. No schema change.

### Upgrade notes

- Same images and chart structure as beta.5; update the Orbit and builder images together. No new environment variable and no schema change since beta.5.
- App tokens stay available for apps with email login off, as before.
