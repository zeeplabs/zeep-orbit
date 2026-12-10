# Builder Network Isolation Tasks

## Execution Protocol (MANDATORY -- do not skip)

Implement these tasks with the `tlc-spec-driven` skill: **activate it by name and follow its Execute flow and Critical Rules.** Do not search for skill files by filesystem path. If the skill cannot be activated, STOP and tell the user.

Commits only when the user asks (AGENTS.md §2). Tasks touching `charts/`, `k8s/`, CI workflows are higher-risk (AGENTS.md §8): explain the diff and get explicit confirmation before applying. No release, tag or version bump.

---

**Spec**: `.specs/features/builder-network-isolation/spec.md`
**Design**: `.specs/features/builder-network-isolation/design.md`
**Feasibility**: `.specs/features/builder-network-isolation/t2-feasibility.md`
**Status**: Approved (2026-12-09): spec, PR split and the recommendations of design.md Q1-Q7 confirmed by the maintainer, including AGENTS.md §8 for PR-1 and PR-2. PR-0..PR-2 in progress; PR-3 (T1) and PR-4 (T2b, after a cluster probe) not started. No version bump or release in this work (next release is 1.13.0, cut separately). Revised 2026-12-09 to be infra-agnostic (T1 platform-independent, T3/T4 Kubernetes-only, platform matrix, PR-0 docs).** Base: `origin/develop`; branch used for the spec: `feat/builder-network-isolation`.

---

## Proposed PR split

Each PR targets `develop`, is small, carries its own tests, docs (EN + pt-BR) and CHANGELOG line, and passes the gates alone.

| PR | Branch (proposed) | Scope | Platforms | Depends on | Notes |
| --- | --- | --- | --- | --- | --- |
| PR-0 | `docs/builder-isolation-platform-matrix` | Docs only: Isolation model + Deployment caveats (EN + pt-BR): "Orbit detects, does not create, isolation outside shipped manifests"; the platform matrix with its tags; "no netns under `RuntimeDefault` + `drop ALL`" | all | none | No code, no chart. Can merge first and stands alone (describes T1 as planned: word it as "planned" until PR-3 lands, or hold the T1 paragraphs for PR-3). |
| PR-1 | `fix/builder-netpol-dns-cidrs` | T3 | **Kubernetes only** | none | Chart + Kustomize comment + docs. Smallest, highest value for the EKS case. |
| PR-2 | `feat/builder-scheduling-values` | T4 | **Kubernetes only** | none | Chart only + docs. Touches `builder.yaml`, `registry-proxy.yaml`, `values.yaml`. |
| PR-3 | `feat/builder-network-selftest` | T1 | **platform-independent** (Go in the builder + Orbit; no per-platform code). Manifest env wiring for Helm, Kustomize, Compose only | none (merge after PR-1/PR-2 to avoid textual conflicts in `builder.yaml`/`values.yaml`) | Go (builder + Orbit), UI, manifest env, docs. Largest. |
| PR-4 | `feat/builder-offline-steps` | T2b (Landlock) | any Linux host, kernel-dependent | decision Q1, PR-3 (health contract) | **Approved (Q1) and implemented.** Default off. |
| PR-5 | `docs/builder-netpol-alternatives` | T5 | Kubernetes (Cilium/Calico/AWS CRDs) | PR-1..PR-3 | Optional; only tested material, rest documented as unverified. |

Suggested merge order: PR-0, PR-1, PR-2, PR-3, then PR-4/PR-5.

### PR-0: Platform matrix docs

**D0.1: Matrix and statements**
- **What**: add the platform matrix from `spec.md` (Kubernetes, Compose, Swarm, ECS/Fargate, Nomad, Podman, plain `docker run`, Easypanel) to `docs/en/ai-frontend-builder.md` ("Deployment caveats") and `docs/pt-BR/ai-frontend-builder.md`, keeping the VERIFIED/DOCUMENTED/UNKNOWN tags and the evidence table; state the spec's docs acceptance criteria 1-5 in "Isolation model"; update the existing "Easypanel and Docker Swarm: isolation is unverified" bullet to point at the matrix and at T1; add the generic env-var recipe for platforms without a shipped manifest.
- **Done when**: EN and pt-BR read in parity; no cell is promoted beyond what `spec.md` tags it; no secrets, hosts, cluster identifiers or customer data; no README table row changed (so no translated-README sync needed unless a row is added).
- **Verify**: read both files side by side; grep both for `1.1.1.1`, `172.20.0.10` (the only allowed public/generic values) and for any hostname or id that is not `*.example`.
- **Does not touch** `charts/` or `k8s/` (no AGENTS.md §8 confirmation needed); CHANGELOG `[Unreleased]` line.

**D0.2: Re-run the matrix probes when a maintainer on another platform can** (U6): each promoted cell needs the probe output recorded in `validation.md`.

## Test Coverage Matrix

