# SaaS Multi-tenant Specification

Status: **draft, 2026-11-18**. Scope sized as Complex (new domain, security-critical). Next phases: design, then tasks. Items marked `[OPEN]` need a decision from the owner before design. Commercial parameters (prices, margins, credit values) are intentionally not part of this spec; plan limits live in plan data.

## Problem Statement

Zeep Orbit is self-hosted: one instance, one trust domain. ZeepLabs will also sell it as a hosted product where many companies and individuals create accounts, build apps and pay a monthly subscription, on shared infrastructure. Today the instance has no tenant: no organization entity, app names are unique across the whole instance, there is no signup, no plans or limits, platform roles (`admin`, `auditor`) see every app, and the AI builder runs every user's generated code in one container with a shared `/work`. The self-hosted edition must keep working, unchanged, after the update that introduces this.

## Verified starting point (2026-11-18, `origin/develop` at `47f7680`)

| Area | Today |
|---|---|
| Tenancy | No `organizations`, `tenant_id` or `org_id` anywhere. `apps.owner_id` → `dashboard_users`; per-app membership in `app_members` (`admin`/`editor`/`viewer`). |
| App naming | `apps.name` is `UNIQUE` instance-wide; the Postgres schema is derived from it (`schemaNameForDB`). |
| Visibility | `ListApps`: `superadmin` and `CanReadAnyApp` roles (`admin`, `auditor`) see all apps; `member` sees only apps in `app_members`. |
| Accounts | No public signup. `POST /dashboard/api/users` (admin) and the one-time bootstrap of the first superadmin. |
| Settings | Singleton tables: `brand_config`, `system_config`, `github_app_config`, `deploy_provider_config`; global `ai_providers`. |
| Limits and billing | None in the product. Per-app `rate_limit_config`; builder token/cost caps per user/session/month (`ai_usage_ledger`). The only monetization is the self-hosted enterprise license key (`enterprise-licensing`, Stripe lives in the separate `zeep-license-server` repo). |
| Builder | One daemon, one `/work` PVC, one uid for all sessions (review finding A1; mitigated only by non-dumpable daemon, documented as single-tenant). |
| Data isolation | One Postgres, schema per app, RLS for end users. `[PROVÁVEL]` shared connection pool and shared end-user role; blast radius to be confirmed in design. |

## Goals

- [ ] A person can sign up, get an organization, invite members, create apps and use the builder, with no other tenant able to see or touch their data or code.
- [ ] Every dashboard, REST, MCP, OAuth and webhook path is scoped to the caller's organization; a cross-tenant access test suite proves it.
- [ ] Plans enforce limits on active apps, members and AI usage (values live in plan data) and a monthly subscription is charged and reconciled.
- [ ] The builder of one organization cannot read, write or exhaust another organization's workspace.
- [ ] Self-hosted instances upgrade with no manual step, no data change visible to users and no new mandatory configuration; their UI does not show the organization concept while only one exists.

## Out of Scope

| Item | Reason |
|---|---|
| Licensing and distribution of the product, CI/registry changes | Separate decision and workstream, not specified here |
| Database-per-tenant or instance-per-tenant tier | Premium option for later; shared Postgres with schema per app is the baseline. |
| Per-session builder isolation inside one organization | Org members already see each other's projects; revisit only if a customer needs it. |
| gVisor/Kata runtime and real disk quotas for the builder | Phase 2 (P3 below). |
| Terms of service, privacy policy, DPA, LGPD review, data residency | To be handled with legal later (owner decision). Placeholders only. |
| Custom domains, SSO/SAML for tenants, marketplace | Not requested. |
| Changes to the end users of each app (`app_users`, RLS, app auth) | Unchanged; tenancy is about dashboard users and platform resources. |
| Hosting customer frontends inside Orbit | Frontends keep being published on the customer's own provider (Render today, via the customer's API key; Vercel/Cloudflare possible later). ZeepLabs does not absorb frontend hosting cost. Consequence: the deploy provider credential becomes a per-organization secret (see "Billing") |

