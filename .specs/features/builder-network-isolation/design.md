# Builder Network Isolation Design

**Spec**: `.specs/features/builder-network-isolation/spec.md`
**Feasibility**: `.specs/features/builder-network-isolation/t2-feasibility.md`
**Status**: Approved (2026-12-09), with the recommendations of the Open Questions table. Implementation in progress per `tasks.md`.

## Architecture Overview

```
builder pod ──(canary TCP connects)──> public addr | Orbit Service | extras      expected: all fail
     │ └─(positive control)──────────> registry proxy                              expected: succeeds
     └── GET /v1/health (signed) ──> Orbit ──> availability() ──> GET /api/builder/status
                                                   └─ BUILDER_REQUIRE_NETWORK_ISOLATION gates `available`
```

**Platform independence (the point of T1).** The prober uses only `net.Dialer` from inside the builder container. It has no Kubernetes, Compose, Swarm, ECS, Nomad or Podman code, calls no orchestrator API and needs no per-platform branch. It does not know what creates the isolation (NetworkPolicy, internal network, security group, firewall); it only observes whether the configured destinations answer. Per-platform differences live in **configuration and docs** (canary addresses; the platform matrix in `spec.md`), not in code. Orbit creates no isolation outside the shipped Helm/Kustomize/Compose manifests; this feature only detects it.

Why the check lives **in the builder**, not in Orbit: isolation is a property of the builder pod's network. Orbit's own pods have different reach (Postgres, internet), so an Orbit-side probe would measure the wrong vantage point. The builder daemon shares the pod network namespace with its build steps, so a connect from the daemon is exactly what a step could do. The decision (what to do about it) lives in Orbit, next to the other availability gates, because Orbit owns `available`/`reason` and the dashboard contract.

## Components

### C1 — Canary prober (`internal/builder/netcheck.go`, new)

- `type NetChecker` with an injected dialer (`func(ctx, network, addr) (net.Conn, error)`) for tests, a clock, and the config below. Runs in a goroutine started from `cmd/zeep-builder/main.go`; first run happens synchronously-before-ready is **not** required (the status stays `unverified` until the first result), so startup is never blocked by a slow check.
- Canaries (all optional, all `host:port`):

| Canary id | Env (builder) | Default | Purpose |
| --- | --- | --- | --- |
| `public` | `BUILDER_CANARY_PUBLIC_ADDR` | `1.1.1.1:443` | Internet egress. Set to empty to disable. |
| `orbit` | `BUILDER_CANARY_ORBIT_ADDR` | empty (off) | The Orbit Service. The chart injects `<release>-zeep-orbit:<service.port>`. Always alive, so it is the reliable negative. |
| `extra-N` | `BUILDER_CANARY_EXTRA_ADDRS` | empty | Comma list, e.g. an operator Postgres. Bare TCP connect, no bytes sent. |

