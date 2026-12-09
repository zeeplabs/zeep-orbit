## v1.12.0-beta.7

> **Pre-release (beta).** It is published only under its own version: `latest`, `1.12` and the GitHub "Latest release" stay on v1.11.1, so nothing upgrades to it by accident. Use it in a controlled environment and report what you find; the stable v1.12.0 follows after real use.
>
> **Install it by version, and set the image tag explicitly.** The chart's default `image.tag` is `latest`, which is still v1.11.1:
>
> ```bash
> docker pull ghcr.io/zeeplabs/zeep-orbit:1.12.0-beta.7
> helm upgrade --install zeep-orbit <chart-1.12.0-beta.7.tgz from this release> --set image.tag=1.12.0-beta.7
> ```
>
> The builder and registry-proxy images use the chart `appVersion` by default (`1.12.0-beta.7`). The beta chart is attached to this release and is not in the Helm repository, so a plain `helm install` never picks it up.
>
> The dashboard of a beta install shows "New version available: v1.11.1", because the update banner only compares for equality. Ignore it.

Seventh beta of v1.12.0 (the **AI Frontend Builder**). It is [v1.12.0-beta.6](https://github.com/zeeplabs/zeep-orbit/releases/tag/v1.12.0-beta.6) plus one dashboard fix. **The builder and the GitHub sync are still off by default.**

### Fixed

- **Advanced-mode sidebar on a short window.** With many menu items, or a short window, the company name under the Orbit logo disappeared, the footer (changelog, user, version) ran past the bottom of the window and the menu never scrolled. Now only the menu scrolls, with a thin scrollbar that stays invisible until the pointer is over it, and the logo, company name, update banner, mode switch and footer keep their size. On a window too short even for those, the whole sidebar scrolls. The tablet icon rail gets the same fix.

### Upgrade notes

- Same images and chart structure as beta.6; update the Orbit and builder images together. UI only: no backend change, no schema change and no new environment variable since beta.6.
