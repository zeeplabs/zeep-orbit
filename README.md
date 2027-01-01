<div align="center">
  <img src="docs/public/img/orbit-logo.png" alt="Zeep Orbit" width="200" />
  <p><strong>Vibe coding done right: AI-built apps on a real backend.</strong></p>

  <p>
    <a href="https://github.com/zeeplabs/zeep-orbit/actions"><img src="https://github.com/zeeplabs/zeep-orbit/actions/workflows/docker-publish.yml/badge.svg" alt="CI" /></a>
    <a href="https://github.com/zeeplabs/zeep-orbit/blob/main/LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License" /></a>
    <a href="https://go.dev/doc/devel/release"><img src="https://img.shields.io/badge/go-1.26+-00ADD8?logo=go" alt="Go" /></a>
    <a href="https://github.com/zeeplabs/zeep-orbit/releases"><img src="https://img.shields.io/github/v/release/zeeplabs/zeep-orbit" alt="Release" /></a>
  </p>

  <p>
    <a href="README.md">🇺🇸 English</a> ·
    <a href="i18n/README.pt-BR.md">🇧🇷 Português (Brasil)</a> ·
    <a href="i18n/README.pt-PT.md">🇵🇹 Português (Portugal)</a> ·
    <a href="i18n/README.es.md">🇪🇸 Español</a>
  </p>
</div>

---

**Zeep Orbit** is an open-source, self-hosted platform for building apps with AI the right way. Define your database schema and get a real backend for each app — isolated PostgreSQL schema, REST API, authentication, row-level security and webhooks. Then describe the frontend in a chat and let AI build it, already wired to that backend, and publish it with a custom domain — or connect a frontend you already have. All from one dashboard. No external services, no lock-in. Your infrastructure, your data.

<p align="center">
  <img src="docs/public/img/diagram.svg" alt="Architecture Diagram" width="800" />
</p>

```bash
# Backend apps — define tables, get instant REST APIs
docker compose up -d
curl -H "Authorization: Bearer $TOKEN" localhost:8080/myapp/tasks
# → {"data":[],"count":0}

# Frontend apps — pick a template, get a live site with a custom domain
# Connect GitHub, choose Vite + React, deploy to Render in one click
```

---

## 📑 Index