| Code Layer | Required Test Type | Coverage Expectation | Location Pattern | Run Command |
| --- | --- | --- | --- | --- |
| `internal/builder/netcheck.go` | unit (fake dialer, fake clock) | Every classification and state transition in spec AC1-AC4, AC8; no address in logs; goroutine stops | `internal/builder/netcheck_test.go` | `go test ./internal/builder/...` |
| `cmd/zeep-builder/main.go` config | unit | Each new env var valid/invalid; value never echoed | `cmd/zeep-builder/main_test.go` | `go test ./cmd/zeep-builder/...` |
| Health contract (`server.go`, `sandbox`) | unit (httptest) | JSON shape, additive, signed route unchanged | `internal/builder/server_test.go`, `internal/agent/sandbox/*_test.go` | same |
| `availability()` + status + create gate | integration (real DB, existing pattern) | Spec AC5-AC7, AC9; option off = unchanged | `internal/dashboard/builder_handlers_test.go` | `go test -p 1 -parallel 4 ./internal/dashboard/...` |
| Dashboard UI banner | vitest + Testing Library | Banner per state; reason mapping; both locales | `internal/dashboard/ui/src/**/*.test.tsx` | `cd internal/dashboard/ui && npx tsc -b && npm test && npm run build` |
| Helm chart | manifest gate | See T3/T4/T1 render matrix below; default render diff empty | `charts/zeep-orbit` | `helm lint` + `helm template` + `diff` |
| Kustomize | manifest gate | Builds | `k8s/builder` | `kubectl kustomize k8s/builder` |
| Offline steps (T2b) | unit + Linux-only integration | Mode resolution, argv wrapping (install never wrapped), helper blocks loopback TCP, skipped when unsupported | `internal/builder/exec_offline_test.go`, `cmd/zeep-builder/sandbox_exec_linux_test.go` | `go test ./internal/builder/... ./cmd/zeep-builder/...` |

**Render matrix (every chart PR)**: save `helm template` output from `origin/develop` before editing, for (a) defaults, (b) `builder.enabled=true` with a dummy shared secret; both need dummy `secrets.databaseUrl` and `secrets.google.*` (the chart `required`s them). After the change, (a) and (b) must `diff` empty; then render with each new value set and read the diff by eye. Use a values file, not many `--set` flags.

## Gate Check Commands

| Gate Level | When to Use | Command |
| --- | --- | --- |
| Quick | Backend-only task | `go build ./... && go test -p 1 -parallel 4 ./internal/builder/... ./internal/agent/... ./internal/dashboard/... ./cmd/... && go vet ./... && gofmt -l <changed .go files>` |
| Full | Task touches UI or locales | Quick + `cd internal/dashboard/ui && npx tsc -b && npm test && npm run build` + `python3 -c "import json; json.load(open('src/locales/en.json'))"` (and `pt-BR.json`) |
| Chart | Chart/Kustomize task | `helm lint charts/zeep-orbit -f <values>` + render matrix + `kubectl kustomize k8s/builder` |
| Build | PR ready | `go test -p 1 -parallel 4 ./...` + Full + Chart where relevant |

---

## Execution Plan

```
PR-0 (docs matrix) ─> (can merge first)
PR-1 (T3, k8s) ─┐
PR-2 (T4) ─┼─> PR-3 (T1) ─> PR-4 (T2b, if approved) ─> PR-5 (T5, optional)
```

---

## Task Breakdown

### PR-1: T3 DNS CIDRs

**T3.1: Values, template, validation**
- **What**: `builder.networkPolicy.dns.cidrs: []` in `values.yaml`; render `ipBlock` peers into the DNS egress rule of **both** policies in `networkpolicy-builder.yaml`; CIDR shape check via a named template in `_helpers.tpl` that fails with a clear message.
- **Where**: `charts/zeep-orbit/values.yaml`, `templates/networkpolicy-builder.yaml`, `templates/_helpers.tpl`
- **Done when**: default render diff empty (builder off and on); with `cidrs: ["172.20.0.10/32"]` both policies list the extra peer on 53 UDP+TCP in addition to the selector; `["not-a-cidr"]` fails `helm template`; `helm lint` clean.
- **Verify**: render matrix. **Confirm with Julio before applying** (AGENTS.md §8).

**T3.2: Kustomize parity and docs**
- **What**: commented example peer in `k8s/builder/networkpolicy.yaml`; docs (EN + pt-BR) in Deployment caveats: EKS Auto Mode case, how to read the resolver (`/etc/resolv.conf` of a pod), the ClusterIP `ipBlock` caveat (U4), and a sentence that NetworkPolicy is a no-op on a CNI that ignores it; `values.yaml` header comment; CHANGELOG `[Unreleased]`.
- **Done when**: `kubectl kustomize k8s/builder` builds; docs mention no real host/cluster; the "needs a CNI that enforces them" limitation is explicit.
- **Depends**: T3.1.

### PR-2: T4 Scheduling

**T4.1: Values and templates**
- **What**: `nodeSelector`, `tolerations`, `affinity`, `priorityClassName` for `builder` and `builder.registryProxy`, rendered with the `with` pattern of `deployment.yaml`; empty defaults.
- **Where**: `values.yaml`, `templates/builder.yaml`, `templates/registry-proxy.yaml`
- **Done when**: default render diff empty (builder on and off); each value set renders in the right pod spec and only there; `helm lint` clean.
- **Verify**: render matrix. **Confirm with Julio before applying.**

