# Release Process

Step-by-step to create a new Zeep Orbit release.

## 0. Open a release branch and PR into `main`

Day-to-day work happens on `develop`. Releases are cut from `main`, but never by pushing straight to it — go through a release branch + PR so CI runs and the version-bump diff gets reviewed before it lands.

```bash
git checkout develop
git pull origin develop
git checkout -b release-v0.4.1
git push origin release-v0.4.1
```

Open a PR `release-v0.4.1` → `main`. Do steps 1-4 below as commits on this branch (either locally before pushing, or as follow-up commits on the open PR). Once CI is green and the PR is reviewed, merge it using **"Squash and merge"** — see the note below for why, and never "Create a merge commit."

> **Why squash, not rebase.** After every release, `develop` gets reconciled with `main` via `git merge --no-ff` (so `develop` sees the version-bump commit and any release-branch-only fixes). That reconciliation is itself a merge commit, and it stays in `develop`'s history forever — so every release branch cut afterward carries at least one merge commit in its diff against `main`. GitHub's "Rebase and merge" replays commits via cherry-pick, which can't replay a merge commit (two parents, no single diff to apply), so it fails with "This branch can't be rebased" as soon as the range includes one — which is every release from v1.5.0 onward. Squash-and-merge sidesteps this entirely: the whole release branch (version bumps + any release-only fixes) becomes one commit on `main`, and the full per-commit history stays intact on `develop`. Use `gh pr merge <n> --squash --admin` if branch protection also requires a review approval that hasn't landed yet — confirm with whoever owns that protection rule before overriding it.

After the PR merges, `main` has everything needed for the release. Continue from step 5 (tag).

## 1. Update version files

### charts/zeep-orbit/Chart.yaml

```yaml
version: 0.4.1      # bump this
appVersion: "0.4.1" # keep in sync with the release version
```

### internal/dashboard/ui/package.json

```json
{
  "version": "0.4.1"
}
```

This is the version shown in the dashboard UI (login page footer, sidebar) and is what the sidebar's update-available banner compares against the latest GitHub release tag — if it's not bumped, the banner keeps nagging users who are already on the new version.

## 2. Update CHANGELOG.md

Move unreleased changes to a new version section at the top of `CHANGELOG.md`:

```markdown
## [0.4.1] — 2026-07-30

### Added
- ...

### Fixed
- ...

## [0.4.0] — 2026-07-26
...
```

## 3. Add an entry to the in-app changelog

Edit `internal/dashboard/changelog.json` and add the new release to the `entries` array (newest first). This is what renders on the dashboard's `/changelog` page — it's embedded into the Go binary at compile time (`//go:embed`), so it must be updated in the same commit as the code that ships, not as an afterthought.

Every `title`/`summary`/section `items[].description` field is **bilingual** — `{"en": "...", "pt-BR": "..."}`, not a plain string and not an i18n key. `ChangelogPage.tsx`'s `localize()` helper picks the field matching `i18n.language` at render time, falling back to `en`. A plain string here silently renders as an empty title/summary in both languages (it happened once — don't repeat it).

```json
{
  "version": "v0.4.1",
  "release_date": "2026-07-30",
  "title": {"en": "...", "pt-BR": "..."},
  "summary": {"en": "...", "pt-BR": "..."},
  "sections": [
    {
      "type": "features",
      "items": [
        {"description": {"en": "...", "pt-BR": "..."}}
      ]
    }
  ]
}
```

`sections[].type` is one of `features` / `improvements` / `fixes` / `security` / `breaking` — each renders with its own color pill on the changelog page.

## 4. Write release notes

Create `.github/release-notes-v0.4.1.md` summarizing the release for humans (features, fixes, breaking changes, upgrade instructions). This is separate from the changelog files above — it's what actually becomes the **GitHub Release body** (see step 7): the `docker-publish.yml` release job reads `.github/release-notes-<tag>.md` and uses it verbatim (plus a Docker/Helm snippet appended automatically). If the file is missing for a given tag, CI falls back to GitHub's auto-generated notes instead — so skipping this step doesn't fail the release, it just publishes generic auto-generated notes.

## 5. Commit, push, and merge the release PR

```bash
git add -A
git commit -m "release: bump to v0.4.1"
git push origin release-v0.4.1
```

Merge the PR into `main` once CI is green (squash and merge — see step 0).