---

## Assumptions and Open Questions

| # | Assumption / decision | Default | Confirmed? |
|---|---|---|---|
| A1 | The tenant is an **organization** with members; app names are unique **per organization** | Confirmed by owner | y |
| A2 | Keep shared Postgres, schema per app; add `org_id` and an explicit `apps.schema_name`; a default organization is created by migration and owns all existing data | Confirmed by owner | y |
| A3 | Builder isolation: one builder pod per organization (own PVC, NetworkPolicy, scale to zero when idle); gVisor and quotas in phase 2; self-hosted keeps the single builder | Confirmed by owner | y |
| A4 | Self-hosted keeps existing: free with limits **and** a paid license | Confirmed by owner | y |
| A5 | Initial plan limits (active apps, members, AI usage) are defined outside this spec and live in plan data | Provisional | y |
| A6 | Signup, email verification, organization creation, invitations are all in scope | Confirmed by owner | y |
| A7 | SaaS vs self-hosted is one codebase with a deployment mode; any new env var is documented in `README.md` and `RELEASE.md` (AGENTS §8) | Proposed | n |
| Q1 | The plan limit is on **active backend apps**: the backends that run inside Orbit's infrastructure (the resource ZeepLabs pays for). Active = not archived and not deleted; archived apps do not count but follow the retention rule in "Billing". It is a stock limit, not a creation count; creation is rate limited so create/delete loops cannot burn resources. Frontends are not counted (see Out of Scope) | Decided by owner (2026-11-18) | y |
| Q2 `[OPEN]` | What is a "credit"? Credits are a presentation layer over AI cost stored in micro-USD; how many credits a plan grants is decided outside this spec (see "Credit accounting") | Method decided; values open | n |
| Q3 | AI provider keys. **Paid plans:** ZeepLabs-owned key, consumes credits. **Free plan:** AI only with the organization's **own provider key (BYO)**, which does not consume platform credits. BYO is therefore part of the MVP, not a later feature: ledger records the key owner; keys encrypted at rest per organization, never logged or returned by the API, staff access audited; base URL validation as today. Note: non-technical users often have no API key, so the free plan will mostly attract technical users | Decided by owner | y |
| Q4 | Block new creation at the limit; 7-day grace on failed payment, then read-only | Confirmed by owner | y |
| Q5 `[OPEN]` | Abuse control: owner asked for help choosing. Recommended layered set in "Abuse control" (stricter on the free plan, which has no payment method). Final tuning in design | Proposed | n |
| Q6 | SMTP/email: ZeepLabs sends through **zeep-notification-service over HTTP**, same integration pattern the Notti service already uses. GitHub App: **ZeepLabs-owned app on SaaS**, one installation per organization (see "GitHub on SaaS"); the per-instance app stays for self-hosted. Brand/system config: platform-owned, per-org brand later | Email and GitHub App both confirmed by owner | y |
| Q7 | Platform-staff access to customer data: for now **recorded in the database** (audit table); a core system that connects all ZeepLabs products comes later, so records are written as exportable events | Confirmed by owner | y |
| Q8 | Customer requests (export, deletion, account changes) need their own **feature** (P2 story "Customer requests") | Confirmed by owner | y |
| Q9 | Currency: plans are charged in **BRL**; the license-service already fixes plan currency to `brl` | Decided by owner | y |
| Q10 | Commercial targets are tracked outside this repository | n/a | n/a |
| Q11 | Free plan: no platform AI (BYO key only) and limits on non-AI resources (hosted backend apps created through the UI). No payment method is required | Decided by owner; limit values `[OPEN]` | y |
| Q12 `[OPEN]` | End of subscription: organization falls to the free plan (license-service fallback plan); nothing is deleted immediately; excess apps are paused, data kept for a retention period with notice and export (proposed 90 days, to validate with legal/LGPD) | Proposed | n |
| Q13 | Payment: Stripe through the ZeepLabs **license-service**, same flow ZeepNotti uses | Decided by owner | y |
| Q14 | v1 limit dimensions: **enforced** = active backend apps, members, AI credits; **measured and alerted only** = storage, rows and requests per organization (enforcement later). Values live in plan data (license-service `features`) | Decided by owner (2026-11-18) | y |
| Q15 | A **paused** app state exists in the model and API (end of subscription, idle pause on the free plan): data kept, the API answers with a clear error. Retention period value `[OPEN]` (Q12) | Decided by owner; value open | y |
| Q16 | Per-organization configuration: BYO AI key, deploy provider credential (Render) and GitHub App installation | Decided by owner | y |
| Q17 | Every Orbit organization signup creates one organization in the license-service (same flow as ZeepNotti); the mapping between the two ids is defined in design | Decided by owner | y |
| Q18 | Abuse hooks are in the base design: rate limiting, a staff switch to suspend an organization, and audit events. The final set of limits is tuned later | Decided by owner | y |