- Other env: `BUILDER_NETWORK_CHECK_INTERVAL` (default `5m`, min `30s`), per-attempt timeout fixed at 3 s (constant, not a setting).
- Classification per canary: `reachable` (connect OK) | `blocked` (ECONNREFUSED, ENETUNREACH, EHOSTUNREACH, EACCES/EPERM, or timeout **after** the name resolved) | `unresolvable` (DNS error) | `error` (local: EMFILE, ENOBUFS, context cancel by shutdown). `unresolvable` is **not** a definitive negative (nor a failure): from inside the container a wrong canary name and isolation give the same DNS answer (Docker internal network: SERVFAIL for both, measured 2026-12-10, Docker 29.8.2), so counting it let a mistyped canary never fail (issue #156). A change in the set of unresolved canaries is logged at warn, by id. `error` is not a definitive negative either.
- Positive control: TCP connect to the host:port of `BUILDER_NPM_REGISTRY`. If it fails, the environment is broken (everything blocked, or the proxy is down): state `unverified`, reason `control_failed`. This is what separates "isolated" from "no network at all".
- Resolution uses `net.Dialer` with `Resolver` default; names are resolved once per attempt; for a name with several A records every address is tried, so one blocked and one open address is `reachable`.
- Result struct: `State` (`verified|unverified|failed`), `Reason` (`""|no_canary|control_failed|stale|inconclusive|reachable`), `CheckedAt`, `FailedCanaries []string` (ids only). Stored behind a mutex; read by the health handler. No goroutine leaks: the loop stops on `ctx.Done()`.
- Logging: failure logs canary **ids** only (the address list can name internal hosts), at warn on transition and at most once per interval. State transitions are logged at info.

### C2 — Health contract (`internal/builder/server.go`, `internal/agent/sandbox`)

`HealthResponse` gains optional, additive fields (older Orbit ignores them, newer Orbit treats absence as `unverified`):

```json
{
  "active": 0, "capacity": 4, "version": "...",
  "network_isolation": { "state": "verified|unverified|failed", "reason": "", "checked_at": "RFC3339" }
}
```

`sandbox.Health` gains `NetworkIsolation` (state, reason, checked_at). `GET /v1/health` stays signed (no new unauthenticated surface); `/healthz` is untouched.

### C3 — Availability gate (`internal/dashboard/builder_handlers.go`)

`BuilderStatus` gains:

```json
{ "available": true, "reason": "", "network_isolation": "verified|unverified|failed" }
```

- `network_isolation` is filled whenever the builder answered health; when the builder is unreachable it is `unverified`.
- New reasons: `network_isolation_unverified`, `network_isolation_failed`. Evaluated **last**, after `builder_unreachable` (it needs a health answer). Only when `BUILDER_REQUIRE_NETWORK_ISOLATION` is true on Orbit.
- The same gate runs in session creation so a stale UI cannot bypass it. The status body never carries hosts, ports or canary ids (the route is readable by any authenticated user).
- Orbit env: `BUILDER_REQUIRE_NETWORK_ISOLATION` parsed with `strconv.ParseBool`; invalid value fails startup with a clear message (name only, per the repo's no-echo rule). Read where `BUILDER_URL` is read (`internal/dashboard/builder_runtime.go`); wired through `server.go` options like the existing builder options.

### C4 — Dashboard UI

- Superadmin: a warning banner in the builder settings/status area when `network_isolation` is `failed` or `unverified` (text: isolation is not confirmed; link to docs). Banner when `available:false` with the new reasons, with the same text.
- Non-superadmin users only see the existing "unavailable" state, with the new reasons mapped to a neutral message. All strings through `t()` in `en.json` and `pt-BR.json` (AGENTS.md §5). Mutation/query hooks follow the existing `api.ts` patterns.

### C5 — Wiring per shipped manifest, and for every other platform

**Other platforms (no manifest shipped)**: the operator sets, on the builder container, `BUILDER_CANARY_ORBIT_ADDR` (the address Orbit answers on, as seen from the builder's network), optionally `BUILDER_CANARY_PUBLIC_ADDR` and `BUILDER_CANARY_EXTRA_ADDRS`, and on Orbit `BUILDER_REQUIRE_NETWORK_ISOLATION`. They create the isolation with the platform's own mechanism (see the platform matrix) and read `GET /dashboard/api/builder/status`. The docs carry one generic env-var recipe for these platforms, not one per platform. With nothing set, the defaults still run (public canary + positive control).

**Shipped manifests**:

- Chart (Kubernetes only): `builder.requireNetworkIsolation` (default `false`) -> `BUILDER_REQUIRE_NETWORK_ISOLATION` on the Orbit Deployment, rendered **only when true** (default render unchanged). Builder Deployment gets `BUILDER_CANARY_ORBIT_ADDR` set to `<fullname>:<service.port>` **only when builder.enabled** (this is a render change inside the already-opt-in builder, acceptable; no change when the builder is off). Optional values `builder.networkCheck.publicAddr|extraAddrs|interval`, rendered only when set.
- Kustomize `k8s/builder`: add the same env with parity; document that `BUILDER_CANARY_ORBIT_ADDR` must match the Orbit Service name.
- Compose: no canary for `orbit` (the Orbit service is not on the builder network, so the name does not resolve, which is the isolation working). Defaults suffice: public canary + positive control. `easypanel.json`: untouched (isolation unverified there, per the original spec).

### C6 — Offline code steps (T2b, **conditional on human decision**)

Only if approved after `t2-feasibility.md`. Landlock TCP restriction, not network namespaces.

- New `BUILDER_OFFLINE_STEPS=auto|on|off`, default `off`. Parsed in `cmd/zeep-builder/main.go` (same validation style as `BUILDER_MAX_ACTIVE_SESSIONS`).
- Kernel probe at start: `landlock_create_ruleset(NULL, 0, LANDLOCK_CREATE_RULESET_VERSION)`; supported iff ABI >= 4. Then a **loopback self-test**: the daemon opens an ephemeral loopback listener, runs the helper (below) against it, and requires `EACCES`. Result is `active` (self-test passed), `unavailable` (probe failed or self-test did not block) or `off`. Logged once at start with the reason.
- Mechanism: Go cannot run code between `fork` and `exec`, so the steps `typecheck`, `lint` and `build` are exec'd through a **helper entry** of the same binary (`zeep-builder sandbox-exec -- <argv>`, found via `/proc/self/exe`; the dispatch happens before `loadConfig` so it never reads `BUILDER_SHARED_SECRET`). The helper sets `PR_SET_NO_NEW_PRIVS`, builds a ruleset with `handled_access_net = BIND_TCP | CONNECT_TCP` and **no rules**, calls `landlock_restrict_self`, then `execve`s the real argv. The ruleset is inherited by every descendant and cannot be removed by it.
- Integration point: `Executor.runOnce` in `internal/builder/exec.go`. `exec.go` builds `bin, args`; for the three steps, when mode resolves to active, `bin = /proc/self/exe`, `args = ["sandbox-exec", "--", realBin, realArgs...]`. `StepInstall` and the npm-install fallback path never go through the helper. The child env (`childEnv`) is unchanged and does not contain the secret, so the helper process holds no secret either. `Setpgid`, process-group kill and disk watcher are unchanged.
- `on` + unavailable: the three steps return a typed `OpError` (new `ErrOfflineUnavailable`) mapped to a clear step failure; `GET /v1/health` reports `offline_steps: unavailable`. `auto` + unavailable: one warn log, steps run as today, health reports `unavailable`.
- What it does **not** do (must stay documented): UDP (including DNS to the resolver), ICMP and Unix sockets are not covered by TCP rules. With the pod network open, a step can still send UDP datagrams (the same DNS channel already documented). It is defense in depth for TCP, not a replacement for NetworkPolicy or for T1.
- Compatibility risk: a project whose `lint` or `build` fetches from the network at step time (for example a Vite plugin that downloads a font) breaks with `EACCES` where it worked before. With `--ignore-scripts` install-time downloads already fail; build-time ones are the new surface. Hence default `off`.

### C7 — T3 DNS, Kubernetes only (`charts/zeep-orbit/templates/networkpolicy-builder.yaml`)

```yaml
networkPolicy:
  enabled: true
  dns:
    # Extra DNS destinations (CIDRs of the cluster resolver). Empty = only the
    # kube-dns pod selector below. EKS Auto Mode: the pod resolver is a fixed IP.
    cidrs: []
```

Both policies get, after the existing selector peer, `{{- range .Values.builder.networkPolicy.dns.cidrs }} - ipBlock: {cidr: {{ . | quote }}}`. In the same `to:` list as the selector peer (one egress rule, several peers, ports 53 UDP/TCP). Validation: a small named template `zeep-orbit.cidr` that fails on anything not matching `^[0-9a-fA-F:.]+/[0-9]{1,3}$` (Helm has no CIDR parser; this catches typos, not every invalid prefix). The `to:` entries must never include the `except` ranges of the proxy's internet rule, so a resolver in `10.0.0.0/8` is allowed by its own `ipBlock`, which is a separate peer.

How to find the resolver IP (goes into `values.yaml` and docs): run `kubectl run dns-probe -n <builder namespace> --rm -it --restart=Never --image=busybox:1.36 -- cat /etc/resolv.conf` and use the `nameserver` line, with `/32`. On EKS Auto Mode this is the managed resolver (example `172.20.0.10`; the value follows the cluster's service CIDR, so read it, do not assume).

Kustomize parity: `k8s/builder/networkpolicy.yaml` gets a commented example peer (Kustomize has no values; operators patch).

U4 applies: whether an `ipBlock` matches a ClusterIP depends on CNI evaluation order. The chart documents it; it cannot be verified on the cluster that does not enforce policy.

### C8 — T4 scheduling, Kubernetes only

New values, all empty by default, rendered with the same `with` pattern as `deployment.yaml` (lines 102-115):

```yaml
builder:
  nodeSelector: {}
  tolerations: []
  affinity: {}
  priorityClassName: ""
  registryProxy:
    nodeSelector: {}
    tolerations: []
    affinity: {}
    priorityClassName: ""
```

`priorityClassName`: included, because a builder starved by a lower-priority neighbor looks like a failure and a high-priority builder can evict app pods; it is a one-line optional passthrough, rendered only when set. Not a new default.

Docs note: dedicated nodes with their own security group are the only control in this feature that does not depend on the CNI enforcing NetworkPolicy. On EKS Auto Mode that is a NodeClass (`securityGroupSelectorTerms`) plus a NodePool with a taint and a matching toleration. The PVC is `ReadWriteOnce` and zonal: pin the node pool to the volume's zone.

## Data Models

None in Postgres. All state is the in-memory result of the last check inside the builder (single replica, no cross-replica consistency issue; the AGENTS.md rule against in-memory state concerns state a later request depends on across replicas, and Orbit reads the builder's own health each time).

## Error Handling

- Invalid `BUILDER_NETWORK_CHECK_INTERVAL`, `BUILDER_CANARY_*`, `BUILDER_OFFLINE_STEPS`, `BUILDER_REQUIRE_NETWORK_ISOLATION`: startup error naming the variable, never echoing the value.
- API error strings are English; localization in the frontend only (AGENTS.md §4). The `reason` values are codes.
- Health/prober errors are logged server-side; the status response carries fixed reasons only.

## Security Notes

- The checks send no payload and use no credentials. They add outbound attempts that a SOC may flag; the public canary is configurable and documented.
- The state is reported by the component under suspicion. A fully compromised builder could lie, but then the shared secret and the pod are already lost; this feature detects **misconfiguration**, not a compromised builder. Say so in the docs.
- `verified` means "none of the configured canaries was reachable at the last check", not "the builder cannot reach anything else". The docs must not oversell it (hostile-network claims stay limited to what NetworkPolicy/Compose provide).
- Never log hosts/ports of canaries; never expose them in the API.

## Tech Decisions

| Decision | Choice | Rationale |
| --- | --- | --- |
| Where the probe runs | In the builder | Same network namespace as the steps. |
| Where the policy decision lives | Orbit `availability()` | Owns the contract; builder stays a tool executor. |
| `reason` for failed vs unverified | Two codes | `failed` is certain (something was reachable); `unverified` is "could not prove". Different operator actions. |
| Default of the require option | Off | Compose users and existing Helm installs must not break; Compose is isolated by `internal: true` but the check could be inconclusive on odd setups. |
| T2 mechanism | Landlock, not netns | Netns needs loosened seccomp or `CAP_SYS_ADMIN` (see feasibility). Landlock needs neither. |
| New dependencies | None | Raw syscalls via `syscall`/`golang.org/x/sys` only if already in `go.mod` (check at implementation; otherwise `syscall` is enough, as the probe showed). |

## Test Plan (applies when implementing)

- **Go unit (no DB)**: `netcheck_test.go` with a fake dialer: all blocked + control ok -> `verified`; one reachable -> `failed` with ids only; control failed -> `unverified/control_failed`; only `error` classes -> `unverified/inconclusive`; no canaries -> `unverified/no_canary`; stale -> `unverified/stale`; interval clamp; goroutine stops on cancel; log output contains no address. Health JSON round-trip. `loadConfig` tests for each new env var (valid, invalid, no value echoed).
- **Go integration (existing DB pattern)**: `availability()` with a fake sandbox: option off -> unchanged; option on + each state -> reasons; missing field -> `unverified`; status body has no host. Session create refused with the reason.
- **Frontend**: vitest for the banner and the reason mapping; `tsc -b`, `npm run build`, JSON validation of both locale files.
- **Chart**: `helm lint` and `helm template` for: defaults (diff against the saved pre-change render must be empty, builder off **and** builder on), `dns.cidrs` set, bad CIDR (expect failure), scheduling values set on both components, `requireNetworkIsolation=true`. Save "before" renders from `origin/develop` first (this run already saved them: `render-default-before.yaml`, `render-builder-before.yaml` in the session scratchpad; regenerate at implementation time).
- **Kustomize**: `kubectl kustomize k8s/builder` builds.
- **T2b (if approved)**: unit tests for mode resolution and argv wrapping (install never wrapped); a Linux-only integration test that runs the helper against a loopback listener and expects `EACCES`, skipped when Landlock is unsupported; manual run on the real builder image with the chart's securityContext (the procedure in `t2-feasibility.md`).
- Gates per AGENTS.md §3: `go build ./...`, `go test -p 1 -parallel 4 ./...`, `go vet ./...`, `gofmt -l`, frontend triple, i18n JSON check.

## Documentation (EN and pt-BR, same change)

- `docs/en/ai-frontend-builder.md` and `docs/pt-BR/ai-frontend-builder.md`:
  - **Isolation model**: state plainly that Orbit **does not create** network isolation outside the shipped Helm/Kustomize/Compose manifests and only **detects** it; `verified` means only "the configured canaries were unreachable at the last check" (not "the builder reaches nothing else"; a compromised builder could misreport); operators on other platforms create the isolation with that platform's mechanism and then rely on `GET /dashboard/api/builder/status` (and the require option for a hard gate). Also record that netns for code steps is not possible under `RuntimeDefault` + `drop ALL`, and the Landlock option with its limits.
  - **Deployment caveats**: the platform matrix with VERIFIED/DOCUMENTED/UNKNOWN tags preserved; "NetworkPolicy needs a CNI that enforces it", now with the detection; the EKS Auto Mode case and the resolver-IP tip (Kubernetes section); dedicated nodes with a security group (Kubernetes section); one generic env-var recipe for platforms with no shipped manifest; the existing Easypanel/Swarm "unverified" bullet updated to point at the matrix and T1.
  - Environment variable tables (Orbit: `BUILDER_REQUIRE_NETWORK_ISOLATION`; builder: canaries, interval, offline steps).
- `README.md` config table row for the new Orbit env var; mirror in `i18n/README.pt-BR.md`, `README.pt-PT.md`, `README.es.md` (AGENTS.md §6).
- `CHANGELOG.md` entry under `## [Unreleased]` in each PR.
- `charts/zeep-orbit/values.yaml` comments (builder block header says "needs a CNI that enforces them": add the detection and the EKS note).
- No secrets, real hosts or customer data anywhere: examples use `registry.example`, documentation ranges and the public, generic `1.1.1.1`/`172.20.0.10` values only.

## Risks and Concerns

| Risk | Mitigation |
| --- | --- |
| False `failed` because an operator deliberately allows a canary destination | Canaries are configurable; documented. |
| False `verified` when the public canary is dead for unrelated reasons | `orbit` canary (always alive) plus positive control; docs say `verified` is evidence, not proof. |
| Status reveals the security posture to every authenticated user | Only a coarse state is exposed; open question Q4 on whether non-superadmins should see it at all. |
| Probe noise (Postgres "incomplete startup packet", SOC alerts) | Documented; extras are opt-in. |
| Landlock breaking builds that fetch at build time | Default off; `auto` falls back silently only when unsupported, not when blocked. |
| Chart PRs conflict textually (both touch `builder.yaml`, `values.yaml`) | Merge order T3 -> T4 -> T1 -> T2b; each rebased on develop. |

## Open Questions (need a human decision)

Re-evaluated for the platform-independent scope. Numbering kept.

| # | Question | Why it matters (platform-agnostic view) | Recommendation |
| --- | --- | --- | --- |
| Q1 | Approve Landlock TCP-only (T2b) as the replacement for the netns design? | It is now the **only active control that works on any Linux host** (kernel >= 6.7, Landlock enabled) whatever the orchestrator, so on platforms where the operator builds no isolation it is the only thing standing between a build step and the network. Limits stay: TCP only (UDP and DNS open), kernel/LSM-dependent, breaks projects that fetch at build time. Netns is excluded (needs loosened seccomp or `CAP_SYS_ADMIN`). | **Yes, as default-`off` defense in depth**, after the cluster probe confirms Landlock on the target nodes (kernel 6.18 there makes it plausible, LSM list unknown). Do not present it as isolation, and do not let it replace T1. |
| Q2 | Should `BUILDER_REQUIRE_NETWORK_ISOLATION` default to `true` (Helm, shipped Compose) in a future major? | With T1 on every platform, a safe default would turn "silent false isolation" into "visibly unavailable". But it breaks installs where canaries are inconclusive or blocked by design (Easypanel, odd networks, no internet for the public canary). | Keep **off** now. Revisit after T1 has real-world results on Compose and Kubernetes; if changed, flip only for the shipped manifests, never in code. |
| Q3 | When isolation flips to `failed` mid-turn, stop the turn or only block new work? | A flip may be a transient misconfiguration; killing a turn loses user work and the builder cannot prove the flip was exploited. | Block new sessions and new turns only; never kill a running turn; log and warn. |
| Q4 | May non-superadmin users see `network_isolation`? | The route is open to any authenticated user; the state reveals security posture (low sensitivity, no hosts). Users still need to know why the builder is unavailable. | Expose a coarse `available/reason` to all; show the detailed banner and the state to superadmins only. |
| Q5 | Is `1.1.1.1:443` an acceptable default public canary? | Third-party destination; SOCs may alert; air-gapped installs have no internet, which makes the canary uninformative (the `orbit` canary and positive control still work). | Keep it as the default for the signal it gives, document how to change or empty it, and say that the `orbit` canary is the reliable one. |
| Q6 | T3 (Kubernetes only): ship `ipBlock` DNS peers with the ClusterIP semantic documented as unverified (U4), or require a test on an enforcing CNI first? | It cannot be tested on the cluster that motivated it (no enforcement); wrong semantics would silently drop DNS once enforcement exists. | Ship, default empty, with the caveat documented; add a kind + Calico/Cilium check as a validation task before calling it done. |
| Q7 | Ship the platform matrix with untested platforms (Swarm, ECS/Fargate, Nomad, Podman, Easypanel) tagged DOCUMENTED/UNKNOWN, or only the verified ones? | Omitting them looks like Orbit supports only what it tested; listing them untagged would invent behavior. | Ship all rows with their tags exactly as is; promote a cell only when a maintainer on that platform runs the probe (U6). |