**T4.2: Docs and comments**
- **What**: `values.yaml` comments, docs (EN + pt-BR): dedicated nodes + own security group is the control that works when the CNI does not enforce policy; EKS Auto Mode NodeClass/NodePool pointer; RWO zonal PVC warning; CHANGELOG.
- **Depends**: T4.1.

### PR-3: T1 Self-test

**T1.1: Prober** (`internal/builder/netcheck.go` + tests)
- Config struct, classification, positive control, state machine, stale handling, logging by id only. **Done when** unit tests for spec AC1-AC4, AC8 pass; `go test -race` clean.

**T1.2: Builder wiring** (`cmd/zeep-builder/main.go`, `internal/builder/server.go`)
- Parse `BUILDER_CANARY_PUBLIC_ADDR`, `BUILDER_CANARY_ORBIT_ADDR`, `BUILDER_CANARY_EXTRA_ADDRS`, `BUILDER_NETWORK_CHECK_INTERVAL`; start the loop; extend `HealthResponse`. **Done when** config tests cover valid/invalid/no-echo and the health JSON test passes.
- **Depends**: T1.1.

**T1.3: Orbit contract** (`internal/agent/sandbox`, `internal/dashboard/builder_handlers.go`, `builder_runtime.go`, `server.go`)
- `sandbox.Health` field; `BuilderStatus.network_isolation`; reasons `network_isolation_unverified|failed`; `BUILDER_REQUIRE_NETWORK_ISOLATION`; gate also in session creation; missing field = `unverified`. **Done when** integration tests cover option off/on x state x missing field, and the body carries no host.
- **Depends**: T1.2.

**T1.4: UI** (`internal/dashboard/ui`)
- Banner for superadmin; neutral message for others (per Q4); `t()` strings in `en.json` and `pt-BR.json`; vitest. **Done when** the Full gate passes.
- **Depends**: T1.3.

**T1.5: Chart, Kustomize, Compose env**
- `builder.requireNetworkIsolation` (Orbit env only when true), `BUILDER_CANARY_ORBIT_ADDR` on the builder, optional `builder.networkCheck.*`; Kustomize parity; Compose unchanged apart from docs. **Done when** the render matrix shows: builder off -> identical; builder on -> only the new builder env line (diff reviewed); option on -> Orbit env present. **Confirm with Julio before applying.**
- **Depends**: T1.3.

**T1.6: Docs**
- Isolation model (what `verified` means and does not), Deployment caveats (detection, EKS Auto Mode, resolver tip), env tables (EN + pt-BR), README config row + the three translated READMEs, CHANGELOG, record "netns for code steps is not possible under `RuntimeDefault` + `drop ALL`" (from the feasibility). **Done when** EN/pt-BR parity is checked by reading both.
- **Depends**: T1.5.

**T1.7: Manual validation**
- Run the builder image on Compose (expect `verified`) and in a namespace without an enforcing CNI (expect `failed`). Record the results in a `validation.md` in this folder, including what could not be tested.

### PR-4: T2b Offline steps (only if Q1 is approved)

**T2.0: Cluster probe (precondition)**
- Run `cluster-probe-pod.yaml` (this folder) as a pod on the target cluster; it uses the chart's securityContext and prints the Landlock ABI version (see `t2-feasibility.md`, "Target cluster facts"). If Landlock ABI < 4 there, stop: T2b would be `unavailable` on that cluster; decide whether to continue.

**T2.1: Helper and mode** — `cmd/zeep-builder` `sandbox-exec` entry (Linux build tag, stub for other OS like `dumpable_other.go`), `BUILDER_OFFLINE_STEPS` parsing, kernel probe + loopback self-test. **Done when** the Linux integration test shows `EACCES` and is skipped where unsupported.

**T2.2: Executor integration** — wrap `typecheck`/`lint`/`build` only; `install` and the fallback never wrapped; `ErrOfflineUnavailable` for `on`; health `offline_steps`. **Done when** argv-wrapping tests pass, existing `exec_test.go` stays green, and a run with the real template under the chart flags passes (as in feasibility test 10).

**T2.3: Docs/CHANGELOG** — document partial coverage (UDP/DNS remain), kernel dependency, default off, behavior change risk.

### PR-5: T5 Alternative policies (optional)

Evaluate `CiliumNetworkPolicy` (`toFQDNs` would address the DNS channel), Calico, and `networking.k8s.aws` CRDs. **Done when**: only templates that were applied and observed enforcing on a real or kind cluster are shipped; everything else is written down as unverified (U3). Start only after PR-1..PR-3 are merged.

---

## Parallel Execution Map

PR-1 and PR-2 are independent and can be developed in parallel (separate branches, both touch `values.yaml`: rebase the second). PR-3 can be developed in parallel but merges after them. PR-4/PR-5 are sequential after PR-3.

## Questions that gate execution

See `design.md`, "Open Questions" Q1-Q7 (table with recommendations). Q1 gates PR-4; Q2-Q5 shape PR-3; Q6 shapes PR-1's docs; Q7 shapes PR-0.