---

## User Stories

### P1: Organizations and backward-compatible migration ⭐ MVP

**User Story**: As an operator, I want an organization entity that owns apps and members so that tenants can share one instance, without changing anything for existing self-hosted installs.

**Why P1**: Everything else hangs on it.

**Acceptance Criteria**:

1. WHEN the instance upgrades THEN the system SHALL create one default organization, move every existing app, frontend app, member and builder session into it, and change no schema name, API route or response shape visible to existing clients.
2. WHEN the instance runs in self-hosted mode with exactly one organization THEN the dashboard SHALL NOT show organization switchers, names or settings.
3. WHEN an organization is created THEN the system SHALL give it an immutable id, a unique slug and an owner.
4. WHEN a request is made without an organization context in self-hosted mode THEN the system SHALL resolve it to the default organization.
5. WHEN the migration runs twice or on a replica during rollout THEN it SHALL be idempotent and additive, and replicas on the previous version SHALL keep working.

**Independent Test**: Upgrade a copy of a populated v1.11-era database; run the existing e2e suite unchanged; verify no `schema_name` differs from the old derived name.

---

### P1: App names unique per organization ⭐ MVP

**User Story**: As a tenant, I want to name my app anything so that another tenant's app with the same name never collides with mine.

**Acceptance Criteria**:

1. WHEN an app is created THEN the system SHALL enforce `UNIQUE(org_id, name)` and SHALL store an explicit `schema_name`.
2. WHEN an app already exists THEN its `schema_name` SHALL equal what `schemaNameForDB(name)` produced before the migration.
3. WHEN a new app is created in a non-default organization THEN its `schema_name` SHALL be unique across the instance, valid as a Postgres identifier (63-byte limit) and SHALL NOT be guessable from another tenant's data.
4. WHEN code needs an app's schema THEN it SHALL read `apps.schema_name`; `schemaNameForDB` is only used when generating the value at creation (update AGENTS.md §1 accordingly).

**Independent Test**: Two organizations create an app with the same name; both work; their tables and RLS do not interact.

---

### P1: Membership, roles and tenant scoping ⭐ MVP

**User Story**: As an organization owner, I want members with roles inside my organization so that my team works together and nobody outside it sees anything.

**Acceptance Criteria**:

1. WHEN a user belongs to organizations THEN each membership SHALL carry an organization role (`owner`, `admin`, `member`); the existing per-app roles (`admin`/`editor`/`viewer`) SHALL keep working inside the organization.
2. WHEN `CanReadAnyApp` semantics apply (`admin`, `auditor`) THEN they SHALL be limited to the caller's organization, except for platform staff.
3. WHEN any dashboard API, REST API, MCP tool, OAuth token, personal access token, app token, webhook, audit-log query, usage report or builder endpoint is called THEN the system SHALL filter by the caller's organization and respond 404 (not 403) for resources of another organization.
4. WHEN a user is removed from an organization THEN their sessions, PATs and OAuth grants for it SHALL stop working immediately.
5. WHEN the platform-staff role accesses a customer organization THEN the access SHALL be explicit, scoped and written to the audit log. `[OPEN Q7]`
6. WHEN the same email belongs to two organizations THEN the user SHALL be able to switch between them without a second login.