- [Features](#-features)
- [Quick start](#-quick-start)
  - [Docker Compose](#docker-compose)
  - [Kubernetes (Helm)](#kubernetes-helm)
  - [Binary](#binary)
  - [AI Frontend Builder, step by step](#ai-frontend-builder-step-by-step)
- [Dashboard](#%EF%B8%8F-dashboard)
- [Backend Apps](#-backend-apps)
- [Frontend Apps](#-frontend-apps)
- [Authentication](#-authentication)
- [REST API](#-rest-api)
- [SDK Clients](#-sdk-clients)
- [CLI](#-cli)
- [MCP Server](#-mcp-server)
- [Observability](#-observability)
- [Deployment](#-deployment)
  - [Docker](#docker)
  - [Kubernetes (Helm)](#kubernetes-helm-1)
- [Configuration](#-configuration)
- [Changelog](#-changelog)
- [Roadmap](#%EF%B8%8F-roadmap)
- [Development](#%EF%B8%8F-development)
- [Contributing](#-contributing)
- [License](#-license)

---

## ✨ Features

### Backend Apps

| Feature                | Description                                              |
| ---------------------- | -------------------------------------------------------- |
| **Schema → REST**      | Define tables in the dashboard → instant CRUD API        |
| **Relationships & Indexes** | Foreign keys (`references` + `on_delete`) and indexes (including partial unique indexes with a condition) in the schema builder, validated and ordered automatically |
| **Auth by Email**      | Built-in email/password register & login per app         |
| **Google OAuth**       | Sign in with Google — both dashboard and per-app         |
| **Row-Level Security** | Auto-filter data by owner (`rls: owner`/`rls: enabled`), with an optional "require RLS by default" for new tables; `rls: policy` opts a table out of the automatic owner filter entirely, delegating visibility and write permission 100% to native Postgres table policies — including policies that grant a role access to other users' rows |
| **End-User Row Policies** | Per-table/action row policies combining an end-user's business `role` with a condition on the row's own data, enforced by native Postgres RLS (`CREATE POLICY`) — not a Go-layer filter |
| **Configurable End-User Roles** | Define your own end-user business role list per app, used by row policies and shown in app-user management, and pick which role new end users get on first sign-in |
| **App Tokens**         | JWT management for apps without email auth (create, revoke, refresh) |
| **Per-App Health**     | `GET /{app}/health` for monitoring and readiness probes  |
| **Soft Delete**        | Configurable soft delete toggle (dashboard settings)     |
| **Retention & Purge**  | Background job hard-deletes soft-deleted rows past the retention window (off by default, audit-logged) |
| **Per-Table Row Retention** | Per table, delete rows whose timestamp column (e.g. `created_at`) is older than N days, with an optional literal condition — server-side job, batched and replica-safe, with a run log that never stores row data (dashboard + MCP) |
| **Realtime Channels**  | Off by default. WebSocket pub/sub with presence and directed messages, authorized by per-app channel rules; revoking access closes the connection. More than one replica needs Redis |
| **Query Timeout**      | Global `statement_timeout` on app data-plane queries (default 30s, `0` disables) |
| **Rate Limiting**      | Per-app, per-IP sliding window (configurable RPM)        |
| **File Storage**       | Per-app S3-compatible storage (DO Spaces, AWS, MinIO)    |

### Frontend Apps

| Feature                  | Description                                              |
| ------------------------ | -------------------------------------------------------- |
| **GitHub Integration**   | Connect a GitHub App, manage templates and deploy keys   |
| **Template System**      | Pre-configured templates (Vite + React + TypeScript)     |
| **One-Click Deploy**     | Create repo from template, deploy to Render automatically |
| **Custom Domains**       | Configure custom domain + DNS CNAME for each frontend    |
| **Sync Credentials**     | Per-app deploy keys for local↔repo sync                  |
| **Recent Deploys**       | Live list of the latest Render deploys across your frontend apps |
| **AI Frontend Builder**  | Describe a frontend in a chat, approve the plan it proposes, preview it live against your backend app, then publish it (opt-in, needs the builder service) |
| **AI Builder GitHub sync** | Optional: one private GitHub repository per project, one commit per turn on `orbit/work`, `main` created with the first commit and updated on Publish (off by default, needs a GitHub App on an organization) |
| **Chat home & My projects** | Chat-style home to start a frontend from one message, a projects page with status and current milestone, and a switch to the advanced interface (needs the builder) |

### Platform

| Feature                 | Description                                              |
| ----------------------- | -------------------------------------------------------- |
| **Web Dashboard**       | Premium dark UI to manage everything, fully responsive (mobile bottom bar, tablet icon rail, desktop sidebar, ultra-wide content cap) |
| **Build with AI**       | Describe an app in plain language in a chat drawer, review the proposed plan (tables, auth), confirm to create it; once created, use "Edit with AI" on the app to add tables/columns/indexes/relationships or toggle RLS/auth one change at a time — backed by a superadmin-configured OpenAI key (Gemini/Claude coming soon) |
| **Data Browser**        | GUI to browse, filter, edit, delete rows and export CSV (configurable row cap) |
| **User Management**     | Manage dashboard users and app users                     |
| **Role-based access**   | 4 platform roles (superadmin/admin/auditor/member) with a permission matrix for UI and backend |
| **Per-app roles**       | 3 per-app roles (admin/editor/viewer) with membership management UI; ≥1 admin invariant enforced via transaction |
| **Audit Logs**          | Action history with filters (who did what, when, IP)     |
| **CORS**                | Cross-origin support for SPAs and mobile apps            |
| **OpenAPI Docs**        | Auto-generated Swagger UI per app                        |
| **White-label**         | Custom branding, themes, company name                    |
| **Prometheus Metrics**  | `zeep_http_requests_total`, latency histograms           |
| **Multi-app**           | One service, N apps, isolated schemas & JWT secrets      |
| **CLI**                 | `zeep serve`, `zeep status`                              |
| **Kubernetes**          | Production-grade Helm chart (HPA, PDB, ingress, IRSA)    |
| **SDK Clients**         | TypeScript, Go, Python, Rust, Java, PHP                  |
| **i18n**                | Dashboard in pt-BR / English, language switcher          |
| **Changelog**           | In-app release history, shipped with the binary          |
| **Update Notifications**| Sidebar alert when a new release is available on GitHub  |
| **MCP Server**          | Model Context Protocol server — create and inspect apps, tables, row policies, members, tokens, and webhooks from Claude Code, Codex, Cursor, OpenCode (PAT) or Claude Desktop (OAuth 2.1) |

---

## 🚀 Quick start

### Docker Compose

```yaml
services:
  zeep:
    image: ghcr.io/zeeplabs/zeep-orbit:latest
    ports:
      - "8080:8080"
    environment:
      DATABASE_URL: postgres://zeep:zeep@db:5432/zeep?sslmode=disable
      DASHBOARD_BOOTSTRAP_SECRET: change-me
    depends_on:
      db:
        condition: service_healthy

  db:
    image: postgres:16-alpine
    environment:
      POSTGRES_USER: zeep
      POSTGRES_PASSWORD: zeep
      POSTGRES_DB: zeep
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U zeep"]
      interval: 5s
      timeout: 5s
      retries: 5
    volumes:
      - pgdata:/var/lib/postgresql/data

volumes:
  pgdata:
```

```bash
docker compose up -d
```

Then visit **http://localhost:8080/dashboard** to complete the first-time setup.

> **Note:** If PostgreSQL is running on the host machine (not in another container), use `host.docker.internal` instead of `localhost` in `DATABASE_URL`.

> **AI Frontend Builder (optional):** off by default. To enable it, use the repository's `docker-compose.yml` (it builds the builder images), set `DASHBOARD_BOOTSTRAP_SECRET`, `BUILDER_URL=http://builder:8081` and `BUILDER_SHARED_SECRET` (at least 16 bytes) in `.env`, and start with `docker compose --profile builder up -d`. See [AI Frontend Builder](docs/en/ai-frontend-builder.md).

### Binary

```bash
go install github.com/zeeplabs/zeep-orbit/cmd/zeep@latest
zeep serve
```

### Kubernetes (Helm)

```bash
helm repo add zeeplabs https://zeeplabs.github.io/zeep-orbit/helm
helm install zeep-orbit zeeplabs/zeep-orbit \
  --values values.yaml
```

→ See the [Kubernetes (Helm)](#kubernetes-helm-1) section under **Deployment** for a full guide.

### AI Frontend Builder, step by step

Off by default. Three pieces work together: **Orbit**, the **builder** (runs the generated code, isolated, no internet) and the **registry proxy** (the builder's only way out, for npm). Orbit and the builder share one secret, `BUILDER_SHARED_SECRET`. Full reference: [AI Frontend Builder](docs/en/ai-frontend-builder.md).

**1. Generate the shared secret** (at least 16 bytes; keep it in your secret store, never in git):

```bash
openssl rand -hex 32
```

**2. Deploy the three pieces.** Pick one:

<details>
<summary><b>Docker Compose</b> (local or a single host)</summary>

```bash
git clone https://github.com/zeeplabs/zeep-orbit && cd zeep-orbit
cat >> .env <<'ENV'
DASHBOARD_BOOTSTRAP_SECRET=<a long random value>
BUILDER_URL=http://builder:8081
BUILDER_SHARED_SECRET=<the value from step 1>
ENV
docker compose --profile builder up -d --build
```

The repository's `docker-compose.yml` reads `DASHBOARD_BOOTSTRAP_SECRET` from `.env` and refuses to start without it. The `builder` profile adds `builder`, `registry-proxy` and `builder-edge`. In this topology `BUILDER_NPM_REGISTRY` is already `http://registry-proxy:4873`; do not change it.

</details>

<details>
<summary><b>Helm</b></summary>

```yaml
# values.yaml
builder:
  enabled: true
  existingSecret: "orbit-builder"   # a Secret with the key BUILDER_SHARED_SECRET
```

```bash
kubectl create secret generic orbit-builder \
  --from-literal=BUILDER_SHARED_SECRET="$(openssl rand -hex 32)"
helm repo add zeeplabs https://zeeplabs.github.io/zeep-orbit/helm
helm install zeep-orbit zeeplabs/zeep-orbit --values values.yaml
```

The chart renders the builder, the registry proxy, a PVC and NetworkPolicies, and sets `BUILDER_URL`, `BUILDER_SHARED_SECRET` and `BUILDER_NPM_REGISTRY` for you. It fails to render if neither `builder.existingSecret` nor `builder.sharedSecret` is set.

</details>

<details>
<summary><b>Kustomize</b> (<code>k8s/builder</code>)</summary>

```bash
kubectl create secret generic zeep-orbit-builder-secret \
  --from-literal=BUILDER_SHARED_SECRET="$(openssl rand -hex 32)"
```

```yaml
# my-overlay/kustomization.yaml (outside k8s/)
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

The manifests use the `:latest` tags of the builder and registry-proxy images; pin them in your overlay. `BUILDER_NPM_REGISTRY` is `http://zeep-orbit-registry-proxy:4873`.

</details>

If you run the builder and the registry proxy some other way (for example as services managed by Orbit itself), see the **`BUILDER_NPM_REGISTRY`** note in step 4.

**3. Configure it in the dashboard** (superadmin, **Integrations**):

1. **AI** tab: pick the model provider (`openai`, `openai_compatible` or `anthropic`), the model and the API key.
2. **AI Builder** tab: turn **Enabled** on and set **both** token budgets (per session and per user per month) to a value greater than zero. With either at `0` the builder stays unavailable (`budget_not_configured`).

**4. Check that it works.** The chat home of the dashboard offers to build a project when the builder is available. If it says unavailable, the reason is in [Troubleshooting](docs/en/ai-frontend-builder.md#troubleshooting). Two checks that save time:

- Same `BUILDER_SHARED_SECRET` on Orbit and on the builder (a mismatch makes every request fail with `401`).
- **`BUILDER_NPM_REGISTRY` must be the registry proxy's real Service name and port in your deployment.** The Compose name `registry-proxy` does not exist in Kubernetes. If the proxy runs as a service managed by Orbit, use that Service's name and port (it may be `80`, with no `:4873`). A wrong value makes `npm install` fail with `getaddrinfo ENOTFOUND registry-proxy`; since the builder probes the registry before an install, the assistant then stops instead of retrying.

**5. Optional: GitHub sync.** Off by default (`github_sync`). When on, each project gets a private repository in your GitHub organization, one commit per turn on `orbit/work`, and `main` only moves on Publish. See [GitHub sync](docs/en/ai-frontend-builder.md#github-sync).

---

## 🖥️ Dashboard

The web dashboard is embedded in the binary and accessible at `/dashboard`:

- **Apps** — create backend apps (database + API) or frontend apps (GitHub repo + deploy)
- **Data Browser** — browse, filter, sort, edit inline, delete, and export CSV
- **Users** — manage dashboard users (superadmin/admin/auditor/member roles)
- **App Users** — view users registered in each app, deactivate accounts, reset sessions
- **Members** — per-app membership management (admin/editor/viewer roles); the "Members" tab in each app's details page lets admins add, change role, and remove members; the ≥1 admin invariant prevents removing the last admin
- **Integrations** — GitHub App config, deploy templates, Render deploy provider
- **Logs** — real-time request log with metrics breakdown
- **Audit** — action history with user, action type, resource, IP, and pagination
- **SDKs** — installation snippets for all 6 official SDKs
- **Settings** — white-label branding (themes, company name), Google OAuth configuration
- **Changelog** — release history shipped with the binary, updated on every release
- **i18n** — dashboard available in pt-BR and English, language switcher in sidebar

---

## 🗄️ Backend Apps

Backend apps give you a PostgreSQL schema + instant REST API from a table definition.

### Auth

Each app supports configurable login providers:

| Provider | Endpoint                       | Description                    |
| -------- | ------------------------------ | ------------------------------ |
| Email    | `POST /{app}/auth/register`    | Register with email + password |
| Email    | `POST /{app}/auth/login`       | Login with email + password    |
| Google   | `GET /{app}/auth/google/login` | Sign in with Google            |
| All      | `GET /{app}/auth/providers`    | List enabled providers         |
| All      | `GET /{app}/auth/sessions`     | List your sessions             |
| All      | `DELETE /{app}/auth/sessions/{id}` | Revoke one session             |

After authentication, you receive a JWT token signed with the app's secret.

### REST API

| Method    | Path                  | Description                        |
| --------- | --------------------- | ---------------------------------- |
| GET       | `/{app}/{table}`      | List (paginated, filtered, sorted) |
| POST      | `/{app}/{table}`      | Create                             |
| GET       | `/{app}/{table}/{id}` | Get by ID                          |
| PUT/PATCH | `/{app}/{table}/{id}` | Update (partial)                   |
| DELETE    | `/{app}/{table}/{id}` | Delete (soft-delete if enabled)    |
| GET       | `/{app}/health`       | Per-app health check (no auth)     |
| GET       | `/health`             | Global health check                |
| GET       | `/metrics`            | Prometheus metrics                 |
| GET       | `/docs/{app}`         | Swagger UI                         |
| GET       | `/{app}/auth/*`       | Auth endpoints                     |
| POST      | `/{app}/files`        | Upload file (multipart)            |
| GET       | `/{app}/files`        | List files                         |
| GET       | `/{app}/files/{id}`   | Get file metadata                  |
| GET       | `/{app}/files/{id}/download` | Download file (302 → signed URL) |
| GET       | `/{app}/files/{id}/url` | Get signed URL with TTL          |
| DELETE    | `/{app}/files/{id}`   | Delete file                        |

Query params for list: `?limit=`, `?offset=`, `?field=eq.value`, `?order=field.asc`, `?deleted=true` (soft-deleted records when enabled).

Body fields for create: `on_conflict` (`"ignore"` | `"update"`, omitted = error on conflict) and `conflict_columns` (array of column names, required for `"update"`) support idempotent inserts against a unique constraint — e.g. retried webhook deliveries. `"ignore"` no-ops on a conflict (200 with the existing row if `conflict_columns` was given, 204 otherwise); `"update"` upserts via `ON CONFLICT DO UPDATE` (201 if actually inserted, 200 if updated).

### Column types

`text`, `integer`, `bigint`, `numeric`, `boolean`, `uuid`, `timestamptz`, `jsonb`, `enum`

Options: `required` (NOT NULL), `unique`, `default` (SQL expression).

Auto-generated columns: `id` (UUID), `created_at`, `updated_at`, `deleted_at` (nullable, used when soft delete is enabled).

### Relationships & indexes

A table can declare foreign keys (`references`: target table/column + `on_delete`) and indexes. An index can take an optional `where` condition, in the same structured clause format as row policies (column, operator, literal value, `AND`/`OR`), which makes it a partial index: a unique index with `where status = 'open'` allows at most one open row per key and any number of closed ones. JWT claims are not accepted there. The schema is validated before any DDL runs (unknown table/column, invalid `on_delete`, duplicate index names, circular FK dependencies), and tables are created in dependency order. Index provisioning is idempotent — nothing is dropped implicitly — and dropping a table still referenced by another table's foreign key is refused with a clear error.

### App Tokens

For apps without email/password auth, you can create API tokens with configurable expiration (7d, 30d, 365d, or never). Tokens use JWT with unique `jti` — revocable individually, with a refresh endpoint that extends the expiration. Token revocation is checked per-request via an in-memory cache with immediate invalidation on revoke.

---

## 🖥️ Frontend Apps

Frontend apps let you deploy websites and web apps with zero configuration:

1. **Connect GitHub** — install the Zeep Orbit GitHub App on your organization
2. **Add a template** — configure a starter repo (e.g. Vite + React + TypeScript)
3. **Create a frontend app** — pick the template, set a subdomain
4. **Sync** — receive a deploy key to clone the repo locally and push changes
5. **Deploy** — automatic deploy to Render with custom domain configured

### Deploy Provider

- **Render** — configure API key, project ID, environment ID, and base domain. Each frontend app deploys as a Render static site with automatic custom domain setup. Render assigns services to an *Environment*, not a Project: the environment is auto-resolved when the project has exactly one, and must be set explicitly otherwise. The dashboard also shows the most recent deploys across your frontend apps.

### GitHub Integration

Zeep Orbit connects to GitHub via a **GitHub App** — never OAuth or a personal access token, so no one's personal credentials are stored. Each self-hosted instance creates and connects its own App to its own GitHub organization (this is a self-hosted product: one instance, one company, one App — there's no shared/central App to install).

**1. Create the GitHub App** — `https://github.com/organizations/<your-org>/settings/apps/new` (or your personal account's Developer settings if you're not using an org):

| Field | Value |
|---|---|
| GitHub App name | Any unique name (must be unique across all of GitHub), e.g. `acme-zeep-orbit` |
| Homepage URL | Your instance's URL, or this repo |
| Callback URL | Leave empty — not used, this flow never does user OAuth login |
| Setup URL | `https://<your-instance>/dashboard/api/github/install/callback` |
| Webhook → Active | Unchecked — no webhook events are consumed today |
| Repository permissions → Administration | Read and write |
| Where can this GitHub App be installed | Only on this account |

Generate a **private key** on the App's settings page (downloads a `.pem` file) and note the **App ID**, **App slug**, **Client ID**, and **Client Secret**.

**2. Configure in the dashboard** — go to **Integrations → Configuration** and paste the App ID, App slug, Client ID, Client Secret, and the full contents of the private key `.pem` file.

**3. Install** — click **Install**, which runs GitHub's native installation flow. Always choose **"Only select repositories"** and pick the repos this instance should manage — the API creates new repos and manages deploy keys only within that scope, never "All repositories".

**4. Add a template repository** — under the **Templates** tab, register a repo that's marked as a **Template repository** on GitHub (`Settings → Template repository` on the repo itself). This is what gets cloned every time someone creates a new frontend app.

Once connected, deploy keys are managed automatically per frontend app, and repos are archived (not deleted) when a frontend app is removed.

### AI Frontend Builder

The AI Frontend Builder lets a user describe a frontend in a chat and watch it run in a live preview that is already wired to one of their backend apps. When it looks right, the user publishes it through the same GitHub + Render pipeline as any other frontend app, or downloads the source as a ZIP.

- **Off by default.** It runs only when `BUILDER_URL` is set on Orbit and a superadmin enables it under **Integrations → AI Builder**. With `BUILDER_URL` empty, no worker starts and the builder routes answer `503`.
- **Plan before building.** By default a new session starts with a few questions and a build plan for the user to approve. The approved plan is kept as the session's brief, and the app is built one milestone at a time, with an estimated token and cost range from past builds. A superadmin can make planning optional or turn it off.
- **Your own LLM.** A superadmin configures an `openai`, `anthropic` or `openai_compatible` provider (the latter takes a base URL, for example Ollama, vLLM, Azure OpenAI or a gateway) and sets token budgets, plus optional cost budgets in USD. OpenAI and Anthropic models and their list prices come from a catalog that ships with Orbit; prices of other servers are entered by the superadmin. Tokens and cost are shown per step, per session and in a usage report. The key stays in Orbit; the builder never receives it.
- **Isolated execution.** The agent loop runs in Orbit. A separate builder service runs the generated code and `npm install`, with no route to Postgres or the internet; an npm registry proxy is its only way out. The Docker socket is never mounted. How strong the isolation is depends on the platform: Kubernetes `NetworkPolicy` needs a CNI that enforces it, and Easypanel/Swarm isolation has not been verified.
- **Backend changes need approval.** The agent reads the linked backend app's schema, and any table, column or policy change is a proposal the user must confirm.
- **No backend needed.** A project can also be a static site or landing page: choose **No backend (a site)** on the chat home. It starts from a site template with no backend app, no login and no stored data; a project can gain a backend later with **Add a backend** in the builder header (a new app or one of yours), though apps that save data are best started with a backend.
- **Enable it** with `docker compose --profile builder up -d`, Helm `builder.enabled=true`, or the `k8s/builder` Kustomize Component.

See [AI Frontend Builder](docs/en/ai-frontend-builder.md) for the architecture, isolation model, sizing numbers, known limitations and troubleshooting.

---

## 📦 SDK Clients

Official clients for all major languages. Same API across all:

```typescript
// TypeScript
import { OrbitClient } from '@zeeptech/orbit-client'
const orbit = new OrbitClient({ baseURL, app: 'myapp', jwt })
const rows = await orbit.table('invoices').findMany({ limit: 10 })
```

```go
// Go
import "github.com/zeeplabs/orbit-go"
client := orbit.New(orbit.ClientConfig{BaseURL, "myapp", jwt})
rows, err := client.Table("invoices").FindMany(ctx, &orbit.FindManyParams{Limit: 10})
```

```python
# Python
from zeeplabs_orbit_client import OrbitClient, ClientConfig
orbit = OrbitClient(ClientConfig(baseURL, "myapp", jwt))
rows = orbit.table("invoices").find_many(limit=10)
```

```rust
// Rust
use orbit_client::OrbitClient;
let orbit = OrbitClient::new(cfg);
let rows = orbit.table("invoices").find_many(Some(10), None, None, None).await?;
```

```java
// Java
OrbitClient orbit = new OrbitClient(new ClientConfig(baseURL, "myapp", jwt));
ListResponse resp = orbit.table("invoices").findMany(10, 0, null, null);
```

```php
// PHP
$orbit = new Zeeplabs\Orbit\OrbitClient($baseURL, 'myapp', $jwt);
$rows = $orbit->table('invoices')->findMany(limit: 10);
```

| Language | Package | Path |
|---|---|---|
| TypeScript | `@zeeptech/orbit-client` | `clients/typescript/` |
| Go | `github.com/zeeplabs/orbit-go` | `clients/go/` |
| Python | `zeeplabs-orbit-client` | `clients/python/` |
| Rust | `orbit-client` | `clients/rust/` |
| Java | `com.zeeplabs:orbit-client` | `clients/java/` |
| PHP | `zeeplabs/orbit-client` | `clients/php/` |

---

## 🔧 CLI

```
Commands:
  serve    Provision the internal schema, start the HTTP server + Dashboard
  status   Check if the server is running
```

```bash
zeep serve --port 8080
```

Apps and tables are created and managed entirely through the Dashboard (or, going forward, the MCP server) — there's no YAML file to author or `apply` step.

---

## 🔌 MCP Server

Zeep Orbit ships a [Model Context Protocol](https://modelcontextprotocol.io) server so AI coding assistants can create and inspect apps, tables, row policies, members, tokens, and webhooks directly — no dashboard clicks needed.

- **Endpoint:** `https://<host>/dashboard/mcp` — Streamable HTTP, stateless (safe behind a non-sticky load balancer / multiple replicas)
- **Auth:** two methods, both resolved against the same Personal Access Token store:
  - **Personal Access Token (PAT)** — generate one in **Dashboard → MCP**, then send it as a bearer token. This is what Claude Code, Codex, Cursor, and OpenCode use.
  - **OAuth 2.1 + PKCE** — dynamic client registration, authorization code flow, refresh token rotation, discovery at `/.well-known/oauth-authorization-server`. This is what Claude Desktop uses for its interactive connect flow.
- **Tools exposed:** 28 tools covering app/table/column management, foreign keys, enum columns, row policies (templates and advanced clauses), RLS mode, row retention, webhooks, members, tokens, and read-only inspection — e.g. `orbit_create_app`, `orbit_create_table`, `orbit_add_table_column`, `orbit_create_policy_from_template`, `orbit_set_table_rls_mode`, `orbit_create_webhook`. Same validation, provisioning, and audit path as the REST API and dashboard, no shortcuts — full list and schemas via MCP tool discovery (`tools/list`).

### Client configuration

Generate a PAT first (**Dashboard → MCP**), export it as an environment variable, then configure your client:

**Claude Code** — `.mcp.json`:
```json
{
  "mcpServers": {
    "zeep-orbit": {
      "type": "http",
      "url": "https://<host>/dashboard/mcp",
      "headers": {
        "Authorization": "Bearer ${ZEEP_ORBIT_PAT}"
      }
    }
  }
}
```

**Codex** — `~/.codex/config.toml`:
```toml
[mcp_servers.zeep-orbit]
url = "https://<host>/dashboard/mcp"
bearer_token_env_var = "ZEEP_ORBIT_PAT"
```

**Cursor** — `.cursor/mcp.json`:
```json
{
  "mcpServers": {
    "zeep-orbit": {
      "url": "https://<host>/dashboard/mcp",
      "headers": {
        "Authorization": "Bearer ${ZEEP_ORBIT_PAT}"
      }
    }
  }
}
```

**OpenCode** — `opencode.json`:
```json
{
  "mcp": {
    "zeep-orbit": {
      "type": "remote",
      "url": "https://<host>/dashboard/mcp",
      "headers": {
        "Authorization": "Bearer ${ZEEP_ORBIT_PAT}"
      },
      "enabled": true
    }
  }
}
```

> Treat the PAT like a password — never commit it. If your client doesn't support `${VAR}` environment interpolation in its config file, keep that file out of version control.

---

## 📊 Observability

- **Prometheus metrics** at `/metrics`: request count, latency, active apps
- **Structured JSON logging** via `zap` (set `LOG_LEVEL=debug`)
- **Dashboard logs** with real-time ring buffer, metrics, and app-level filtering

---

## 🐳 Deployment

### Docker

```bash
docker pull ghcr.io/zeeplabs/zeep-orbit:latest
docker run -e DATABASE_URL=... -p 8080:8080 ghcr.io/zeeplabs/zeep-orbit
```

### Kubernetes (Helm)

The Helm chart includes: HPA, PDB, Ingress, ServiceMonitor, IRSA-ready ServiceAccount, topology spread, and configurable resource limits.

> **Important:** The `zeep serve` command loads everything from the database. Apps are created and managed through the Dashboard at `/dashboard`. All you need is the database.

#### Minimum setup

```yaml
# values.yaml
secrets:
  databaseUrl: "postgres://user:pass@host:5432/zeep?sslmode=require"
  dashboardBootstrapSecret: "my-admin-secret"
```

1. Install with Helm → `helm install zeep-orbit zeeplabs/zeep-orbit --values values.yaml`
2. Access `https://your-domain/dashboard`
3. Use the `dashboardBootstrapSecret` in the bootstrap form
4. Create admin users and apps through the interface

Apps created in the Dashboard persist in the database and are loaded on every restart.

#### Full example (dashboard + Google OAuth + storage)

```yaml
# values.yaml
secrets:
  databaseUrl: "postgres://user:pass@host:5432/zeep?sslmode=require"
  dashboardBootstrapSecret: "my-admin-secret"

  google:
    clientId: "123.apps.googleusercontent.com"
    clientSecret: "GOCSPX-xxxx"
    redirectUrl: "https://orbit.yoursite.com/dashboard/api/auth/google/callback"
    allowedDomains: "yoursite.com"

  storage:
    endpoint: "https://s3.amazonaws.com"
    bucket: "my-bucket"
    region: "us-east-1"
    accessKeyId: "AKIA..."
    secretAccessKey: "wJalrX..."

brand:
  theme: "azure"
  companyName: "My Company"
```

```bash
helm repo add zeeplabs https://zeeplabs.github.io/zeep-orbit/helm
helm install zeep-orbit zeeplabs/zeep-orbit --values values.yaml
```

#### AI Frontend Builder (optional)

Off by default (`builder.enabled: false`): the chart renders no builder object. To enable it, set `builder.enabled: true` and provide `builder.existingSecret` (a Secret with the key `BUILDER_SHARED_SECRET`, at least 16 bytes) or `builder.sharedSecret`. The chart then adds the builder and registry-proxy Deployments, a PVC and NetworkPolicies, and sets `BUILDER_URL` on the Orbit pods. NetworkPolicies only take effect on a CNI that enforces them. Without Helm, use the `k8s/builder` Kustomize Component. See [AI Frontend Builder](docs/en/ai-frontend-builder.md).

#### Upgrading

```bash
helm repo update zeeplabs
helm upgrade zeep-orbit zeeplabs/zeep-orbit -n <namespace> --reuse-values --atomic
```

`--reuse-values` keeps the release's existing values (secrets, config) so you don't need
a local `values.yaml` on hand — pass `--values values.yaml` instead if you're changing config.
`-n <namespace>` must match the namespace the release was installed into (check with
`helm list -A`). The `--atomic` flag rolls back automatically if the upgrade fails.

The default `image.tag` is `latest`, so a `helm upgrade` alone won't recreate pods if the
tag string itself didn't change — Kubernetes only rolls a deployment when its pod spec
changes. Force the new image to be pulled with:

```bash
kubectl rollout restart deploy/zeep-orbit -n <namespace>
kubectl rollout status deploy/zeep-orbit -n <namespace>
```

For production, pin `image.tag` or `image.digest` in your `values.yaml` instead of relying
on `latest` — that way `helm upgrade` alone triggers the rollout as expected.

---

## 📋 Configuration

### Environment variables

| Variable                     | Required | Description                                         |
| ---------------------------- | -------- | --------------------------------------------------- |
| `DATABASE_URL`               | Yes      | PostgreSQL connection string                        |
| `DASHBOARD_BOOTSTRAP_SECRET` | Yes      | First-time admin setup secret. Also the fallback key that encrypts credentials at rest when the specific keys below are unset |
| `GOOGLE_CLIENT_ID`           | No       | Google OAuth Client ID (for dashboard login)        |
| `GOOGLE_CLIENT_SECRET`       | No       | Google OAuth Client Secret                          |
| `GOOGLE_REDIRECT_URL`        | No       | Google OAuth redirect URL                           |
| `GOOGLE_ALLOWED_DOMAINS`     | No       | Comma-separated allowed email domains               |
| `GOOGLE_OAUTH_ENCRYPTION_KEY` | No      | Encrypts Google OAuth client secrets, GitHub App credentials, deploy provider API keys and frontend-app sync keys at rest (defaults to `DASHBOARD_BOOTSTRAP_SECRET`; if neither is set, saving them fails) |
| `WEBHOOK_TOKEN_ENCRYPTION_KEY` | No     | Encrypts inbound webhook tokens at rest (defaults to `DASHBOARD_BOOTSTRAP_SECRET`; kept separate so rotating one doesn't invalidate the other) |
| `AI_PROVIDER_ENCRYPTION_KEY` | No       | Encrypts the "Build with AI" AI provider API key at rest (defaults to `DASHBOARD_BOOTSTRAP_SECRET`; kept separate for independent rotation) |
| `BRAND_THEME`                | No       | Default theme (azure, emerald, ruby, amber, orange) |
| `BRAND_COMPANY_NAME`         | No       | Company name for white-label                        |
| `LOG_LEVEL`                  | No       | Set `debug` for development output                  |
| `REALTIME_ENABLED` | No | Turns Realtime channels on for the installation (default: `false`); more than one replica needs `REALTIME_REDIS_URL`; each app also has to turn it on |
| `REALTIME_TRUSTED_PROXY_HOPS` | No | Number of trusted reverse proxies appending to `X-Forwarded-For`, used to identify Realtime clients (default: `0`) |
| `REALTIME_MAX_MESSAGE_BYTES` | No | Largest Realtime message payload, 1 to 1048576 (default: `65536`) |
| `REALTIME_MAX_CONNECTIONS_PER_APP` | No | Most Realtime connections of one app (on each instance; across all of them with Redis), 1 to 100000 (default: `1000`) |
| `REALTIME_REDIS_URL` | No | `redis://` or `rediss://`. Shares Realtime messages and presence between replicas; set it on all of them. Without it only one replica may serve. A database cloned from another installation must not share its Redis. Presence state is stored there, so keep it free of sensitive data, and the per-app quotas count across replicas |
| `DASHBOARD_LOG_BUFFER_SIZE`  | No       | Ring buffer size for log viewer (default: 2000)     |
| `DB_MAX_CONNS`               | No       | Max Postgres connections per pod (default: 10). Each pod also opens 1 for the readiness probe and up to 4 for webhook deduplication: keep replicas × (this value + 5) under the server's `max_connections`; an invalid value stops boot |
| `ORBIT_PUBLIC_URL`           | No       | Externally-visible base URL (e.g. `https://orbit.example.com`) for the OAuth 2.1 metadata document (`/.well-known/oauth-authorization-server`). Without it, the URL is derived from the request's `Host`/`X-Forwarded-Proto` headers — set this when Orbit isn't behind a proxy that validates those headers, so an MCP client can't be pointed at a spoofed token endpoint. |
| `BUILDER_URL`                | No       | Base URL of the AI Frontend Builder service (e.g. `http://builder:8081`). Empty (default) turns the feature off |
| `BUILDER_SHARED_SECRET`      | No       | HMAC secret shared by Orbit and the builder, at least 16 bytes. Required when `BUILDER_URL` is set (Orbit refuses to start without it). Signs Orbit→builder requests and preview tokens |
| `BUILDER_WORKER_CONCURRENCY` | No       | Maximum AI builder turns one Orbit replica runs at once (default: 2) |

---

## 📝 Changelog

Every release of Zeep Orbit ships with an embedded changelog — no external dependencies, no per-instance database. The [changelog](internal/dashboard/changelog.json) is a static JSON file in the repository, embedded in the binary at compile time. Users see the latest updates in the dashboard at `/changelog` automatically on every upgrade.

To add a new entry: edit `internal/dashboard/changelog.json`, add your release to the `entries` array (newest first), commit, and release. That's it.

---

## 🗺️ Roadmap

Full detail (per-milestone checklists, linked specs) lives in [`.specs/project/ROADMAP.md`](.specs/project/ROADMAP.md) — this table is a summary, kept in sync with it.

| Milestone | Status | Features |
|---|---|---|
| **M1 — MVP Core** | ✅ Done | Schema → REST, CLI, Docker Compose |
| **M2 — Developer Experience** | ✅ Done | Dashboard, SDKs, relationships & indexes, migrations, filtering/sorting |
| **M3 — Frontend Apps** | ✅ Done | GitHub Integration, Templates, Render Deploy, Custom Domains |
| **M4 — Governance & Security** | 🔵 In progress | Audit Log, Soft Delete + retention/purge, SSO, Rate Limiting, [RBAC per app](.specs/features/rbac-per-app/) (admin/editor/viewer), [global dashboard roles](.specs/features/dashboard-global-roles/) (superadmin/admin/auditor/member) · planned: [2FA](.specs/features/two-factor-auth/), schema change approval |
| **M5 — Storage & Events** | 🔵 In progress | S3 File Storage, [Inbound Webhooks](.specs/features/inbound-webhooks/) · planned: outbound webhooks, event bus |
| **M6 — i18n** | ✅ Done | pt-BR / English, language switcher |
| **M7 — SDKs** | ✅ Done | TS, Go, Python, Rust, Java, PHP clients |
| **M8 — Platform Services** | 🔵 In progress | planned: [SMTP/email integration](.specs/features/smtp-email-integration/) (invites, password reset), [observability integrations](.specs/features/observability-integrations/) (OpenTelemetry, Datadog, New Relic) |
| **M9 — Enterprise Licensing** | 🔵 In progress | planned: [dual-license model](.specs/features/enterprise-licensing/) (MIT core + gated enterprise features, annual subscription) |
| **M10 — End-User Row Authorization** | ✅ Done | [End-user row policies](.specs/features/end-user-row-policies/) (business role claim + admin-configured native Postgres RLS) and [configurable end-user roles per app](.specs/features/enduser-roles-config/) |

### Planned — visible in the dashboard, not functional yet

Some of these already appear in the dashboard as disabled controls or "Soon" badges so the roadmap is visible where it will land. They have **no backend today** and do nothing when clicked:

| Item | Where it shows up |
|---|---|
| Two-factor authentication ([spec](.specs/features/two-factor-auth/)) | Settings → Auth provider ("Require 2FA for all admins"), Dashboard users ("Reset 2FA" row action) |
| Schema-change approval | Settings → Database ("Require schema-change approval") |
| Enterprise licensing ([spec](.specs/features/enterprise-licensing/)) | Settings → License (UI-only preview, tab locked) |
| Code hosting: GitLab, Bitbucket | Integrations → Configuration (provider selector) |
| Deploy providers: Cloudflare Pages, DigitalOcean, AWS, Azure, Google Cloud | Integrations → Deploy providers (provider selector) |
| Dashboard auth providers: Microsoft Entra ID, Sign in with Apple, GitHub | Settings → Auth provider |
| Storage providers: Azure Blob Storage, Google Cloud Storage | Settings → Storage |
| AI-assisted app creation | Apps → "Create with AI" |

### Deferred / Backlog

- Sign in with Apple (per-app)
- TypeScript SDK code generator (`@zeeptech/orbit-generate`)
- Official prompt snippets for Claude Code / Cursor / Lovable
- GraphQL auto-generation
- Realtime subscriptions (WebSockets)
- Edge functions
- Multi-region support
- Marketplace of app templates
- RBAC with granular per-action permissions (beyond the fixed admin/editor/viewer levels)
- Microsoft Entra ID SSO

---

## 🛠️ Development

```bash
git clone https://github.com/zeeplabs/zeep-orbit
make build        # builds Go binary + dashboard UI
make test         # unit tests (no DB required)
make lint         # go vet
make run          # go run ./cmd/zeep
```

Integration tests require PostgreSQL:

```bash
TEST_DATABASE_URL=postgres://user:pass@localhost/testdb go test -p 1 -parallel 4 ./...
```

`-p 1 -parallel 4` matters here: `internal/dashboard` and `internal/mcpserver` share the same test database, and Go's default cross-package parallelism lets them step on each other's rows (deadlocks / spurious FK violations, not real bugs). This matches what CI runs — see `CONTRIBUTING.md`.

### Project structure

```
cmd/zeep/                  CLI entrypoint
internal/
  auth/                    Auth handlers (register, login, Google OAuth)
  config/                  YAML config loader + validation
  crypto/                  AES-256-GCM encryption
  dashboard/               Web dashboard backend + React UI + changelog
    changelog.json         Release history (embedded in binary)
  db/                      pgxpool client
  deploy/                  Deploy provider interface + Render implementation
  docs/                    OpenAPI spec generator
  github/                  GitHub App client (repos, deploy keys, templates)
  provisioner/             Schema/table provisioning
  query/                   SQL query builder (injection-safe)
  registry/                Thread-safe in-memory app registry
  server/                  HTTP router, handlers, middleware
  sshkey/                  ED25519 key pair generation (OpenSSH native)
charts/                    Helm chart
k8s/                       Kustomize manifests
clients/                   SDK clients (TS, Go, Python, Rust, Java, PHP)
examples/                  Example apps (Todo app)
```

---

## 🤝 Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). All contributions welcome — bug fixes, features, docs, tests.

---

## 📄 License

Zeep Orbit uses a dual-license model. The core (everything in this repository
except the enterprise directories below) is **MIT** — see [LICENSE](LICENSE).

Code under `internal/enterprise/` and its frontend mirror
`internal/dashboard/ui/src/enterprise/` is source-available under the
[Zeep Orbit Enterprise Source License](internal/enterprise/LICENSE): free to
read, study, and modify, but production use requires an active Enterprise
License Key. See [LICENSING.md](LICENSING.md) for the model overview,
[docs/en/enterprise-licensing.md](docs/en/enterprise-licensing.md) for a
product-facing explanation, and [COMMERCIAL_TERMS.md](COMMERCIAL_TERMS.md)
for the subscription terms.

No enterprise features exist yet — this only establishes the license
boundary ahead of the enterprise-licensing mechanism itself
([spec](.specs/features/enterprise-licensing/)).

---

## 🏢 About Zeep Tecnologia

Zeep Orbit was created by [Zeep Tecnologia](https://zeeptecnologia.com.br) to solve what we saw everywhere: teams using AI tools to build frontends in minutes — and getting stuck when they need a backend and deployment.

Spin up a database, write migrations, deploy an API, manage auth, handle secrets, configure domains, set up CI/CD — it kills momentum. And alternatives send your data and infrastructure outside your control.

Zeep Orbit is our answer: **one binary, your PostgreSQL, infinite apps.** Deploy in your own infrastructure, connect any frontend, move fast without the overhead.

We build open-source infrastructure for the AI era. [Join us](https://github.com/zeeplabs/zeep-orbit/discussions).