> **Note:** Landing on `main` triggers `docs.yml`, which packages the Helm chart and publishes it to `https://zeeplabs.github.io/zeep-orbit/helm/`. The chart version comes from `Chart.yaml`.

## 6. Create and push tag

```bash
git tag v0.4.1
git push origin v0.4.1
```

## 7. CI does the rest

Pushing the tag triggers `docker-publish.yml`:

| Step | What it does |
|------|-------------|
| Test | Runs Go + frontend test suites |
| Build | Multi-arch Docker image, pushed to GHCR |
| Release | Creates the GitHub Release (tag `v0.4.1`), packages the Helm chart `.tgz` and attaches it |

The Helm chart repository at `https://zeeplabs.github.io/zeep-orbit/helm/` is updated separately by `docs.yml` when `Chart.yaml`'s version is bumped and pushed to `main` (step 5/6 above) — it does not wait for the tag.

## 8. Publish SDK Clients

Publish updated client packages after each release (only if the SDKs actually changed — not every release touches them):

### TypeScript (`@zeeptech/orbit-client`)

```bash
# Update version in clients/typescript/package.json
npm version patch  # or minor / major

# Build + publish
cd clients/typescript
npm run build
npm publish --access public
```

Required: npm token with 2FA bypass enabled at https://www.npmjs.com/settings/zeeptech/tokens

### Go (`github.com/zeeplabs/orbit-go`)

```bash
# Tag the Go module
cd clients/go
git tag clients/go/v0.1.0
git push origin clients/go/v0.1.0
```

Go modules are published by tag — no build step needed.

### Python (`zeeplabs-orbit-client`)

```bash
cd clients/python
python3 -m pip install --upgrade build twine
python3 -m build
python3 -m twine upload dist/*
```

### Rust (`orbit-client`)

```bash
cd clients/rust
cargo login        # one-time: set crates.io token
cargo publish      # reads version from Cargo.toml
```

### Java (`com.zeeplabs:orbit-client`)

```bash
cd clients/java
# Update version in pom.xml
mvn deploy         # requires Maven Central / Sonatype credentials
```

### PHP (`zeeplabs/orbit-client`)

```bash
cd clients/php
# Update version in composer.json
# Publish to Packagist via GitHub webhook or manual push
```

## 9. Verify

- [ ] Docker image: `docker pull ghcr.io/zeeplabs/zeep-orbit:0.4.1` (docker-metadata-action strips the leading `v` from the git tag — the image tag has no `v`, unlike the git tag/GitHub Release)
- [ ] GitHub Release: https://github.com/zeeplabs/zeep-orbit/releases
- [ ] Helm chart: `helm repo update zeeplabs && helm search repo zeeplabs/zeep-orbit --versions`
- [ ] Dashboard `/changelog` page shows the new entry
- [ ] Dashboard sidebar update banner no longer shows (fresh deploy on the new version)
- [ ] npm: `npm view @zeeptech/orbit-client versions`
- [ ] Go: `go list -m github.com/zeeplabs/orbit-go@latest`
- [ ] PyPI: `pip install zeeplabs-orbit-client==0.1.0`
- [ ] crates.io: `cargo search orbit-client`

## Pre-releases (beta)

A pre-release (`v1.12.0-beta.N`) is published under its own version and must never become `latest`. This is what was done for `v1.12.0-beta.1` to `beta.3`; follow it for the next beta of the same line.

**Only betas, until the maintainer explicitly authorizes the stable release.** Do not tag `vX.Y.Z` (no `-`) and do not publish `latest` on your own.

### Where the protections live

`docker-publish.yml` has three guards, all keyed on a `-` in the tag name:

- `flavor: latest=false`, so the metadata action never adds `latest` by itself;
- the `latest` and `major.minor` image tags only when the tag has no `-` (`enable=${{ !contains(github.ref_name, '-') }}`);
- the GitHub Release is created with `prerelease: ${{ contains(github.ref_name, '-') }}`, so it is never the repository's "latest" release (the dashboard's update banner reads `/releases/latest`).

> **These guards exist only on the `release-vX.Y.Z` branch (commit `350ca7a` on `release-v1.12.0`).** `develop` and `main` do not have them (checked by diffing the workflow). Tagging a `-beta` from `develop` or `main` would therefore move the Docker `latest` and `major.minor` tags and the GitHub "latest release" to a beta. **Cut betas only from the release branch.** Changing the workflow is a CI change (higher risk, AGENTS.md section 8): get the maintainer's OK first.