**Independent Test**: A cross-tenant test suite that, for every route in the router table, calls it as a user of organization B against a resource of organization A and expects 404. The suite fails the build when a new route is not covered.

---

### P1: Signup, verification and onboarding ⭐ MVP

**User Story**: As a new customer, I want to create an account and my first organization myself so that I can start without contacting ZeepLabs.

**Acceptance Criteria**:

1. WHEN a visitor submits name, email and password THEN the system SHALL normalize the email (lowercase) and name (Title Case), validate them with `net/mail.ParseAddress` (AGENTS §4), and send a verification email; the account SHALL NOT create apps or run the builder until verified.
2. WHEN the email is verified THEN the system SHALL let the user create an organization (name, slug) and become its `owner` on the free plan.
3. WHEN an owner or admin invites an email THEN the system SHALL send a signed, expiring, single-use invitation; accepting it SHALL add the user to that organization only.
4. WHEN signup is attempted repeatedly from one source THEN the system SHALL rate limit it and SHALL NOT reveal whether an email is already registered. `[OPEN Q5]`
5. WHEN the instance runs in self-hosted mode THEN public signup SHALL be disabled by default.
6. Signup, verification and invitation tokens SHALL be stateless and signed (HMAC with `exp`), never held in process memory (AGENTS §4).

**Independent Test**: Sign up in a fresh instance in SaaS mode, verify the email, create an organization, invite a second user, and confirm the second user sees only that organization.

---

### P1: Plans and limits ⭐ MVP

**User Story**: As ZeepLabs, I want each organization bound to a plan with enforced limits so that usage and cost stay inside what the customer pays for.

**Acceptance Criteria**:

1. WHEN an organization is created THEN it SHALL start on the free plan: no platform AI (builder only with the organization's own provider key, Q3), and limits on non-AI resources whose values live in plan data `[OPEN Q11]`. Paid plans bind active apps, members and a credit allowance, also in plan data (license-service plan `features`), not in code.
2. WHEN an action would exceed a limit (create app, invite member, start a builder turn) THEN the system SHALL refuse it with an English error code and message, and the dashboard SHALL show a localized upgrade prompt.
3. WHEN the builder consumes tokens THEN `ai_usage_ledger` SHALL attribute the cost to the organization, and the organization's monthly credits SHALL be checked before every model call, including when the provider reports no `usage` (review finding B1) and under concurrent sessions of the same organization (review finding B3).
4. WHEN the month rolls over THEN the credit balance SHALL reset by the organization's billing anchor, using stateless computation (no in-memory scheduler required for correctness).
5. WHEN a self-hosted instance runs without a plan configuration THEN no limit SHALL apply other than those that exist today.

**Independent Test**: Free organization creates apps until the limit, is refused with the documented error; spends credits until the cap, the next turn is refused before any model call.

---

### P1: Builder isolation per organization ⭐ MVP

**User Story**: As a tenant, I want my generated code and workspace isolated from other tenants so that a malicious prompt or dependency in someone else's project cannot read mine.

**Acceptance Criteria**:

1. WHEN an organization first uses the builder in SaaS mode THEN the system SHALL start a builder instance dedicated to that organization with its own volume, service account, NetworkPolicy and HMAC secret, and SHALL stop it after an idle period.
2. WHEN code runs in organization A's builder THEN it SHALL have no network path to organization B's builder, to the Orbit API or to the database; egress is limited to the registry proxy.
3. WHEN the Orbit API calls a builder THEN it SHALL select the instance by the session's organization and SHALL NOT accept a builder address from the client.
4. WHEN the builder's secret or token is issued THEN it SHALL be scoped to one organization and one purpose, with short expiry (as today, per purpose).
5. WHEN the instance runs self-hosted or with Compose THEN the current single builder SHALL keep working unchanged and remain documented as single-tenant.
6. WHEN a session workspace or an organization is deleted THEN its volume data SHALL be removed.

**Independent Test**: From a build in organization A, attempt to reach B's builder and Orbit's port; both fail. Starting A's builder does not start B's.

---

### P2: Subscription billing

**User Story**: As a customer, I want to pay monthly and change plans so that I can grow beyond the free limits.

**Acceptance Criteria**:

1. WHEN an owner chooses a paid plan THEN the system SHALL create a checkout with the payment provider (Stripe proposed) and activate the plan from a verified webhook, never from the browser redirect.
2. WHEN a payment fails THEN the system SHALL apply the grace and suspension policy `[OPEN Q4]` and notify the owner.
3. WHEN a webhook is delivered twice or out of order THEN processing SHALL be idempotent and converge to the provider's state.
4. WHEN the owner cancels THEN the plan SHALL stay until the period ends, then fall back to free limits; data over the free limits SHALL be kept read-only and never deleted without notice.
5. Payment-provider secrets SHALL live in platform configuration, never in logs, responses or per-organization data.

**Independent Test**: Test-mode checkout upgrades a plan; replaying the webhook changes nothing; a simulated failed payment follows the grace policy.

---

### P2: Per-organization usage and settings

**User Story**: As an owner, I want to see my organization's usage and manage its members and settings so that I can control cost and access.

**Acceptance Criteria**:

1. WHEN an owner opens usage THEN the dashboard SHALL show apps, members and credits used versus the plan, and the builder cost ledger for the organization.
2. WHEN platform-level settings apply `[OPEN Q6]` THEN the organization settings page SHALL show only what the organization can change.
3. WHEN an owner deletes the organization THEN the system SHALL follow the retention policy `[OPEN Q8]` and SHALL write an audit entry.

---

### P2: Platform operator console

**User Story**: As ZeepLabs staff, I want to see organizations, plans, usage and abuse signals so that I can support customers and stop abuse.

**Acceptance Criteria**:

1. WHEN staff lists organizations THEN the system SHALL show plan, usage, status and last activity, without exposing customer data by default. `[OPEN Q7]`
2. WHEN staff suspends an organization THEN its API, dashboard and builder SHALL stop accepting new work while data is retained.

---

### P2: Customer requests (data export, deletion, account changes)

**User Story**: As a customer, I want to file requests about my account and data (export, deletion, correction, closing the organization) so that ZeepLabs can handle them in a traceable way.

**Why P2**: Needed before public launch for legal and support reasons, but not for the first internal tenants.

**Acceptance Criteria**:

1. WHEN an owner files a request THEN the system SHALL record it with type, organization, requester, timestamp and status (`open`, `in_progress`, `done`, `rejected`), and confirm by email through the notification service.
2. WHEN platform staff handles a request THEN every step SHALL be written to the audit table and exported as an event (see Q7).
3. WHEN an export is requested THEN the result SHALL contain only that organization's data and be delivered through an expiring, signed link.
4. WHEN a deletion is requested THEN the system SHALL follow the retention policy and SHALL NOT delete data before the confirmation step.
5. WHEN a request comes from someone who is not an owner of the organization THEN the system SHALL reject it.
6. Which requests the law requires, their deadlines and who is controller versus processor for end-user data of each app are `[OPEN]` for legal review (Out of scope for this spec).

**Independent Test**: File an export request as an owner, handle it in the operator console, download the file, and see the full trail in the audit table.

---

### P3: Builder hardening phase 2

**User Story**: As ZeepLabs, I want the per-organization builder to run in a stronger sandbox with real disk quotas so that a compromised build cannot escape or exhaust the node.

**Acceptance Criteria**:

1. WHEN the cluster provides gVisor or Kata THEN builder pods SHALL run with that RuntimeClass.
2. WHEN a session exceeds its disk quota THEN the filesystem SHALL enforce it, not a watchdog.

---

## Credit accounting (Q2)

Credits are a presentation layer over AI cost stored in micro-USD. The budget behind a credit is a commercial decision made outside this spec; the mechanics below do not depend on it.

1. Each model call debits its actual cost (input, cache read, cache write, output, by the catalog price at that time); failed and retried attempts debit too, as the provider bills them.
2. Reserve the estimated cost before a call and settle the real cost after (review findings B1, B3).
3. Hard stop at zero. No automatic overage; extra credits only as a purchased pack.

## GitHub on SaaS (Q6)

Today `github_app_config` is a singleton: one GitHub App owned by the instance's company, installed on that company's GitHub organization, used to create and sync private repositories from templates. It is not used to sign users in. On SaaS the recommended model is **one GitHub App owned by ZeepLabs**, installed by each customer on their own GitHub account or organization, with one `installation_id` stored per organization; installation tokens are short-lived and scoped to "Only select repositories" as today. Self-hosted keeps its own app. Requirements this adds: the app's private key and webhook secret are a single high-value platform secret (rotation plan, never per-tenant, never in logs); the installation callback carries a signed state tied to the organization so one tenant cannot claim another's `installation_id`; GitHub webhooks are verified with the platform secret and routed to the organization by `installation_id`. "Sign in with GitHub" would be a separate OAuth feature and is not part of this spec.

## Billing

**Billing through the license-service** (same flow as ZeepNotti): Orbit's backend calls the product API with a product token. Available today (per the license-server README): organizations, plans with a `features` map, card-only Stripe Checkout, change-plan with proration and preview, cancel at period end, resume, Stripe customer portal, fallback plan when a subscription ends, offline Ed25519 license tokens (reusable for the paid self-hosted license). Gaps: **usage metering and the credit balance are not in the license-service and stay in Orbit** (ledger per organization, reset by the subscription period); Pix/boleto are not offered by the card-only checkout and need validation for the Brazilian audience; the mapping between an Orbit organization and a license-service organization must be defined in design; whether the one-shot checkout can sell credit packs is to be confirmed.

**End of subscription (Q12).** Fall to the free plan; delete nothing immediately; if the organization has more active apps than the free limit the owner chooses which stay active and the rest are paused (data kept, the API answers with a clear error, notice by email through the notification service); after the retention period, delete with prior notice and an export available. Monthly credits expire at period end; purchased packs may last longer (proposal: 12 months).

**Deploy provider credential per organization.** Today `deploy_provider_config` is a singleton (one Render API key per instance, enforced by a unique index on a constant). On SaaS each organization connects its own provider account with its own API key, so this config must become per-organization. It is a third-party secret of the same class as a BYO AI key: encrypted at rest, never logged or returned by the API, validated on save (as `ValidateAPIKey` does for Render), rotatable, with staff access audited. Frontend hosting cost and quota stay with the customer's provider account.

**To validate with legal/accounting before launch** (not assumed): validity of prepaid credits, consumer withdrawal rights for online sales (CDC), the retention period and LGPD basis, tax rates and invoicing, terms of use and an acceptable-use policy.

## Abuse control (Q5)

Recommended layered set; tune in design before opening public signup.

- **Signup:** email verification before any app or builder use, disposable-email blocking, per-IP and per-subnet rate limits, challenge on signup. A payment method is the strongest filter but the free plan has none (Q11), so the free plan is the most exposed and gets the strictest limits.
- **AI cost:** per-turn, per-session and per-day caps (the daily cap bounds bursts), a concurrency limit per organization, a hard stop at zero credits. Free plan has no platform AI, so only BYO traffic runs there.
- **Builder and hosted apps:** CPU, memory, time and disk limits per organization; egress restricted (the DNS residual risk, finding A4, stays open); SMTP only through the notification service with a send limit; apps idle for a set period are paused automatically on the free plan; raw outbound mail blocked.
- **Platform misuse:** hosting of phishing, spam or mining is covered by an acceptable-use policy in the terms and by anomaly alerts built on the audit events.
- **Response:** a staff kill switch to suspend an organization, itself audited; a chargeback suspends the paid organization.
- **Dependency:** real per-organization session isolation (review finding A1) remains a launch blocker, and it matters most for the free plan.

---

## Edge Cases

- WHEN two organizations create apps with the same name concurrently THEN both succeed with distinct `schema_name`.
- WHEN a generated `schema_name` collides or exceeds 63 bytes THEN creation SHALL retry with a new suffix or fail with a clear English error, never truncate silently.
- WHEN a user is the sole owner and tries to leave or be removed THEN the system SHALL refuse until ownership is transferred.
- WHEN an invitation is used by a different email THEN it SHALL be rejected.
- WHEN a replica running the previous version reads data created by the new version during a rolling update THEN it SHALL still work (additive columns with defaults).
- WHEN the Orbit API cannot reach an organization's builder THEN the builder status SHALL report `builder_unreachable` for that organization only.
- WHEN credits reach zero in the middle of a turn THEN the turn SHALL stop at the next step boundary with a clear status, and what was applied SHALL be recorded.
- WHEN a free-tier organization is abusive (many signups from one source, huge workspaces) THEN platform staff SHALL be able to suspend it without deleting data.

---

## Requirement Traceability

| Requirement ID | Story | Phase | Status |
|---|---|---|---|
| SAAS-01 to SAAS-05 | P1: Organizations and migration | Specify | Pending |
| SAAS-06 to SAAS-09 | P1: App names per organization | Specify | Pending |
| SAAS-10 to SAAS-15 | P1: Membership, roles, scoping | Specify | Pending |
| SAAS-16 to SAAS-21 | P1: Signup and onboarding | Specify | Pending |
| SAAS-22 to SAAS-26 | P1: Plans and limits | Specify | Pending |
| SAAS-27 to SAAS-32 | P1: Builder isolation | Specify | Pending |
| SAAS-33 to SAAS-37 | P2: Billing | Specify | Pending |
| SAAS-38 to SAAS-40 | P2: Usage and settings | Specify | Pending |
| SAAS-41 to SAAS-42 | P2: Operator console | Specify | Pending |
| SAAS-45 to SAAS-49 | P2: Customer requests | Specify | Pending |
| SAAS-43 to SAAS-44 | P3: Builder hardening | Specify | Pending |

(The IDs follow the order of the acceptance criteria in each story; they will be written inline when the design phase fixes the final list.)

**Coverage:** 49 total, 0 mapped to tasks.

---

## Dependencies and risks

- **Review findings that become blockers for SaaS** and must land first or inside this feature: A1/A2/A4 (builder isolation, disk, DNS egress), B1 and B3 (budget with missing usage and concurrent sessions), B2 (turn retry limit), C2 (API key reused on `base_url` change).
- **Largest security surface:** tenant scoping of every route. Mitigation is the route-table cross-tenant test in the P1 membership story.
- **Cost exposure:** free signups consume builder CPU and model spend; plan limits and abuse controls must exist before public signup opens.

## Success Criteria

- [ ] A fresh SaaS-mode instance supports two organizations end to end (signup, apps, builder, limits) with the cross-tenant suite green.
- [ ] A populated self-hosted database upgrades with the existing e2e suite passing unchanged and no schema renamed.
- [ ] No route is reachable across organizations (suite fails the build when a route is added without coverage).
- [ ] A free organization cannot exceed its plan limits (members, apps, credit cap), including under concurrent builder sessions.
- [ ] Builder code in one organization cannot reach another organization's builder, the Orbit API or the database.
