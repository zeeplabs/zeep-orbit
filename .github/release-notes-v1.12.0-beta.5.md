## v1.12.0-beta.5

> **Pre-release (beta).** It is published only under its own version: `latest`, `1.12` and the GitHub "Latest release" stay on v1.11.1, so nothing upgrades to it by accident. Use it in a controlled environment and report what you find; the stable v1.12.0 follows after real use.
>
> **Install it by version, and set the image tag explicitly.** The chart's default `image.tag` is `latest`, which is still v1.11.1:
>
> ```bash
> docker pull ghcr.io/zeeplabs/zeep-orbit:1.12.0-beta.5
> helm upgrade --install zeep-orbit <chart-1.12.0-beta.5.tgz from this release> --set image.tag=1.12.0-beta.5
> ```
>
> The builder and registry-proxy images use the chart `appVersion` by default (`1.12.0-beta.5`). The beta chart is attached to this release and is not in the Helm repository, so a plain `helm install` never picks it up.
>
> The dashboard of a beta install shows "New version available: v1.11.1", because the update banner only compares for equality. Ignore it.

Fifth beta of v1.12.0 (the **AI Frontend Builder**). It is [v1.12.0-beta.4](https://github.com/zeeplabs/zeep-orbit/releases/tag/v1.12.0-beta.4) (with the **GitHub sync**, off by default) plus dashboard layout fixes. No backend change. **The builder and the GitHub sync are still off by default.**

### Added

- **App details, API tab: Open API documentation button** (new tab), next to the base URL. The documentation used to be reachable only from the app cards in the list.

### Changed

- **Apps list: the whole card opens the app.** The pencil button is gone; the app name is the link and covers the card, so keyboard and screen readers work too. **Users**, **API docs** and **Delete** keep their buttons and do not open the details.
- **The card grid fills the row** (backend, frontend and builder sections): columns grow instead of fixed 280 to 340 px tracks, so there is no empty band on the right at 2 or 3 columns.

### Fixed

- **A wide table no longer scrolls the whole page.** In the Data Browser (and every screen that uses the shared table), the table's visually hidden cells escaped its scroll area and widened the page. Only the table scrolls now. The Data Browser toolbar wraps on narrow screens.

### Upgrade notes

- Same images and chart as beta.4 in structure; update the Orbit and builder images together. No new environment variable and no schema change since beta.4.