### Steps (as done for beta.3)

1. Work on the long-lived release branch `release-vX.Y.Z` (here `release-v1.12.0`), not on `main`. Bring `develop` in with a merge: a branch `release-vX.Y.Z-beta.N` off the release branch, merge `origin/develop` into it, and open a PR into `release-vX.Y.Z` (beta.3: commit `f34d9b3`, PR #92, merged with a merge commit). Keep the release branch's own `docker-publish.yml`.
2. On that branch, bump the version to `X.Y.Z-beta.N` in `charts/zeep-orbit/Chart.yaml` (`version` + `appVersion`) and `internal/dashboard/ui/package.json` (and `package-lock.json`).
3. `CHANGELOG.md`: add a `## [X.Y.Z-beta.N] — date` section with only the entries that were not in an earlier beta of the line, and leave `## [Unreleased]` empty above it.
4. `internal/dashboard/changelog.json`: add a bilingual entry (`{"en": ..., "pt-BR": ...}`, as in step 3 above) with `"version": "vX.Y.Z-beta.N"`.
5. `.github/release-notes-vX.Y.Z-beta.N.md`: the release body. Beta notes start with the pre-release warning: published only under its own version, `latest`, `X.Y` and the GitHub "Latest release" stay on the previous stable, install by explicit version, and set `image.tag` explicitly (the chart's default `image.tag` is `latest`).
6. Open the PR into the release branch, wait for CI, merge, then tag **the merge commit on the release branch** (beta.3: tag `v1.12.0-beta.3` is `4d7c236`, the merge of PR #92) and push the tag. `main` is not touched.
7. The tag push runs `docker-publish.yml` as in step 7: the image is `ghcr.io/zeeplabs/zeep-orbit:X.Y.Z-beta.N` (and the builder images), and the GitHub Release is marked pre-release with the chart `.tgz` attached.

### What a beta does not do

- `docs.yml` runs only on pushes to `main`, so the Helm chart repository is **not** updated: install the chart `.tgz` attached to the GitHub Release.
- The dashboard's update banner compares for equality with the latest stable, so a beta install shows "New version available" for the previous stable. Expected; the release notes say so.
- Verify with `docker pull ghcr.io/zeeplabs/zeep-orbit:X.Y.Z-beta.N`, check the Release is flagged pre-release, and check that `latest` and `X.Y` on GHCR still point at the previous stable.

## Model catalog (when models or prices change)

The OpenAI and Anthropic models of the AI builder and their list prices live in `internal/agent/catalog/models.go` and reach installations only through a release.

1. Check the providers' pricing pages: developers.openai.com/api/docs/pricing (Standard tier, short context) and platform.claude.com/docs/en/about-claude/pricing.
2. A price change is a **new** `PriceVersion` with its `EffectiveFrom`; never edit a version that already shipped (calls were priced with it). A known future change (a promotion ending, an announced increase) can ship ahead with a later `EffectiveFrom`.
3. A model the provider still serves is marked `Deprecated`, never removed: removing it makes the builder unavailable (`model_not_in_catalog`) on every installation that uses it.
4. Set `ReviewedAt` to the day of the check, run `go test ./internal/agent/catalog/` (it rejects duplicated models, malformed prices, unordered versions or tiers), and add a CHANGELOG line that names the changed models and prices.

## Checklist

- [ ] Release branch `release-vX.Y.Z` created from `develop`
- [ ] `charts/zeep-orbit/Chart.yaml` version bumped (`version` + `appVersion`)
- [ ] `internal/dashboard/ui/package.json` version bumped
- [ ] `CHANGELOG.md` updated
- [ ] `internal/dashboard/changelog.json` entry added
- [ ] `.github/release-notes-vX.Y.Z.md` written
- [ ] PR opened, CI green, reviewed
- [ ] PR merged into `main` via **squash and merge**
- [ ] Tag pushed to GitHub (`git push origin v0.4.1`)
- [ ] CI workflows passed
- [ ] Docker pull works
- [ ] Helm install works (`helm repo update && helm install zeeplabs/zeep-orbit`)
- [ ] SDK clients published, if changed (TS / Go / Python / Rust / Java / PHP)
- [ ] Model catalog checked against the providers' pricing pages, if this release changes it
- [ ] A pre-release was cut from the release branch (never from `develop` or `main`) and `latest` was not moved (see Pre-releases)
