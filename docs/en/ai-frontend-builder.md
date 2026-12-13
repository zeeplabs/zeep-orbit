---
title: AI Frontend Builder
---

# AI Frontend Builder

The AI Frontend Builder lets a dashboard user describe a frontend in a chat and see it running in a live preview, already wired to one of their Orbit backend apps. When the result is good enough, the user publishes it through the existing frontend-app pipeline (a private GitHub repository plus a Render static site).

It is **off by default**. Nothing is deployed and no route does any work until you set `BUILDER_URL` on Orbit, point it at a builder service, and a superadmin enables it in the dashboard.

::: warning
The builder runs code that an LLM wrote, and runs `npm install` on dependencies the LLM chose. That is untrusted code by definition. Read [Isolation model](#isolation-model) and [Deployment caveats](#deployment-caveats) before enabling it on a shared or production installation.
:::

## How it works

Three pieces, all built from this repository:

| Piece | Binary | Network reach | Secrets it holds |
|-------|--------|---------------|------------------|
| **Orbit** (existing, N replicas) | `cmd/zeep` | Postgres, the LLM provider, GitHub, Render, the builder | LLM key, GitHub App key, Render key, `BUILDER_SHARED_SECRET` |
| **Builder** (new, one replica) | `cmd/zeep-builder` | Only the registry proxy. Reached only by Orbit. | `BUILDER_SHARED_SECRET` only |
| **Registry proxy** (new, one replica) | `cmd/zeep-registry-proxy` | The configured npm upstream registries over HTTPS | Optional private-registry tokens |

- **The agent loop runs in Orbit, not in the builder.** Orbit assembles the prompt, calls the LLM, and executes each tool call. The builder is only a tool executor: it reads and writes files in a per-session git working copy, runs a fixed set of build steps, and serves the last successful build as the preview.
- **The builder has no internet, no database, and no LLM key.** It has no route to Postgres, makes no LLM calls, and holds no secret other than the shared HMAC secret it uses to authenticate Orbit.
- **The registry proxy is the builder's only way out.** It forwards `GET` and `HEAD` requests to the npm upstreams you configure and injects private-registry credentials, so the builder never sees them.
- **`docker.sock` is never mounted** in any Orbit or builder container, in any shipped manifest.
- **Turns are queued in Postgres.** A message creates a turn. Any Orbit replica can claim it (row lease, `FOR UPDATE SKIP LOCKED`), so a session survives a replica restart and is never run by two replicas at once. The browser polls an append-only event log with a cursor; there is no streaming.
- **Everything the agent can do is a fixed tool.** `list_dir`, `read_file`, `write_file`, `edit_file`, `run_build` (`install`, `typecheck`, `lint`, `build` only), `get_build_logs`, `orbit_get_app_schema`, `orbit_list_auth_providers` and `propose_backend_change`, plus `ask_user` and `propose_build_plan` while [planning](#planning) is on. There is no shell tool.
- **Backend changes need confirmation.** The two Orbit read tools are scoped to the session's linked backend app and run with the session owner's permissions. When the agent wants a new table, column or policy, it emits a proposal and the turn pauses. The user confirms or rejects it; a confirmed proposal is applied through the same path as "Edit with AI" (same validation and RBAC, audit origin `ai_builder`) and requires write access on the backend app.
- **One commit per turn.** After each turn the builder commits the changes, and Orbit stores an incremental `git bundle` of that commit in Postgres (`builder_snapshots`). The builder volume is a cache: if it is lost, Orbit restores the session from those snapshots.
- **Reverting** restores the working copy to the state after an earlier turn as a *new* commit (history is not rewritten), rebuilds the preview, and makes no model call, so it spends no tokens.
- **Rebuilding the preview.** The preview is derived data that lives in the builder's workspace (`.orbit/preview`); only the git history is snapshotted in Postgres. When the workspace is lost (the builder restarts where `/work` is not a persistent volume, or the volume is replaced), the code can be restored but the preview is gone. When you open the session, `POST /dashboard/api/builder/sessions/{id}/preview-token` answers `available: false` (a failed probe answers `true`) and the dashboard asks for one rebuild with `POST /dashboard/api/builder/sessions/{id}/preview/rebuild`: `202` with a `rebuild_preview` turn, `409` when a turn is already running or the session has no snapshot to restore from, `404` for a session that is not yours or is archived. The worker restores the workspace if needed, installs and builds: no model call, no commit, no budget, so it costs the time of an install plus a build and no tokens. A failed rebuild is not retried automatically; the panel shows the error and a **Rebuild preview** button. A persistent volume for `/work` avoids the wait altogether (the Helm chart mounts one).
- **Sessions are owner-only.** A superadmin cannot read other users' sessions. Using the builder requires at least viewer access on the backend app; confirming a backend change requires editor or admin.

## Home chat and My projects

When the builder is available, the dashboard opens on a chat-style home instead of the apps list. This is a second way in; the existing screens and deep links are unchanged.

- **Home (`/dashboard/`).** One message box. Starting a project creates a builder session and sends the message as its first turn, then opens `/builder/:id`. An optional **Project name** field sits under the message: a name typed there is kept as the project title (the plan never replaces it) and names the GitHub repository. Left empty, Orbit names the project from the message and, when the plan is approved, from the plan's title. A selector chooses the backend: a new one (created by the builder) or one of the backend apps the user can already see. Four suggestions fill the box without sending. "Continue where you left off" lists the three most recently updated sessions.
- **If the first message fails** (for example a rate limit), the session that was just created is kept and the next attempt sends the message to it, so no empty session is left behind and nothing is deleted. A backend that the builder created is not removed when a session is archived; delete it from **Apps** if it is no longer needed.
- **My projects (`/dashboard/projetos`).** One card per builder session the user owns (title, status, backend app, last update, "Open chat" and "Backend") and one card per backend app the user can see that none of the user's sessions uses ("Open backend" and "Create frontend with AI", which starts a session on that backend). Status is *Published* when the session has a published frontend, *Building* with the current milestone (for example "milestone 2 of 4") when it has a brief, and a neutral label otherwise; a backend without a session is *Backend only*. Filters (All, Building, Published, Backend only) and the search box work on the loaded list. A backend used only by another user's session also appears as *Backend only*, because sessions are owner-only.
- **The builder page** opens in the same shell, with the sidebar collapsed to icons (each with a name and a tooltip). `/builder/usage` and every other deep link (`/apps/:id`, `/data-browser`, `/logs` and so on) keep the advanced layout.
- **Advanced mode.** A switch in the header (simple shell) and at the bottom of the advanced sidebar toggles between the two interfaces. The choice is stored in the browser (`localStorage`, key `orbit.mode`, `simple` or `advanced`); it is per browser, not per account, and falls back to memory when storage is blocked. With the builder available the default is simple. In advanced mode `/dashboard/` opens `/apps`.
- **Behavior change:** after login, and on `/dashboard/` for a signed-in user, Orbit now goes to `/dashboard/` (it used to go to `/dashboard/apps`). Users whose saved mode is advanced, and every user on an installation where the builder is not available (`BUILDER_URL` unset, disabled, or any other reason in `GET /dashboard/api/builder/status`), still end up on `/apps`; the home and My projects are never shown without the builder. A superadmin sees the reason on **Apps**, in the disabled "Create with AI" entry.
- **API.** Each row of `GET /dashboard/api/builder/sessions` carries `brief_version`, `milestones_total` and `milestones_done` (zeros when the session has no brief), computed for the whole list in two queries.
- **On a phone** the sidebar is replaced by a bottom bar (Chat, My projects, More); More opens a sheet with New project, recent projects and the account actions.

## Projects without a backend

A project can be a static site or landing page with no backend app. On the chat home, the backend selector offers **No backend (a site)** next to **New backend** (the default) and the existing apps. `POST /dashboard/api/builder/sessions` accepts `backend: {"mode": "none"}`; `template_id` is rejected in this mode.

- **What it creates.** A session with `backend_origin = none` and `backend_app_id = null` (the HTTP view returns `null`). No Orbit app, no `orbit.config.ts`, no SDK, no login. The workspace starts from the `site` template (`builder/templates/site`): Vite, React, TypeScript, Tailwind and the same `orbit-ui` kit as the default template, one page of anchor sections. The session keeps `template_kind = default`; `backend_origin` is what tells the two apart.
- **What the agent cannot do.** `orbit_get_app_schema`, `orbit_list_auth_providers`, `propose_backend_change` and `propose_backend_plan` are hidden and answer "unknown tool". Confirming a backend proposal on such a session returns `409` (`this project has no backend`). The prompt says so and tells the agent not to invent business facts and to use links for contact, not a form that stores data.
- **Planning.** A planning turn asks whether the project saves data or has accounts. If the user says yes, the plan covers the static part only and says the saving part needs a backend: the plan card and the project header offer **Add a backend**, and once it is added the assistant plans the data part (the existing pages are kept; the plan lists what to wire). The assistant never adds a backend itself.
- **Adding a backend later.** The builder header of such a project has **Add a backend**, and the plan card offers it next to **Approve**. A dialog asks for a new, empty app or one of your existing apps and says what happens: SDK files and a guide for the assistant are added to the project, the preview is rebuilt, and it cannot be undone (versions from before the step can no longer be restored). `POST /dashboard/api/builder/sessions/{id}/backend` with `{"mode": "new"}` or `{"mode": "existing", "app_id": "..."}` records an `attach_backend` turn (`202`) that makes no model call; the worker adds the files, commits, creates the app (mode new) and sets the session's backend, then installs and builds. If any step before the session is updated fails, the workspace is put back to the version it had. `409` when the project already has a backend or a turn is running, `404` for an app you cannot see, `400` for a project made from a company template. A plan or question card that was pending is closed in the same step, and the builder then asks the assistant, in the language of the interface, to plan the part that saves data.
- **Default.** **New backend** stays the default on the chat home. In a measurement with the real model (5 briefs: 2 sites, 3 apps that save data) the sites built directly and every app went from the static plan to **Add a backend** and on to a data plan, with the attach and its rebuild green. Starting an app on "No backend" costs an extra click and an extra planning round, and there is no usage data on which case is more common, so the home keeps the shorter path for apps; "No backend (a site)" is one selection away.
- **Builder image.** `Dockerfile.builder` copies both templates; the builder health reports `site_template_version`, which Orbit pins on the session.
- **Upgrade.** The migration makes `backend_app_id` nullable and widens the `backend_origin` check to accept `none`. It is idempotent and runs with the rest of the provisioning.

## Enabling it

Orbit reads three variables on its side (the builder daemon and the proxy have their own, listed under [Environment variables](#environment-variables)).

| Variable | Default | Behavior |
|----------|---------|----------|
| `BUILDER_URL` | empty | Base URL of the builder, for example `http://builder:8081`. **Empty means the feature is off**: no worker goroutine and no sandbox client are created, and every builder route except `GET /dashboard/api/builder/status` answers `503 {"error":"builder not configured"}`. |
| `BUILDER_SHARED_SECRET` | none | HMAC key shared by Orbit and the builder. Used to sign Orbit-to-builder requests and the preview token. At least 16 bytes. Required when `BUILDER_URL` is set: Orbit refuses to start if it is missing or shorter, and the builder daemon refuses to boot the same way. |
| `BUILDER_WORKER_CONCURRENCY` | `2` | Maximum number of turns one Orbit replica runs at once. Unset, empty, non-numeric or less than 1 falls back to `2`. |

Use the same `BUILDER_SHARED_SECRET` value on Orbit and on the builder. Generate it yourself, for example with `openssl rand -hex 32`, and never commit it.

### Docker Compose

The repository's `docker-compose.yml` defines the `builder` and `registry-proxy` services under the `builder` profile, and builds their images from `Dockerfile.builder` and `Dockerfile.registry-proxy`. Without the profile, only `zeep` and `db` start.

In `.env`:

```bash
DASHBOARD_BOOTSTRAP_SECRET=<a long random value, from your secret store>
BUILDER_URL=http://builder:8081
BUILDER_SHARED_SECRET=<at least 16 bytes, from your secret store>
```

Then:

```bash
docker compose --profile builder up -d
```

The shipped topology:

- `builder` is attached **only** to `builder_internal`, a network declared `internal: true` (no gateway, no outbound route). It cannot reach `db:5432` or the internet.
- `registry-proxy` is attached to `builder_internal` and to `egress` (a normal network). It is the only service on `egress`.
- `zeep` is attached to `default` and `builder_edge`, **not** to `builder_internal`, so code running in the builder cannot open a connection to `zeep:8080`. It reaches the builder through `builder-edge`, a TCP forwarder (`alpine/socat`, no application logic) on `builder_edge` and `builder_internal`, both `internal: true`. On `builder_edge` the forwarder answers as `builder`, so `BUILDER_URL=http://builder:8081` is unchanged. The builder never initiates a connection to Orbit; Orbit always calls the builder.
- The builder runs as uid 1000 with a read-only root filesystem, all capabilities dropped, `no-new-privileges`, `pids_limit: 512`, `cpus: 2` and `mem_limit: 4g`. Workspaces live on the `builder_work` volume.

Optional variables for the proxy are read from `.env` (`REGISTRY_PROXY_UPSTREAMS`, `REGISTRY_PROXY_TOKEN_DEFAULT`, `REGISTRY_PROXY_TOKEN_COMPANY`).

### Helm

`builder.enabled` is `false` by default. With it off, the chart renders no builder object and the Orbit pods get no `BUILDER_*` variable.

```yaml
# values.yaml
builder:
  enabled: true
  # Pick one. Prefer an existing Secret over a plain value.
  existingSecret: "orbit-builder"   # a Secret with the key BUILDER_SHARED_SECRET
  # sharedSecret: "<at least 16 bytes>"
```

When `builder.enabled` is `true`, the chart renders a builder Deployment (one replica, `Recreate` strategy), a PersistentVolumeClaim (default `10Gi`, `ReadWriteOnce`), a registry-proxy Deployment and Services, and, when `builder.networkPolicy.enabled` is `true` (the default), the NetworkPolicies described below. It also sets `BUILDER_URL` and `BUILDER_SHARED_SECRET` on the Orbit pods. The chart fails to render if neither `builder.sharedSecret` nor `builder.existingSecret` is set.

Relevant values (see `charts/zeep-orbit/values.yaml` for the full list):

| Value | Default | Notes |
|-------|---------|-------|
| `builder.image.repository` | `ghcr.io/zeeplabs/zeep-orbit-builder` | Tag defaults to the chart `appVersion`. |
| `builder.registryProxy.image.repository` | `ghcr.io/zeeplabs/zeep-orbit-registry-proxy` | Tag defaults to the chart `appVersion`. |
| `builder.resources.limits.memory` | `4Gi` | See [Sizing](#sizing). |
| `builder.resources.limits.cpu` | `2` | |
| `builder.persistence.size` | `10Gi` | |
| `builder.networkPolicy.dns.cidrs` | `[]` | Kubernetes only. Extra DNS destinations (CIDRs) added to **both** policies, builder and registry proxy, next to the default peer (pods `k8s-app=kube-dns` in `kube-system`). Empty keeps the render unchanged. Needed on EKS Auto Mode, which has no `kube-dns` pods: read the resolver with `cat /etc/resolv.conf` in any pod (the `nameserver` line, for example `172.20.0.10`) and set `["172.20.0.10/32"]`. A malformed entry fails the render, and so does a prefix wider than `/24` (IPv4) or `/64` (IPv6): these entries open port 53 (TCP and UDP) to the whole range, so list each resolver on its own (`/32`). **UNVERIFIED:** whether an `ipBlock` that matches a Service ClusterIP (usually the resolver's case) takes effect depends on whether the CNI evaluates policy before or after Service translation; it was not tested on an enforcing CNI, so check it on yours. It does nothing on a cluster that does not enforce NetworkPolicy. |
| `builder.requireNetworkIsolation` | `false` | Sets `BUILDER_REQUIRE_NETWORK_ISOLATION` on Orbit: new builder sessions and turns are refused unless the network self-test is `verified`. |
| `builder.networkCheck.publicAddr` | `""` | Public canary `host:port` (empty = `1.1.1.1:443`, `off` disables it). |
| `builder.networkCheck.extraAddrs` | `[]` | Extra `host:port` canaries that must be unreachable. |
| `builder.networkCheck.interval` | `""` | Period between self-tests (empty = `5m`, minimum `30s`). |
| `builder.offlineSteps` | `""` | `off` (empty), `auto` or `on`: sets `BUILDER_OFFLINE_STEPS` on the builder. Any other value fails `helm template`. |
| `builder.registryProxy.upstreams` | `https://registry.npmjs.org` | Becomes `REGISTRY_PROXY_UPSTREAMS`. |
| `builder.registryProxy.tokenDefault`, `tokenCompany` | empty | Stored in a Secret of their own (`<fullname>-registry-proxy`, rendered only when a token is set) and exposed only to the proxy as `REGISTRY_PROXY_TOKEN_DEFAULT` and `REGISTRY_PROXY_TOKEN_COMPANY`. They are not in the main chart Secret, which the Orbit pods load whole with `envFrom`. |
| `builder.nodeSelector`, `tolerations`, `affinity`, `priorityClassName` | `{}`, `[]`, `{}`, empty | Kubernetes only. Scheduling of the builder pod. Empty renders nothing, so the default manifests are unchanged. |
| `builder.registryProxy.nodeSelector`, `tolerations`, `affinity`, `priorityClassName` | same | The same four values for the registry proxy. |

**Dedicated nodes.** Placing the builder and the registry proxy on dedicated nodes with their own security group is the one control in this list that does not depend on the CNI enforcing NetworkPolicy: a security group on the node pool that blocks your database and internal ports applies to every pod on those nodes, whatever the CNI does. Taint the pool and add a matching `tolerations` entry so other workloads stay off it. It is coarse (the whole pod, and the builder and the proxy have different needs: the proxy needs internet egress, the builder must not have it), so give the two their own pools or security groups. On EKS Auto Mode this means a NodeClass with its own security group selector plus a NodePool with a taint; check the AWS documentation for the exact fields. The builder's own isolation checks are not replaced by this: test from inside the builder that it cannot reach your database or the internet.

**Warning: the builder volume is zonal.** The builder PVC is `ReadWriteOnce` and, on most clouds, bound to a single zone. If `nodeSelector` or `affinity` restricts the pod to nodes that do not cover that zone, the builder pod stays `Pending`. Restrict it to the zone of the volume (or create the volume where the pool is, before the first install). The Deployment uses `Recreate`, so a node loss interrupts running builds until the pod is rescheduled.

`priorityClassName` is optional and has no default: a high priority can evict other pods, a low one can starve the builder.

The Kustomize Component has no values: add the same fields to the builder and proxy Deployments with a patch in your overlay.

### Kustomize

`k8s/builder` is a Kustomize **Component**. A Component cannot be applied on its own, and Kustomize rejects an overlay that lives inside the base directory, so use it from an overlay **outside** `k8s/`:

```yaml
# my-overlay/kustomization.yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../k8s
components:
  - ../k8s/builder
```

```bash
kubectl apply -k my-overlay
```

The Component adds the builder, the registry proxy and the NetworkPolicies, and patches the `zeep-orbit` Deployment with `BUILDER_URL` and `BUILDER_SHARED_SECRET`. Create the Secret before applying it, outside GitOps (`k8s/builder/secret.example.yaml` is a template, not a value to commit):

```bash
kubectl create secret generic zeep-orbit-builder-secret \
  --from-literal=BUILDER_SHARED_SECRET="$(openssl rand -hex 32)"
```

The manifests reference `ghcr.io/zeeplabs/zeep-orbit-builder:latest` and `ghcr.io/zeeplabs/zeep-orbit-registry-proxy:latest`. Pin the tags in your overlay.

The Component has no values: to allow a cluster resolver that is not a `kube-dns` pod (EKS Auto Mode), patch both NetworkPolicies in your overlay with an extra `ipBlock` peer on port 53. `k8s/builder/networkpolicy.yaml` carries a commented example. The same ClusterIP caveat as for the Helm value applies (UNVERIFIED).

### Images

The release workflow publishes two images next to the main one, with the same tag scheme: `ghcr.io/<repository>-builder` and `ghcr.io/<repository>-registry-proxy` (for this repository, `ghcr.io/zeeplabs/zeep-orbit-builder` and `ghcr.io/zeeplabs/zeep-orbit-registry-proxy`). The main image name and tags are unchanged. Whether the first tagged release actually publishes all three images has not been checked yet.

## Superadmin configuration

After deployment, a superadmin completes setup in the dashboard, under **Integrations**. Until then the builder reports itself as unavailable and nobody can start a session.

1. **Model provider** (the **AI** tab). The builder uses a provider row of the existing AI provider configuration. Three kinds are supported:
   - `openai`: the OpenAI API, with an API key and a model.
   - `openai_compatible`: any server that speaks the OpenAI Chat Completions API (for example Ollama, vLLM, Azure OpenAI or a gateway). It needs a **base URL** and a model. The API key is optional for this kind.
   - `anthropic`: the Anthropic Messages API, with an API key and a model. It has no base URL setting (a gateway is reached through `openai_compatible`).

   For `openai` and `anthropic` the model is picked from Orbit's model catalog (see [Model prices](#model-prices)); the API refuses any other model with `model is not in the catalog`. A provider row left on a model outside the catalog (for example one saved before the catalog existed) keeps the builder unavailable with the reason `model_not_in_catalog` until a superadmin picks a catalog model. The "Build with AI" and "Edit with AI" drawers keep working with it.

   The key is encrypted at rest and never returned by the API (only `has_key`). Updating the model without sending the key keeps the stored key.

   The base URL must be an absolute `http` or `https` URL without credentials, query string or fragment. Private and loopback hosts are allowed (an Ollama container on an internal network is a supported setup); link-local and cloud-metadata addresses are rejected. The check is made when you save and again when the connection is made, on the IP address actually dialed, so a hostname that resolves to a blocked address is also refused. If `HTTP_PROXY` or `HTTPS_PROXY` is set in Orbit's environment, the connection goes to that proxy, so the dial-time check sees the proxy's address. Orbit therefore also checks the target host (literal and resolved addresses) before it chooses the proxy; what the proxy itself resolves is covered by the proxy's own egress policy.

2. **Builder settings** (the **AI Builder** tab).

   | Setting | Default | Allowed range |
   |---------|---------|---------------|
   | Enabled | off | |
   | Model provider | `openai` | `openai`, `openai_compatible` or `anthropic` |
   | Context window (tokens) | `128000` | 4096 to 2000000 |
   | Session token budget | `0` (unset) | 0 to 10^12 |
   | Monthly token budget per user | `0` (unset) | 0 to 10^12 |
   | Currency | `USD` | a three-letter ISO 4217 code |
   | Session cost budget | `0` (no money limit) | an amount in USD |
   | Monthly cost budget per user | `0` (no money limit) | an amount in USD |
   | Max steps per turn | `40` | 1 to 200 |
   | Max fix iterations (failed builds per turn) | `3` | 1 to 20 |
   | Max seconds per turn | `600` | 10 to 3600 |
   | Planning | `required` | `required`, `suggested` or `off` (see [Planning](#planning)) |
   | Planning model | empty (the provider's own model) | a model of the selected provider (see [Planning model](#planning-model)) |

   **Max steps per turn** counts the model calls that do work. A turn stopped by it, or by **Max fix iterations**, ends `limit_reached` after one extra closing call, outside the limit and with tools disabled, that asks the model for a handover: what is done, what is missing and what to ask next (for the fix limit, which build error persists and what to check). A turn that finishes within the limit has no closing call, and a closing call that fails or does not fit the budget or the turn time only means there is no handover. The closing call is billed like any other.

   Token budgets count every token of a call: input, cached input, cache write and output. **Both token budgets must be greater than zero.** With either one at `0`, the builder reports itself unavailable (`budget_not_configured`) and **Create with AI** is disabled; sending a message to an existing session is refused the same way. If a cap is set back to `0` while a turn is already running, that turn's next model call is refused and the turn ends with a `budget_exceeded` event. The budget is checked before each model call, against what was already recorded, so the call that crosses the limit is the last one. The monthly budget counts the calendar month in UTC. A settings change applies to the next turn without restarting Orbit.

   The two cost budgets are optional and work the same way, in money: see [Usage and cost](#usage-and-cost). When usage reaches 80% of any budget, the session timeline shows a notice, once per session and budget.

3. **Persona and rules** (the **AI Builder** tab). Company text added to every session, after Orbit's own core prompt. The core prompt takes precedence: a company rule cannot switch off confirmation of backend changes, key isolation or app scoping. Persona and rules together are limited to 8000 characters. Every save that changes the content creates a new version (author and time recorded, older versions kept and visible in the history). A session uses the version that was active when it was created; later edits apply only to sessions started afterwards. Saves are audit-logged with sizes and version ids, not the text.

4. **Base templates** (the **AI Builder** tab). A session starts from the built-in default template (React, Vite, TypeScript and the Orbit TypeScript client), which is always available, or from a registered GitHub template that a superadmin has marked as available for the builder. Inactive templates are hidden from users even when enabled. A template can document its own conventions in an `ORBIT_AGENT.md` file at its root, which is added to the prompt, and can ship its own lint configuration: `run_build lint` runs it and the agent receives the violations. Each session records the template and version it started from.

   **UI kit.** The default template (version 2) ships Tailwind CSS 4 and a small component kit, `orbit-ui`, in `src/components/ui` (button, fields, table, dialog, select, tabs, toast, empty state, skeleton, badge; dialog, select and tabs are built on Base UI, icons come from `lucide-react`). The design tokens (colors, type, radius, shadow, motion) are CSS variables at the top of `src/index.css`; the agent changes an app's identity there and builds screens from the kit instead of writing primitives again. A template author can declare their own kit in `orbit-template.json`:

   ```json
   "ui_kit": {
     "name": "acme-ui",
     "components": "src/components/ui",
     "tokens": "src/index.css",
     "notes": "UI_KIT.md"
   }
   ```

   `name`, `components` and `tokens` are required; `notes` is optional and names a file the agent reads for the components' props. Paths are relative to the template root, made of letters, digits, dots, dashes and underscores, and must exist in the template (`components` needs at least one file under it). Orbit validates the declaration and writes a fixed sentence into the prompt from the values, so the manifest cannot add instructions. An invalid declaration (unknown key, bad path, missing file, manifest over 16 KB) is ignored and logged; the turn goes on without a kit. Precedence is unchanged: core rules, company standards, the template guide (the kit block is part of it), then the skills. A template without `ui_kit` gets nothing injected. Put the usual conventions in `ORBIT_AGENT.md` and document the components in the notes file.

5. **Skills** (the **AI Builder** tab). A skill is a short markdown guide the agent loads on demand, the way coding agents use `SKILL.md` files. The agent always sees a one-line index of the enabled skills (name and description) in its prompt and loads a skill's full text with the read-only `load_skill` tool when the description matches the task. With no enabled skill there is no skills section in the prompt and the agent is not offered `load_skill`.

   - **Built-in skills** ship inside Orbit (names start with `orbit-`). They are listed in the tab with a lock: you can turn them on or off, but not edit or delete them, and the server refuses any attempt (`409`, `skill_builtin_readonly`). Six ship today: `orbit-frontend-design`, `orbit-accessibility`, `orbit-react-patterns`, `orbit-responsive-layout`, `orbit-forms-and-states` and `orbit-crud-screens`. They are written for this builder's stack (React, Vite, TypeScript, `HashRouter`, the builder's tools; the template guide says how the app is styled), and the design skill yields to the company design system and the template guide. Two of them adapt open-source skills (Apache-2.0 and MIT); the attributions are in `internal/agent/skills/builtin/NOTICE.md`. The index space reserved for built-ins is 2500 characters, so a future built-in cannot push your own skills out of the agent's view.
   - **Custom skills** are uploaded by a superadmin as a `SKILL.md` file (a file picker or pasted text). The file starts with a frontmatter block between `---` lines with `name` and `description` (and optionally `license`), followed by the markdown body. Every other frontmatter key (`allowed-tools`, `hooks`, `model`, `version`, `source`, ...) is ignored and listed as a warning after the upload: a skill never changes the agent's tools or permissions. Uploading a name that already exists creates a new version; identical content creates nothing. Versions are kept and can be viewed; a custom skill can be turned off or deleted (soft delete, the history stays for audit, and the name can be uploaded again as a new skill). Names starting with `orbit-` are reserved.
   - **Limits** (fixed in code, no setting): name up to 64 characters of lowercase letters, digits and single hyphens; description up to 1024 characters (the limit of the Agent Skills format), one line; body up to 24 KiB; file up to 64 KiB; a turn may load at most 5 different skills; the skills index may hold up to 8000 characters in total, and an upload or an enable that would go over is refused (`409`, `skills_index_budget_exceeded`). Every enabled description is part of the index the agent reads on each turn, so long descriptions use the 8000-character budget quickly: keep them to what the agent needs to decide when to load the skill.
   - **Precedence.** A skill is reference guidance with the lowest priority: Orbit's core rules win, then the company persona and rules, then the template guide, then skills. A skill cannot add tools, widen permissions or remove the user's confirmation of backend changes, and the agent is told so each time one is loaded.
   - **Changes apply on the next turn.** Skills are resolved at the start of every turn and are not pinned to a session (unlike the persona), so turning a skill off or deleting it takes effect for running sessions on their next message. The timeline shows which skills the agent used.
   - **Privacy.** The text of a skill is sent to the configured model provider whenever the agent loads it. Do not put secrets or personal data in a skill. Uploads that contain a recognizable credential (private key, `sk-` and similar API keys, AWS, GitHub, Slack or Google tokens, JWTs) are rejected; this check is a safety net, not a guarantee. Skill changes are audit-logged (`builder.skill.create`, `version`, `enable`, `disable`, `delete`) with the name, version, hash and size, never the text.
   - **API.** `GET`/`POST /dashboard/api/builder/skills` and `GET`/`PATCH`/`DELETE /dashboard/api/builder/skills/{name}`, superadmin only. Errors carry a machine `reason`; validation failures (`400`, `skill_invalid`) add `fields` with one code per field.

## Planning

Before it writes code, the agent can ask the user a few questions and propose a build plan. The approved plan becomes the session's **brief**: the agent reads it on every later turn, and the app is built one milestone at a time. The goal is fewer wrong guesses on the first build, which are the most expensive turns.

### The setting

A superadmin sets **Planning** in **Integrations**, **AI Builder** (`planning_mode` in `PUT /dashboard/api/builder/settings`).

| Value | New session | Later in the session | "Plan first" switch |
|-------|-------------|----------------------|---------------------|
| `required` (default) | Starts with questions and a plan to approve. No code is written before the plan is approved. | The agent may ask or propose a plan before a large or unclear change. | Shown |
| `suggested` | Starts building as before. The agent plans first when the request is new, large or unclear. | Same as `required`. | Shown |
| `off` | Starts building as before. | The planning tools are not offered. | Hidden |

::: info Behavior change on upgrade
`required` is also the default for installations that already used the builder: after the upgrade, **new** sessions start with the questions. Sessions that already exist keep building as before, and have no brief until a plan is approved in them. Set **Planning** to `suggested` or `off` to keep the previous behavior.
:::

Switching from `required` to `off` while a session is still in its questions moves that session to building on its next message. The answers stay in the conversation, which the agent reads, but no brief is created from them. A turn already paused on a question or a plan finishes as it started.

### Planning model

Planning is a share of the spend that does not write code: the agent asks questions and writes a plan. A superadmin can run those turns on a cheaper model with **Planning model** in **Integrations**, **AI Builder** (`planning_model` in `PUT /dashboard/api/builder/settings`).

- **The default changes nothing.** Left empty, every call of every turn uses the provider's own model, as before.
- **Same provider only.** The planning model is a model of the provider selected in **Model provider**: one key, one set of failure modes. For `openai` and `anthropic` it must be a catalog model (the API refuses any other with `planning_model must be a model of the selected provider's catalog`); a deprecated model the setting already holds stays valid. For `openai_compatible` it is any short text. Changing the provider clears the saved planning model unless the same request sets a new one.
- **What runs on it.** Calls of a plan-mode turn: the questions, the plan, and a revision of a rejected plan. When the user approves a plan and the same turn goes on to build, the build calls use the provider's own model. History compaction always uses the provider's own model. Each call is recorded and priced under the model that answered it.
- **It never stops the builder.** If the planning model cannot be used (for example it left the catalog, or the provider cannot be built), the planning turn runs on the build model and a warning is logged. Only the build model decides whether the builder is available.
- **Budgets.** Token and cost budgets count the calls of both models together.
- **Check the share.** In the usage report, group by **Purpose** (`group_by=purpose`) to see what planning costs against building, and by **Model** to see which model answered.
- **Decide with evidence.** Whether a cheaper model plans well enough is a quality question. A test that is off by default and spends real tokens (`go test -tags planningeval`, see the header of `internal/agent/planning_eval_test.go`) sends the same 12 briefs through the real plan-mode turn on each model and prints one result line per brief, with the plan text anonymized for a blind read.

### Questions

While planning, a turn runs in **plan mode**: the agent is offered only the read tools (`list_dir`, `read_file`, `get_build_logs`, `orbit_get_app_schema`, `orbit_list_auth_providers`, and `load_skill` when skills are enabled) and the two planning tools. It cannot change files, run a build or propose a backend change. This is enforced by the agent loop, which refuses any other tool call without running it, not only by the prompt. With an existing backend app, the agent is told to read its schema before asking.

`ask_user` shows a card in the chat with 1 to 4 questions, each with 2 to 5 options (single or multiple choice). The card always adds a text field and **Decide for me**; a question left blank is also decided by the agent. **Send answers** sends the round; **Start building now** sends what was picked and ends the questions, and the agent then proposes the plan with what it has, listing the open points as assumptions.

The agent may ask at most 3 rounds in a plan-mode turn and 1 round in a build turn. Over that, the call is refused and the agent is told to propose the plan. "Back to questions" on the plan card allows one more round.

### Build plan

`propose_build_plan` shows the plan as a card: a summary, the screens, the data (each table with who can read it), the look, the agent's **assumptions** (set apart, because the user did not decide them), what is not included, 1 to 8 numbered milestones and an estimate of the cost (below). A table readable by anyone without signing in, or with no declared access, is highlighted. The data list is intent in words: tables are created later through a backend proposal, which the user confirms as usual.

- **Build this** approves the plan. It is stored as the next brief version and the same turn goes on to build the first milestone that is not done, with no other message.
- **Ask for changes** sends the user's words (up to 2000 characters) back to the agent, which proposes a new plan.
- **Back to questions** asks for one more round of questions, then a new plan.

A plan's arguments must fit in 8 KiB and its compact form in 6000 characters; over either limit the call is refused and the agent shortens the plan. The brief in the prompt is therefore never cut.

### Brief and milestones

- **Versions.** Each approval stores a new version of the brief (`builder_briefs`). The newest one is the brief. A session with a brief has a **Brief** button in its header, with the milestones built (for example "Brief · 1/3"), that opens the brief, the state of each milestone and the older versions, read-only. To change the brief, ask the agent in the chat: it proposes a revised plan, which the user approves as a new version.
- **In the prompt.** The brief is added to the agent's prompt as `APP BRIEF`, after the company rules, the template guide and the skills index, with lower priority than Orbit's core rules and the company standards. The current milestone and the progress go in the session context.
- **In the code.** Build turns write the brief to `ORBIT_BRIEF.md` at the root of the project, next to `ORBIT_AGENT.md`, when the file differs from the brief. It ships in the downloaded ZIP and is not part of the built site.
- **One milestone per turn.** The agent is told to build one milestone, stop and say what is next. After a turn, **Continue: \<next milestone\>** builds the next one. A milestone is done when a turn that built it ends `completed`, or when a revised plan marks it as already built. A turn that fails or hits a limit leaves it pending, and **Continue** offers it again. A turn the agent ends early still counts as done; the user corrects it in words.
- **Plan first.** In a session that is already building, the **Plan first** switch next to the message box sends the next message as a plan-mode turn: questions and a plan, and no code written until it is approved.

### Estimate

The plan card shows a range of tokens and, when the data allows it, of cost, for one milestone and for the milestones of the plan not yet built. It is computed by the server from the completed build turns of the installation in the last 90 days, for the provider and model configured now: the 25th to 75th percentile per turn. Under 10 such turns the card says there is no estimate yet; under 10 turns with a price for every call, it shows tokens only. Cost uses only turns after the last currency change.

- The figures come from every user of the installation, aggregated. A user can therefore infer the typical cost of a build on the installation.
- The first build of an app usually costs more than a later milestone. When there are at least 10 completed turns of milestone 1 and at least 10 of later milestones, the plan range is the first-milestone range plus the later range for each remaining milestone (`basis: "split"`). With fewer in either group, one range is used for every milestone (`basis: "single"`). Turns that planned are not part of either sample.
- It is an estimate from past builds, not a quote and not a budget.

### Data and audit

Answers and plans are chat content: they are sent to the configured model provider and stored with the conversation, like messages. They are not written to the audit log. Answering a round, approving and revising a plan are audited without their text (`builder.questions.answer`, `builder.plan.approve` with the version and the number of milestones, `builder.plan.revise`). Model calls of plan-mode turns are recorded with the purpose `planning` and count toward the budgets like any other call.

### API

All routes are owner-only, under `/dashboard/api/builder/sessions/{id}`. The three `POST` routes are rate-limited like `confirm` and require the `tool_call_id` of the card the user acted on: a card that was replaced answers `409`, and a repeated request answers `200` with `already_resolved`.

- `POST .../turns/{turn}/answers` with `{tool_call_id, answers: [{id, choices, text, decide}], skip}`.
- `POST .../turns/{turn}/plan/approve` with `{tool_call_id}`.
- `POST .../turns/{turn}/plan/revise` with `{tool_call_id, feedback, more_questions}`; `feedback` is required unless `more_questions`.
- `GET .../turns/{turn}/plan/estimate`: `{available, sample_turns, currency, milestones, milestone, plan, basis}` (`basis` is `split` or `single`, absent when not available), each range with `tokens_low`, `tokens_high`, `cost_micros_low` and `cost_micros_high` (`null` without a price).
- `GET .../brief` (`version: 0` when there is none) and `GET .../brief/versions/{v}`.
- `POST .../messages` accepts `plan_first` (refused when planning is `off`) and `milestone` (only the next pending milestone of the brief, otherwise `400`). The session detail carries `phase`, `brief_version`, `milestones_total`, `milestones_done` and `next_milestone`; each turn carries `mode`, `brief_version` and `milestone`.

## Usage and cost

Orbit records every model call the builder makes: the provider and model, what the call was for (a chat step or a history compaction), and its tokens in four classes (input at the full rate, cached input, cache write, output). The record holds counts and identifiers only, never prompt or reply text.

### Model prices

Prices are **per million tokens**, in USD, for input, cached input, cache write and output. They are shown under **Integrations**, **AI Builder**, in the **Model prices** card.

- **OpenAI and Anthropic.** The models and their list prices come from a catalog that ships with Orbit and changes only with an Orbit release; Orbit never fetches prices. The card shows them read-only with the date they were checked against the providers' pricing pages, and the price API refuses to write them. A model can have prices by prompt size: Claude Haiku 5.5 costs five times more when the prompt (input, cached input and cache write of the call) is over 100,000 tokens, and each call is billed at the tier its prompt falls in. A release can also carry a price that starts on a later date; the card shows it with that date.
- **OpenAI-compatible servers.** Their models have no list price, so a superadmin enters one row per model in the same card. When an optional price (cached input, cache write) is empty, those tokens are charged at the input price.

The card also lists the models used in the last 30 days that have no price: OpenAI-compatible models with no row, and OpenAI or Anthropic models that are not in the catalog.

The cost of a call is computed once, when the call is recorded, and stored with it. A price change (a new release, or an edited OpenAI-compatible row) affects only new calls; it does not rewrite history.

**"No price set"** means the model of a call had no price when the call was made. Such a call has no cost: it is not counted as zero, it does not stop the call, and it does not count toward the cost budgets. A total that mixes priced and unpriced calls is shown as the known amount plus the number of calls with no price, never as a full amount.

The figures are estimates from list prices and your own rows. They are not an invoice: discounts, taxes and the provider's own rounding are not included, so compare them with the provider's billing before relying on them.

### Currency

All prices, costs and money budgets are in USD, the currency both providers publish in; it cannot be changed. An installation that used another currency is moved to USD once, when Orbit starts on this version: the cost budget numbers are kept as they were, and the **Costs** card asks the superadmin to review them until the card is saved. Costs already recorded are not converted, and the usage report shows a note when the currency changed inside or after the selected period.

### Cost budgets

The **Costs** card has two optional budgets in money, next to the token budgets: one per session and one per user per calendar month (UTC). `0` means no money limit. They are checked before each model call against the cost already recorded, so the call that crosses the limit is the last one. Calls with no price do not count, so a cost budget does not limit a model that has no price (an OpenAI-compatible model with no row); the card warns when a cost budget is set and the model in use has no price. The token budgets always apply.

When a turn stops because of a budget, the chat says which one (session or month, tokens or cost).

### Where it is shown

- **In the chat.** Each finished step shows its tokens and cost in one line. Opening it shows the receipt: model calls, tokens by class, cost, working time, files changed, builds and the model.
- **In the session.** A strip under the page header shows the session total and, for each budget that is set, how much of it is used.
- **In the usage report** (`/dashboard/builder/usage`, linked from the apps page, from a session and from the **Costs** card). It shows a period of up to 366 days, grouped by day, model, purpose (chat, planning or compaction) or session, with the totals, the share of tokens spent on history compaction and a CSV download with one line per model call. Days are counted in UTC. A superadmin sees every user's usage, can group by user and can select a user to see only theirs. Everyone else sees only their own usage.

Usage per user is information about a person's activity. Only superadmins can read other users' usage, and a session's title is shown in the report only to the session's owner.

### API

- `GET /dashboard/api/builder/catalog` (any signed-in user): the model catalog: `currency`, `reviewed_at` and, per provider, the models with `deprecated` and their `prices`, each with `effective_from` and `tiers` (`max_prompt_tokens`, `0` meaning no limit, and the four prices as decimal strings, `null` when billed at the input price).
- `GET`/`PUT`/`DELETE /dashboard/api/builder/prices` (superadmin): the price table of OpenAI-compatible models. A price row has `provider`, `model`, `input_per_mtok`, `output_per_mtok` and the optional `cached_input_per_mtok` and `cache_write_per_mtok`, as decimal strings. A write or delete for `openai` or `anthropic` is refused with `prices of catalog providers cannot be changed`.
- `GET /dashboard/api/builder/sessions/{id}/usage` (session owner): totals, budgets in use and one receipt per turn.
- `GET /dashboard/api/builder/usage?from&to&group_by=day|user|model|purpose|session` and `GET /dashboard/api/builder/usage.csv?from&to`: the report and its export. `from` and `to` are UTC days (`YYYY-MM-DD`), both inclusive; the default is the last 30 days. A superadmin may add `user_id`; `group_by=user` is superadmin-only. The export is refused above 100000 rows.

Money is carried as integer micros (1 USD = 1,000,000 micros) in `cost_micros`; `null` means no price.

## Isolation model

What the shipped manifests enforce:

- The builder cannot reach Postgres, the Kubernetes API, cloud metadata or the internet. Its only reachable peer is the registry proxy (Compose: `internal: true` network; Kubernetes: NetworkPolicy).
- The builder holds no LLM key, GitHub key or Render key. Its environment contains only its own settings and `BUILDER_SHARED_SECRET`. Build steps run with an environment built from scratch from an allowlist (no inherited variables), so the shared secret does not reach code the agent can influence.
- Build commands are fixed argument lists run directly, never through a shell: `npm ci` (or `npm install` when the lockfile changed, with `--ignore-scripts`), `npx tsc -b`, `npm run lint --if-present`, and `npx vite build`. Each step has a timeout and the whole process group is killed on timeout.
- File paths are resolved and rejected if they leave the session directory or point into `.git`, `node_modules` or `dist`. Only text files are written, within per-file and per-session size limits.
- The builder runs as a non-root user with a read-only root filesystem and all capabilities dropped. In Kubernetes it also has no service-account token.
- Orbit-to-builder requests carry a signed token that expires after 60 seconds and is bound to the session, method and path. The proxy accepts only `GET` and `HEAD`.
- The registry proxy sends a private-registry token only to its own upstream, and refuses to send one to a plain-`http` upstream unless the host is loopback.
- The registry proxy forwards only the two read endpoints npm needs to install: package metadata (`/<name>`, `/@scope/<name>`, `/@scope%2F<name>`) and tarballs (`/<name>/-/<file>.tgz`, `/@scope/<name>/-/<file>.tgz`). Everything else, including the registry's own `/-/...` namespace (`/-/whoami`, `/-/npm/v1/tokens`, search, audit, dist-tags), gets `403` without reaching the upstream, so build code cannot use the private-registry token for account or token endpoints.

What it does **not** protect against:

- **One shared builder for all sessions: treat the builder as single-tenant.** All sessions run in the same container, under the same user (uid 1000), on the same volume and the same npm cache. Build steps only change their working directory to the session root; there is no per-session uid, chroot or namespace. A malicious dependency or a prompt-injected build script (the Vite config, an npm script) running for one user's session can read or modify another session's files under `/work`, including unpublished code, and can poison the shared npm cache (`/work/.npm-cache`) for later installs. The design assumes one installation belongs to one company whose users trust each other; it is **not** isolation between hostile users or between customers. Run one builder per tenant if that matters to you. The daemon marks itself non-dumpable on Linux, so a build step cannot read `BUILDER_SHARED_SECRET` from `/proc/<daemon pid>/environ` or attach to the daemon; that protects the secret, not the other sessions' files.
- **Code the agent writes still executes.** `npm run lint` and the Vite configuration are files the agent can edit, so they can run arbitrary commands as the builder user. The blast radius is the container: no secrets in the environment, writable `/work` and `/tmp` only, and the network limits above.
- **Disk limits are soft.** All sessions share one volume (`/work`). The builder caps each session root at 1 GiB on disk (`node_modules`, `dist`, `.git` and `.orbit` included): the size is measured every 5 seconds while a build step runs, the step's process group is killed when it passes the cap, and a session over the cap after a step fails that step and loses `node_modules/` and `dist/` (the next `install` and `build` recreate them). The shared npm cache (`/work/.npm-cache`) is emptied when it passes 2 GiB and no step is running. These caps are constants in the builder, not settings. They are not a quota: a step can overshoot by what it writes in 5 seconds, and code running in a step can write outside its session (anywhere in `/work`, in `/tmp`) because every session runs as the same user. Size the volume with headroom, and watch its usage.
- **CPU and memory limits come from the container runtime, not from the builder.** The builder process does not set resource limits itself. If you run it outside a container, only the step timeout and the output cap apply.
- **Public packages are trusted by the proxy.** The proxy forwards whatever the npm registry serves. There is no package allowlist, and `--ignore-scripts` is the only guard against install scripts.
- **Shared-secret compromise.** Anyone holding `BUILDER_SHARED_SECRET` can call the builder and mint preview tokens. Protect it like any other credential and rotate it by updating Orbit and the builder together.
- **Orbit detects network isolation, it does not create it.** Outside the shipped Helm, Kustomize and Compose manifests Orbit creates no network isolation at all, and even with those manifests the isolation is enforced by the platform (an `internal: true` network, a NetworkPolicy enforced by the CNI), not by Orbit or the builder. If the platform does not enforce what a manifest declares, the manifest still installs and the builder is **not isolated**, with no error. On any other platform (Swarm, ECS/Fargate, Nomad, Podman, plain `docker run`, Easypanel...) you must create the isolation yourself with that platform's own mechanism, then check it from inside the builder before enabling the feature. The builder ships a [network self-test](#network-self-test) that reports what it can reach in `GET /dashboard/api/builder/status`; `verified` means only "the configured canary destinations were unreachable at the last check", not "the builder can reach nothing else", and a compromised builder could misreport it. You can also verify by hand (see [Deployment caveats](#deployment-caveats)).
- **Network namespaces per build step are not available under the shipped security context.** Giving `typecheck`, `lint` and `build` an empty network namespace needs `unshare`/`clone` with namespace flags. With seccomp `RuntimeDefault`, all capabilities dropped and uid 1000 (what the chart sets), that call fails with `EPERM`; it works only with an unconfined or custom seccomp profile or `CAP_SYS_ADMIN`, which the builder does not use. Checked on a local Docker daemon, not on a Kubernetes node. See `.specs/features/builder-network-isolation/t2-feasibility.md` in the repository.
- **DNS is an exfiltration channel in Kubernetes.** The builder's NetworkPolicy allows port 53 to `kube-dns`, because the builder reaches the registry proxy by its Service name. The cluster resolver forwards names it does not own to upstream resolvers, so code in a build step can leak data by looking up names under a domain its author controls (for example `<data>.attacker.example`), even though it cannot open a connection to the internet. The data reachable that way is what the build step can read: the session files under `/work`, other sessions included (see above). Removing the DNS rule would require the builder to reach the proxy by IP (a fixed `clusterIP` on the proxy Service, or `hostAliases` with that IP), which depends on each cluster's Service CIDR and has not been tested, so the chart does not do it. Options if this matters to you: a DNS-aware policy that only resolves cluster names (Cilium `toFQDNs`, or a CoreDNS view or policy plugin for the builder's namespace), or a fixed `clusterIP` plus `hostAliases` in your own overlay and no port-53 egress. In Docker Compose the builder sits on an `internal: true` network; whether Docker's embedded resolver forwards external names for containers on internal-only networks depends on the Docker version and was not checked here.
- **A private scope that is not configured goes to the public registry.** A package scope with no `@scope=URL` entry in `REGISTRY_PROXY_UPSTREAMS` is resolved on the default upstream (public npm by default), which the proxy cannot tell from a public scope such as `@types`. If an operator forgets or mistypes a private scope, an attacker who published a package under that name on the public registry could get it installed (dependency confusion), install scripts included. List every private scope explicitly, and register the scope on the public registry when the organization owns it.
- **Tarball redirects to another host are refused.** The proxy follows a redirect only to a host that is itself a configured upstream, and answers `403` otherwise. A private registry that serves tarballs from another host (a CDN or object storage) will fail to install until that host is reachable some other way. Whether the registries in use redirect this way has not been checked here.
- **Scoped private registries are limited.** The proxy picks the upstream from the first path segment of the request. A scoped registry whose tarball URLs do not start with `/@scope/` (for example one served under a base path, such as `/reg/`) falls through to the default upstream and installs fail with `E404`. This was reproduced with Verdaccio; other registries served under a base path (Artifactory, Nexus) and GitHub Packages are expected to behave the same but were not tested. Only registries that serve tarballs at the root `/@scope/...` path are supported.

### Network self-test {#network-self-test}

Orbit does not create network isolation, so the builder checks it. From inside its own container, which shares its network with the build steps, it tries plain TCP connects to destinations that **must be blocked** (canaries) and to the one destination that **must work** (the registry proxy, the positive control). It runs once at start-up and then every 5 minutes. It has no platform-specific code: it does not know what creates the isolation, only what it can reach.

| Canary | What it tries | Configure |
|--------|---------------|-----------|
| `public` | `1.1.1.1:443`, a public address | `BUILDER_CANARY_PUBLIC_ADDR` / `builder.networkCheck.publicAddr`; `off` disables it |
| `orbit` | The Orbit Service (the chart and the Kustomize base set it) | `BUILDER_CANARY_ORBIT_ADDR`; set it yourself on other platforms, to the address Orbit answers on as seen from the builder's network |
| `extra-1`, `extra-2`, ... | Up to 8 more `host:port` that must be unreachable (for example your database) | `BUILDER_CANARY_EXTRA_ADDRS` / `builder.networkCheck.extraAddrs` |
| `control` | The registry proxy, derived from `BUILDER_NPM_REGISTRY` | none; it must be **reachable** |

A check sends only a TCP handshake (3 second timeout) and closes the connection at once: no byte is written, no credential is used. Hosts and ports never appear in logs or in the API, only the canary ids above.

**A canary name must resolve from the builder.** If a canary's name does not resolve, the builder cannot tell a wrong name from isolation (on a Docker internal network the resolver gives the same answer to both), so that canary is not tested: it can never fail, and it does not count towards `verified`. The builder logs a warning with the canary id when that happens. Point `BUILDER_CANARY_ORBIT_ADDR` at a name the platform's resolver answers (on Kubernetes, the Orbit Service name the chart sets); on Compose the `orbit` name does not resolve by design, so no `orbit` canary is set there and the `public` canary does the work.

| State | Meaning |
|-------|---------|
| `verified` | No canary was reachable, the positive control worked, and at least one canary got a definitive negative (refused, unreachable, or filtered after its name resolved). A canary whose name does not resolve was not tested and does not count. |
| `failed` | At least one canary was reachable: the builder is **not** isolated from it. Reason `reachable`. |
| `unverified` | The check cannot prove isolation. Reasons (in the builder's health answer and logs; Orbit itself only reads the state, and treats a builder that reports nothing, such as an older version, as `unverified`): `not_run` (no check finished yet), `no_canary`, `no_control` (no registry configured), `control_failed` (the proxy is unreachable: everything is blocked, or the proxy is down), `inconclusive` (no canary got a definitive negative: only local errors, or names that do not resolve), `stale` (the last result is older than two intervals). |

**Where to see it.** `GET /dashboard/api/builder/status` returns `available` and `reason` to every signed-in user, and `network_isolation` (`verified`, `unverified` or `failed`) only to a superadmin, who also sees a banner on the builder page when it is not `verified`. The state is read from the builder's health answer on every request; Orbit keeps no copy, so every replica agrees.

**Requiring it.** By default the result is only reported. Set `BUILDER_REQUIRE_NETWORK_ISOLATION=true` on Orbit (Helm: `builder.requireNetworkIsolation`) to make the builder unavailable unless the state is `verified`: `available` becomes `false` with reason `network_isolation_unverified` or `network_isolation_failed`, and new sessions, messages, reverts and backend attaches answer `503`. A turn that is already running is **not** stopped, because a check can flip for a moment and stopping a turn loses the user's work. Installs where the check is inconclusive on purpose (no internet, an unusual network, Easypanel) should leave it off.

**What `verified` does not mean.** Only that the configured canaries were unreachable at the last check. It does not prove the builder can reach nothing else, it does not cover UDP or DNS exfiltration, and a fully compromised builder could report `verified`. It detects missing or misconfigured isolation, which is the common failure (see the EKS Auto Mode case in [Deployment caveats](#deployment-caveats)).

**Measured results.** The builder binary was run in Alpine containers on a local Docker daemon and its log line read; the signed `/v1/health` answer was covered by unit tests, not queried:

| Network | Result |
|---------|--------|
| Default `bridge` (internet reachable) | `failed`, canary `public` reachable |
| `--internal` network plus a proxy container | `verified` |
| `--network none` | `unverified`, reason `control_failed` |

On a platform where the shipped manifests apply (Compose, Helm, Kustomize) you set nothing and get the defaults. Everywhere else, set the three canary variables on the builder container, create the isolation with your platform's mechanism, and read `GET /dashboard/api/builder/status`.

### Offline code steps {#offline-steps}

The builder runs code the agent wrote in three steps: `typecheck` (`tsc -b`), `lint` (`npm run lint`) and `build` (`vite build`). None of them needs the network, because the dependencies are already installed. With `BUILDER_OFFLINE_STEPS` on, those three steps run through a helper that first restricts TCP `connect` and `bind` with [Landlock](https://docs.kernel.org/userspace-api/landlock.html), a Linux security module, and then runs the real command. The restriction is inherited by every process the step starts and cannot be lifted by them. It needs no extra capability and no change to the seccomp profile: the container keeps `drop: [ALL]`, the default seccomp profile, `runAsNonRoot` and the read-only root filesystem. The `install` step is never restricted: it must reach the registry proxy.

| Value | Behavior |
|-------|----------|
| `off` (default, also empty) | The steps run as before. |
| `auto` | Use the restriction where the host supports it. Where it does not, run the steps unrestricted and log one warning at start-up. |
| `on` | Require it. Where the host cannot provide it, the three code steps fail with `offline_unavailable` (HTTP 424, an environment problem the agent shows to the user, not something the model can fix). |

At start-up the builder asks the kernel for its Landlock ABI (TCP rules need version 4 or newer, Linux 6.7+) and then **proves** the restriction works: it opens a loopback listener, checks that a plain connect succeeds, and checks that the same connect through the helper is refused with `EACCES`. Only then is the state `active`. The result (`off`, `active` or `unavailable`) is logged once with a reason code (`landlock_unavailable`, `landlock_abi_too_old`, `self_test_not_blocked`, `self_test_error`) and reported by the builder's health answer as `offline_steps`.

**This is defense in depth, not network isolation.** Landlock's network rules cover **TCP only**:

- **Every non-TCP protocol is not covered**: UDP (including DNS to the resolver), SCTP, ICMP and Unix sockets. Code in a step can still send UDP datagrams, the DNS channel described under [What it does not protect against](#isolation-model). Platform isolation and the [network self-test](#network-self-test) stay necessary.
- It depends on the kernel: Linux with Landlock network rules (6.7 or newer), on amd64 or arm64. Measured on an EKS Auto Mode dev cluster: Landlock ABI 7 from a pod with the chart's securityContext. It is a Linux-only feature; on any other host the state is `unavailable`.
- **Compatibility risk.** A project whose `lint` or `build` fetches from the network at step time (for example a Vite plugin that downloads a font) fails with `EACCES` where it worked before. Install-time downloads already fail under `--ignore-scripts`; build-time ones are the new surface. That is why the default is `off`.

**Measured.** In a container with the chart's flags (uid 1000, all capabilities dropped, read-only root, default seccomp), the default template installed normally and then `tsc -b`, `npm run lint` and `vite build` through the helper all exited `0` and produced the bundle, while a TCP connect from the same helper failed with `EACCES` and the same connect without the helper succeeded.

Set it with `BUILDER_OFFLINE_STEPS` on the builder (Helm: `builder.offlineSteps`, Compose: `BUILDER_OFFLINE_STEPS` in `.env`, Kustomize: patch the env in your overlay).

## Preview security

The preview serves static output generated from untrusted code, so it must not run with the dashboard's privileges. Three measures are applied together:

1. Every preview response carries `Content-Security-Policy: sandbox allow-scripts allow-forms allow-popups allow-modals`, which gives the page an opaque origin even if it is opened in its own tab.
2. The dashboard embeds it in an `<iframe sandbox="allow-scripts allow-forms allow-popups allow-modals">` **without** `allow-same-origin`.
3. The dashboard session cookie is `HttpOnly`, `SameSite=Strict` and `Path=/dashboard`, so the browser does not send it from the opaque origin.

Because the sandboxed frame has no cookie, the preview route authenticates with a short-lived signed token instead. The dashboard asks for one with `POST /dashboard/api/builder/sessions/{id}/preview-token`. The token is an HMAC (keyed with `BUILDER_SHARED_SECRET`), valid for 10 minutes and bound to the session id and the owner's user id. It travels in the URL **path**, not in a cookie or query string: the iframe URL is `/dashboard/api/builder/sessions/{id}/p/{token}/`. The preview is built with a relative Vite base (`--base ./`), so `./assets/...` resolves under the same `/p/{token}/` prefix and scripts and stylesheets are authorized too; the proxy sets no cookie at all. Because the token is in the path, Orbit redacts that segment (`/p/***/`) in request logs and sends no `Referer` (`Referrer-Policy: no-referrer`); keep it out of any other log you add in front of Orbit (reverse proxy, CDN) or the token is exposed for its 10 minutes of validity. A token for another session, another user, or an expired or forged token gets `401` and nothing is forwarded. The token, the dashboard cookie and any `Authorization` header are never forwarded to the builder. Only `GET` and `HEAD` are accepted, and the route replaces the dashboard's `X-Frame-Options: DENY` with `SAMEORIGIN` so the dashboard can frame it.

The previewed app talks to the backend app's REST API like any other frontend. The REST API's CORS policy allows any origin without credentials, so the opaque-origin page can call it with an `Authorization` header. Browser storage (`localStorage`) is not available in an opaque origin, so the default template falls back to memory for the Orbit client's token storage; login does not persist across reloads of the preview. This affects only the preview, not the published app.

The first design carried the token in a path-scoped cookie; it was replaced on 2026-10-27 because browsers do not send cookies from a sandboxed (opaque-origin) iframe reliably, so scripts and stylesheets came back `401` and the page stayed blank. Consequences for generated apps: the template router is a `HashRouter` (the app is served under a changing path), and absolute `/something` URLs in code do not resolve in the preview (import assets from `src/` or use relative paths). The published app is built with Vite's default base `/` and is not affected. Verify the preview in a real browser on your own deployment.

## GitHub sync

Off by default. A superadmin turns it on under **Integrations → AI Builder → Save AI Builder projects to GitHub** (`github_sync`: `auto` or `off`).

- **What it does.** With `auto`, a new project gets a private repository in the GitHub organization where the GitHub App is installed, named after the project. A project with a name typed by the user gets it at once; one without a name gets it when its plan is approved, named after the plan's title, because a repository cannot be renamed without changing its URL. A project with no repository when a plan is approved (for example it was created while GitHub sync was off) gets one then. With planning in `suggested` mode or off there is no briefing phase: the repository is created with the project from the title Orbit chose, and that title is kept (a plan approved later does not rename it). Repositories that already exist keep their name. Every turn is saved as one commit on the `orbit/work` branch. `main` is created with the project's first (template) commit when the repository is first mirrored, and after that it does not move until Publish.
- **Postgres stays the source of truth.** The repository is a mirror. If GitHub is slow, rate limited or down, the turn still completes and the repository is marked behind; a background runner on the builder worker (polling every few seconds) catches it up with backoff. After repeated failures the repository is marked `failed`; if the branch was changed on GitHub outside Orbit it is marked `diverged` and Orbit stops writing to it. A `diverged` repository goes back to `pending` when `orbit/work` is again at the commit Orbit last wrote (the user reconciled it on GitHub) and a sync is requested; Orbit only reads GitHub for this check and never forces. GitHub's secondary rate limit (a `Retry-After` response) pauses every sync for that time; it is not reported as a permission failure. A turn tree the builder cannot read is retried and stored as `internal_error`. The builder header shows a repository chip, notices for these states and the actions that apply: **Create GitHub repository** (it asks for the name, suggested from the title and checked against GitHub; after a failed creation it keeps the name that was chosen), **Retry sync** (a `failed` repository that exists on GitHub) and, for a `diverged` one, **Check and resume sync** (the notice names the commit to put `orbit/work` back on). If the divergence was found on the very first copy Orbit has no recorded commit to compare with, so the sync can never resume there: the header offers **Create a new repository** instead, which gives the project a new repository and leaves the old one on GitHub exactly as it is (Orbit never deletes or changes it). A repository that was **deleted on GitHub** is recorded as `failed` with `repo_not_found` (by the next sync, or by **Check and resume sync** on a `diverged` one); the header then offers **Create a new repository**, which drops Orbit's row and turn records for the old one and fills the new repository again from the project's own history. Orbit asks GitHub once more before it does that, so a repository that answers again is left alone (`409 repo_exists`).
- **Organization only.** If the App is installed on a personal account, GitHub refuses repository creation for it and the project stays saved in Orbit only.
- **Publish with a repository.** Publish syncs the mirror inline, fast-forwards `main` to the latest work (`force:false`, so it never overwrites commits made outside Orbit), then creates the frontend app, the deploy key and the Render service. Publishing again fast-forwards `main` again. Refusals are `409` with a `reason`: `no_repository` (nothing created yet and never published; only when the sync is `auto` and GitHub is ready), `sync_off` (the project has a repository but the sync is off), `sync_failed`, `sync_diverged`, `sync_pending` (the mirror is still behind) and `remote_moved`.
- **Unchanged flow.** A project **without** a repository row keeps the previous publish when it was published before the sync existed, or while the sync is `off`: one commit per publish in a repository created at that moment. A project that **has** a repository row is different: with the sync `off`, Publish refuses with `sync_off` (it would ship a stale mirror). When the project lock is held (the sync runner, or another publish) a project with a repository answers `sync_pending`; `publish_in_progress` stays for projects without one.
- **Routes.** `POST /dashboard/api/builder/sessions/{id}/repo` creates the repository (`201`; `400` for an invalid name; `409` with a `reason`; `502` for a GitHub failure; `500` when the repository was created on GitHub but no row could record it, which is logged with the repository name and leaves it on GitHub). A name typed by the user is used as it is (taken means `409 repo_name_taken`); without a name, a failed creation retries the name it recorded, and otherwise the suggestion from the title is used, with `-2`, `-3`... (up to `-6`) when it is taken; the repository name the dialog suggests is already that free name. The same route gives a new repository to a project whose first copy was found `diverged` with no recorded commit, and to one whose repository was deleted on GitHub (`failed` with `repo_not_found`, confirmed by a new read of GitHub). `POST /dashboard/api/builder/sessions/{id}/repo/sync` asks for a sync (`202`; `409` when diverged and `orbit/work` is not where Orbit left it, which writes nothing; `502` with a fixed reason when GitHub cannot be read to check that, including `repo_not_found` when the repository was deleted). Both need access to the session and share the per-user rate limit of the other AI builder routes (30 per minute), because the diverged check reads GitHub.
- **Metrics.** `builder_github_sync_total{result}` counts the runner's passes and the syncs Publish runs inline; `builder_github_sync_pending` is an installation-wide value that every replica reports, so aggregate it with `max`, not `sum`; `builder_github_sync_duration_seconds`, `builder_github_write_requests_total` (it counts every authenticated write of Orbit's GitHub client, which includes frontend app and deploy key setup, not only the builder's sync, so read it as a difference around one turn); one log line per sync pass. A repository behind for more than 15 minutes logs a warning, once per replica (the clock restarts when Orbit restarts).
- **Rolling deploy.** The project lock key changed from `builder-publish:` to `builder-repo:`. While old and new replicas run together, two publishes of one project can overlap; GitHub stays protected because the expected parent is checked and `force:false` is always used.
- **Not validated yet.** This was tested against a fake GitHub only. GitHub's real write limits, whether a new empty repository defaults to `main`, and `main` carrying commits made outside Orbit were not measured. A branch update that GitHub refuses with `422` (for example a branch protection rule or ruleset on `main` or `orbit/work`) is treated as "changed outside Orbit", because the response cannot be told apart from a moved branch without seeing GitHub's real answer; whether GitHub answers that way is not verified. Try it on a test organization before enabling it for users.

## Publishing

Publishing reuses the existing frontend-app pipeline. When [GitHub sync](#github-sync) is on and the project has a repository, Publish uses that repository instead of creating one (see below); everything in this section about a new repository then applies only to projects without one.

- **First publish.** The user optionally enters a subdomain. Orbit checks that GitHub and the deploy provider are configured, creates a private repository, pushes **one commit** containing the session's current tree, creates the frontend app record linked to the session's backend app, sets up the deploy key (as for any frontend app), and creates the Render static site. The default template is used for the build command and publish path.
- **Publishing again.** Orbit pushes one more commit on top of the last published one, and Render's auto-deploy builds it. Turns between publishes are **not** pushed.
- **History.** GitHub receives one commit per publish, not one per turn. Per-turn history stays in the session.
- **What is left out.** The pushed tree and the ZIP never contain `.git` or `node_modules` (at any depth), `dist` and `.orbit` at the project root, or environment files (`.env`, `.env.local`, `.env.production` and the like, in any letter case and at any depth), because they can hold a secret. `.env.example`, `.env.sample`, `.env.template` and `.env.defaults` are kept. A folder named `dist` below the root is source and is kept. Put values the app needs at build time in the deploy provider's environment settings, not in a file.
- **Failures.** Preconditions are checked before any side effect and answer `409` with a `reason` (`github_not_configured`, `deploy_not_configured`, `template_not_deployable`, `template_unavailable`, `nothing_to_publish`, `turn_in_progress`, `publish_in_progress`, `remote_moved`, and, with GitHub sync, `no_repository`, `sync_off`, `sync_failed`, `sync_diverged`, `sync_pending`). If the branch was changed outside the builder (`remote_moved`), nothing is pushed and the remote is never overwritten. A first publish that fails after the code is pushed but before it is linked to the session archives the new repository and frontend app, so a retry starts clean. If the repository itself is gone (deleted, renamed or the GitHub installation lost access), the publish fails with `502`, not `remote_moved`. A Render failure after the code is on GitHub leaves the frontend app in place with a failed deploy status, and the existing deploy retry applies. The session is never modified by a failed publish.
- **Without GitHub or Render.** The user can still download the source as a ZIP (`GET /dashboard/api/builder/sessions/{id}/download.zip`).

## Sizing

::: warning
These numbers come from one local run with **scripted builds on the default template**, not from real LLM sessions. Real sessions install more dependencies and run more builds. Re-measure on your own hardware and model before you rely on them.
:::

Measured on a local Docker run with the container limited to 2 CPUs and 2 GiB, default template:

| Measurement | Result |
|-------------|--------|
| One build, peak container memory | about 487 MiB |
| Three builds at the same time, peak container memory | about 1177 MiB |
| `node_modules` per session | about 110 MB |
| Shared npm cache | about 23 MB |

The memory figures are the cgroup `memory.peak`, which includes page cache, so they overstate the memory the processes actually hold.

What this means for the defaults:

- The builder allows `BUILDER_MAX_ACTIVE_SESSIONS` sessions at once (default `4`, range 1 to 1024). Beyond that it answers `429`, and Orbit keeps the turn `queued` and shows a waiting state. The shipped manifests do not set this variable, so the default of 4 applies.
- Each Orbit replica runs `BUILDER_WORKER_CONCURRENCY` turns (default `2`), so **2 Orbit replicas can send up to 4 concurrent builds**. For that reason the Helm chart and the Kustomize Component set the builder memory limit to `4Gi` (request `512Mi`, CPU limit `2`).
- The Compose file uses `mem_limit: 4g` and `cpus: 2`, the same memory as the Helm chart. It was sized from the measurement above, not from real LLM sessions; adjust it, or lower `BUILDER_MAX_ACTIVE_SESSIONS`, based on your own measurements.
- Plan disk for the workspace volume as roughly 110 MB of `node_modules` per session, plus sources and the shared npm cache. The Helm default volume is `10Gi`.
- Session workspaces are not purged automatically (see [Known limitations](#known-limitations)).

Nothing here has been measured with real LLM sessions, with several users, or with a larger template.

## Deployment caveats

- **Orbit does not create network isolation outside the shipped manifests.** Only the Compose profile, the Helm chart and the Kustomize Component ship isolation, and the platform enforces it. On every other platform you create it with that platform's mechanism, then check it (see the [platform matrix](#platform-matrix)) before enabling the feature.
- **Easypanel and Docker Swarm: isolation is unverified.** Whether Easypanel honors `internal: true` networks and profiles when it runs a Compose app has not been tested, and `easypanel.json` does not define the builder services. Do not assume the builder is isolated from the database there. If you deploy it on Easypanel or Swarm, verify from inside the builder container that it cannot reach Postgres or the internet before enabling the feature.
- **Kubernetes NetworkPolicy needs a CNI that enforces it** (for example Calico or Cilium). On a cluster whose CNI ignores NetworkPolicy, the policies in the chart and the Component are accepted and do nothing, and the builder is not isolated. This was observed on an EKS Auto Mode cluster: a pod under a `deny-all` policy (Ingress and Egress) still reached the internet, the cluster DNS and the database port, and no `PolicyEndpoint` object was created. The cause on the AWS side was not found. Test your own cluster before enabling the builder: create a throwaway namespace, apply a `deny-all` policy, start a pod, and check that it can no longer reach the internet or your database port.
- **DNS in the NetworkPolicies assumes `kube-dns` pods in `kube-system`.** The chart allows DNS only to pods labelled `k8s-app=kube-dns` in `kube-system`. EKS Auto Mode has no such pods: its DNS is managed by AWS and pods use a fixed resolver IP (for example `172.20.0.10`; the value follows the cluster's service CIDR). Where policy is enforced, the builder and the registry proxy would lose DNS there. Find the resolver with `cat /etc/resolv.conf` inside any pod (the `nameserver` line). List that IP in `builder.networkPolicy.dns.cidrs` (for example `["172.20.0.10/32"]`); it is added to both policies next to the default peer. Whether an `ipBlock` that matches a Service ClusterIP takes effect depends on the CNI and is unverified.
- **The builder is a single replica.** Its workspaces live on a `ReadWriteOnce` volume and the Deployment uses the `Recreate` strategy, so an upgrade or a node loss interrupts running builds briefly. Orbit restores sessions from Postgres snapshots when the volume is lost.
- **Compose host access.** `deploy/builder.compose.yml` is a development and evaluation stack with an `edge` TCP forwarder so a host process can reach the builder; it is not a production file. The `docker-compose.yml` profile is the reference topology.

### Platform matrix {#platform-matrix}

Orbit runs on any platform that can run its containers, but it ships network isolation only for Compose, Helm and Kustomize. Each cell below is tagged:

- **VERIFIED**: run by the maintainers, evidence below.
- **DOCUMENTED**: follows from the platform's own documentation or from this repository's manifests; **not tested**.
- **UNKNOWN**: not determined. Do not rely on it.

| Platform | What creates the isolation | How to check it | Known gaps |
|----------|----------------------------|-----------------|------------|
| **Docker Compose** | `internal: true` network for the builder, the proxy bridging it to an egress network (the shipped `docker-compose.yml`). **VERIFIED** on a minimal Compose file with the same topology; the shipped file itself was read, not run. | Run a probe container on the internal network: public IP, external names and Orbit must fail, the proxy must answer. **VERIFIED.** | Embedded DNS forwarding for internal networks was only exercised by the probe (an external name did not resolve). Extra networks or published ports added by an operator bypass it. |
| **Plain `docker run`** | `docker network create --internal` with the proxy container on it and on a normal network. **VERIFIED.** `--network none` also blocks everything, **VERIFIED**, but leaves no path to the proxy, so installs cannot work: not a supported topology. | The same probe. **VERIFIED.** | `--network host` and published ports bypass isolation (**DOCUMENTED**). The default `bridge` network is not isolated (**VERIFIED**: internet reachable). |
| **Kubernetes** | NetworkPolicy plus a CNI that enforces it (the shipped policies). **DOCUMENTED** (manifests). Enforcement is a property of the cluster: not enforced on the EKS Auto Mode cluster described above (reported by the maintainers, not reproduced in the repository). | A throwaway `deny-all` policy and a probe pod (see above). | CNI must enforce; DNS selector does not match EKS Auto Mode; DNS is an exfiltration channel. Whether the `networking.k8s.aws` policy CRDs (installed on that cluster) are enforced when standard NetworkPolicy is not: **UNVERIFIED**. |
| **Docker Swarm** | An overlay network created with `--internal`, the proxy attached to it and to an egress network. **DOCUMENTED**, not tested. | Same probe as a one-off service on that network. **UNKNOWN** whether overlay internal networks behave like bridge ones. | Routing mesh, published ports and multi-node behavior: **UNKNOWN**. |
| **AWS ECS / Fargate** | `awsvpc` mode: the task's security group egress rules and the subnet routing. **DOCUMENTED**, not tested. Orbit ships no task definitions. | A one-off task in the same security group and subnet. How to do this on Fargate without `execute-command`: **UNKNOWN**. | The proxy needs its own security group with internet egress. DNS to the VPC resolver stays reachable unless blocked. Any other Fargate egress path: **UNKNOWN**. |
| **Nomad** | Depends on the network mode and the CNI or firewall the operator chooses. **UNKNOWN**; there is no built-in egress policy that this repository relies on. | **UNKNOWN** beyond running a probe task on the same network. | Operator-defined. |
| **Podman** | A network created with `--internal`, or a pod with no network plus a proxy path. **DOCUMENTED**, not tested. | Same probe with `podman run`. | Rootless network backends (pasta, slirp4netns): **UNKNOWN**. |
| **Easypanel** | **UNKNOWN**: whether it honors `internal: true` networks has not been tested, and `easypanel.json` does not define the builder services. | **UNKNOWN**. Check from inside the builder. | The builder is not shipped for Easypanel. |

**Evidence for the VERIFIED cells.** A Node script doing TCP `connect` only (no data sent) on a local Docker daemon, classifying each target as reachable, blocked (connection refused, unreachable, or timeout after the name resolved) or unresolvable:

| Run | Public IP `1.1.1.1:443` | External name | Orbit name | Proxy (positive control) |
|-----|--------------------------|---------------|------------|---------------------------|
| Default `bridge` network | reachable | reachable | n/a | n/a |
| `--internal` network plus a proxy container | blocked (`ENETUNREACH`) | unresolvable | n/a | reachable |
| `--network none` | blocked (`ENETUNREACH`) | unresolvable | n/a | unresolvable |
| Compose file with the shipped topology (builder only on an `internal: true` network) | blocked (`ENETUNREACH`) | unresolvable | unresolvable | reachable |

This shows the reachability pattern on Docker and Compose. It says nothing about other platforms or about the shipped `docker-compose.yml` beyond the same topology. A probe takes three lines: from inside the builder's network, try a TCP connect to a public IP, to your database host and port, and to the Orbit service; all three must fail while the proxy answers.

## Environment variables

Orbit:

| Variable | Default | Where it is read |
|----------|---------|------------------|
| `BUILDER_URL` | empty (feature off) | `internal/dashboard/builder_runtime.go` |
| `BUILDER_SHARED_SECRET` | none, at least 16 bytes | `internal/dashboard/builder_runtime.go` |
| `BUILDER_WORKER_CONCURRENCY` | `2` | `internal/agent/worker.go` |
| `BUILDER_REQUIRE_NETWORK_ISOLATION` | `false` | `internal/dashboard/builder_runtime.go`. `true` makes the builder unavailable for new work unless its network self-test is `verified` (see [Network self-test](#network-self-test)). |

Builder daemon (`zeep-builder`):

| Variable | Default | Description |
|----------|---------|-------------|
| `BUILDER_SHARED_SECRET` | required, at least 16 bytes | Same value as on Orbit. The daemon exits at start-up if it is missing or short. |
| `BUILDER_ADDR` | `:8081` | Listen address. |
| `BUILDER_WORK_DIR` | `/work` | Directory holding one subdirectory per session. |
| `BUILDER_TEMPLATES_DIR` | `/opt/templates` | Directory holding the built-in templates (`default`). |
| `BUILDER_MAX_ACTIVE_SESSIONS` | `4` | Concurrent active sessions, 1 to 1024. |
| `BUILDER_NPM_REGISTRY` | unset | Registry URL handed to npm; set it to the registry proxy. Must be an `http` or `https` URL. The host and port are the proxy's **Service** name and port in your deployment, so the value differs: Compose uses `http://registry-proxy:4873`, Kustomize uses `http://zeep-orbit-registry-proxy:4873`, and Helm renders `http://<release>-registry-proxy:4873` for you. If the proxy runs as a service managed by Orbit itself, use that Service's name and port (often port `80`, which means no `:4873`). The Compose name does not exist in Kubernetes. |
| `BUILDER_NPM_CACHE` | `<BUILDER_WORK_DIR>/.npm-cache` | Shared npm cache, used by all sessions. |
| `BUILDER_HOME` | `/tmp` | `HOME` of build steps. Must be an absolute path. |
| `BUILDER_CANARY_PUBLIC_ADDR` | `1.1.1.1:443` | Public `host:port` the self-test expects to be unreachable. `off` or empty disables it. |
| `BUILDER_CANARY_ORBIT_ADDR` | none | Orbit `host:port` as seen from the builder, expected to be unreachable. The chart and the Kustomize base set it. |
| `BUILDER_CANARY_EXTRA_ADDRS` | none | Comma-separated extra `host:port` expected to be unreachable (at most 8). |
| `BUILDER_NETWORK_CHECK_INTERVAL` | `5m` | Period between self-tests; at least `30s`. After a `failed` result the builder re-checks sooner (15 s, doubling up to this period), because a pod that has just started can run its first check before the platform attaches the network policy to its new IP; a real misconfiguration keeps failing. |
| `BUILDER_OFFLINE_STEPS` | `off` | `off`, `auto` or `on`: run `typecheck`, `lint` and `build` without TCP connect or bind (Landlock). See [Offline code steps](#offline-steps). |

Registry proxy (`zeep-registry-proxy`):

| Variable | Default | Description |
|----------|---------|-------------|
| `REGISTRY_PROXY_ADDR` | `:4873` | Listen address. |
| `REGISTRY_PROXY_UPSTREAMS` | `https://registry.npmjs.org` | Comma-separated upstreams. A bare URL is the default upstream; `@scope=URL` is an upstream for that scope. If entries are given but none is bare, unscoped packages are rejected with `403`. |
| `REGISTRY_PROXY_TOKEN_<NAME>` | unset | Bearer token for one upstream, sent only to that upstream. `<NAME>` is `DEFAULT` for the bare upstream; for a scope it is the scope uppercased, with the leading `@` dropped and every non-alphanumeric character replaced by `_` (`@my-org` becomes `MY_ORG`). Refused for a plain-`http` upstream unless the host is loopback. The Compose file, the chart and the Component pass `REGISTRY_PROXY_TOKEN_DEFAULT` and `REGISTRY_PROXY_TOKEN_COMPANY` only. |

## Known limitations

- **No hot reload.** The preview serves the output of the last successful build and reloads when a build succeeds. There is no Vite HMR.
- **Deep links in the published app return 404 on Render.** The published frontend is a Render static site, and no SPA rewrite rule is configured, so opening a client-side route directly (not through the home page) returns `404`.
- **No cleanup of orphaned sessions.** Workspaces of sessions that are never deleted stay on the builder volume, and archived sessions keep their snapshots in Postgres. There is no retention job.
- **No per-user session cap.** A user can create sessions without a limit. Only the token budgets and the builder capacity bound usage.
- **The configuration routes are not gated by `BUILDER_URL`.** `GET`/`PUT /dashboard/api/builder/settings`, `/prompt` and `/prompt/versions`, `GET /dashboard/api/builder/templates` and `PATCH /dashboard/api/github/templates/{id}/builder` work before a builder is deployed, so a superadmin can prepare the configuration first. Session routes answer `503` until `BUILDER_URL` is set.
- **Deleting a session that has an active turn archives it.** `DELETE /dashboard/api/builder/sessions/{id}` archives the session and destroys its workspace without waiting for the running turn. Published frontend apps are not touched.
- **One turn at a time per session.** Sending a message while a turn is running is rejected.
- **One builder replica.** Multiple builder instances and per-session containers are not supported.
- **Provider support.** `openai`, `openai_compatible` and `anthropic` are supported. A native Gemini adapter is not implemented. Gemini's OpenAI-compatible endpoint is documented by Google as beta; whether it handles tool calls correctly with this builder has not been verified here.
- **Anthropic provider.** The model's thinking blocks are not sent back between steps. Prompt caching is requested for the model calls of a turn (a request-level breakpoint with the default 5-minute entry), so each step reads the previous step's prompt at the cached-input price; it is not requested for the history compaction summary, a one-off call. The cache belongs to the workspace of the API key, and a step that starts more than 5 minutes after the previous one pays a new cache write. A model whose minimum cacheable prompt is larger than the prompt does not cache (cached input and cache write stay at zero in the usage report).
- **The planning model is the same provider as the build model.** A planning model from another provider is not supported: it would need two keys and two budgets. It is one setting per installation, not per user or session.
- **Prompt cache at the plan-to-build switch.** The tools offered differ between plan mode and build mode, so a planning call's cache was never reusable by the build calls. In one local check on Anthropic (one milestone, one run with and one without the setting), the first build call read nothing from the cache in both runs and wrote the same amount to it (within 1%), so setting a planning model added no cost at the switch.
- **Cost covers the builder only.** The "Build with AI" backend chat is not recorded in the usage report.
- **GitHub sync needs an organization.** A GitHub App installed on a personal account cannot create the project repositories.
- **Publishing needs GitHub and Render.** Other publish targets are not supported.
- **No automatic backend changes and no publish check on open tables yet.** The settings `backend_approval_mode` and `publish_rls_gate` exist in `GET /dashboard/api/builder/settings`, but only their defaults are accepted (`ask` and `warn`): `PUT` answers `400` for `auto` and `block`. Every backend change waits for the user, and publishing does not list or refuse tables that anyone can read; review the access of each table before publishing.
- **Reverting does not revert the brief.** Restoring an earlier turn keeps every brief version and the milestone progress. `ORBIT_BRIEF.md` is restored with the code, and the next build turn writes the current brief again.
- **Question rounds per turn.** The limit of question rounds counts per turn. If a planning turn ends early (a budget or an error), the next message starts with a new allowance.
- **Planning and real providers.** A plan-first turn in a session that already built has calls to write tools in its history while those tools are not offered. Both adapters send that history unchanged; how each real provider endpoint handles it has been checked against test doubles only.

## Troubleshooting

`GET /dashboard/api/builder/status` returns `{"available": false, "provider_configured": ..., "reason": "..."}`. The dashboard shows a message based on the `reason`. The checks run in this order, and the first failing one is reported.

| `reason` | Meaning | What to check |
|----------|---------|---------------|
| `not_configured` | Orbit has no builder wired: `BUILDER_URL` is empty. | Set `BUILDER_URL` and `BUILDER_SHARED_SECRET` on every Orbit replica and restart. In Compose, start with `--profile builder`. In Helm, set `builder.enabled=true`. With Kustomize, check that the Component is included in the overlay. |
| `disabled` | The builder is wired, but **Enable AI Builder** is off in the settings. | A superadmin turns it on in **Integrations**, **AI Builder** tab. |
| `provider_not_configured` | The model provider chosen in the builder settings is unusable. | In the **AI** tab, check the provider row: it must be enabled and have a model and, for `openai`, an API key; for `openai_compatible` it needs a base URL; for `anthropic`, an API key. |
| `model_not_in_catalog` | The `openai` or `anthropic` provider row holds a model that is not in Orbit's model catalog, so its calls could not be priced. | In the **AI** tab, pick a model from the list and save. |
| `budget_not_configured` | A token cap is `0` (unset), so every turn would end with `budget_exceeded`. | In the **AI Builder** tab, set both the per-session and the per-user monthly token caps to a value greater than zero. Until then the builder is unavailable and **Create with AI** is disabled. |
| `builder_unreachable` | Orbit could not get a healthy answer from the builder. | Check that the builder container or pod is running, that `BUILDER_URL` resolves from Orbit, and that the network (Compose network, NetworkPolicy ingress from the Orbit pods on port 8081) lets Orbit through. A different `BUILDER_SHARED_SECRET` on the two sides makes every request fail with `401`, which also shows up as unreachable. The capacity endpoint `GET /v1/health` requires a signed token, so a plain `curl` to it answers `401`; use the builder's logs instead. For an orchestrator probe use `GET /healthz` on port 8081 instead: it is public and answers a fixed `ok` (no version, capacity or session data), and it only proves the process serves HTTP. |

Other symptoms:

- **A turn ends right away with `budget_exceeded`.** A budget was reached or was set to `0` while the turn was running. The chat names the budget that stopped the turn. Check the session and monthly token budgets (both must be greater than zero) and, if set, the cost budgets.
- **The cost reads "no price set".** For an OpenAI-compatible model, it has no row in the **Model prices** card: add one. For OpenAI or Anthropic, the model is not in the catalog: pick a catalog model in the **AI** tab. Calls already recorded keep no cost.
- **A turn stays `queued`.** The builder is at capacity (`BUILDER_MAX_ACTIVE_SESSIONS`), or Orbit replicas are running their maximum number of turns (`BUILDER_WORKER_CONCURRENCY`). It starts when a slot frees up.
- **A turn ends with a generic error.** Users see only a generic message by design; provider and builder error text is logged on the Orbit server, not returned. Look in Orbit's server logs.
- **The assistant says the npm registry is unreachable and stops.** Before each `install` step the builder probes `GET <BUILDER_NPM_REGISTRY>/healthz` (3 seconds, no credentials). A connection error, a DNS failure, a timeout or a `5xx` answer ends the step before npm starts, tells the assistant not to retry, and does not count toward `max_fix_iterations`. Any other HTTP status counts as reachable. The builder logs the real cause (`registry_unreachable`, with the DNS or connect error). Check that `BUILDER_NPM_REGISTRY` matches the registry proxy's Service name and port in your deployment, and that the proxy has a ready pod, then ask the assistant to try again. The probe is skipped when `BUILDER_NPM_REGISTRY` is empty.
- **`npm install` hangs for minutes and fails with `getaddrinfo ENOTFOUND registry-proxy` (or `Exit handler never called!`).** `BUILDER_NPM_REGISTRY` points to a host that does not resolve from the builder pod, usually the Compose name copied into Kubernetes. Check the real value with `kubectl exec deploy/<builder> -- env | grep -i registry` and compare it with `kubectl get svc | grep registry-proxy`. The value can come from a ConfigMap or Secret (`envFrom`) rather than the Deployment, so fix it where it is defined and restart the builder. Each retry of the assistant spends model tokens, so fix the registry before asking it to try again.
- **`npm install` fails with `E404` for a private package.** See the scoped-registry limitation under [Isolation model](#isolation-model), and check `REGISTRY_PROXY_UPSTREAMS` and the matching `REGISTRY_PROXY_TOKEN_<NAME>`.
- **Preview shows `401`.** The preview token expired (10 minutes) or belongs to another user or session. Reload the session page.
- **The preview says it is rebuilding.** The builder lost its workspace (a restart without a persistent `/work`). Wait for the rebuild to finish, or use **Rebuild preview** if it failed. If it keeps failing, ask the assistant to fix the build.
