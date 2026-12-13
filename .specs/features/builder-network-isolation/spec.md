# Builder Network Isolation Specification

> Status: **Approved by the maintainer (2026-12-09), including the recommendations in the Q1-Q7 table of `design.md`.** Implementation proceeds PR by PR (see `tasks.md`); nothing beyond the docs PR is implemented yet. Related: `.specs/features/ai-frontend-builder/` (isolation model), release v1.12.0.

## Problem Statement

The AI Frontend Builder runs LLM-written code and `npm install` of model-chosen packages: untrusted code. Its network isolation is **never created by the builder or by Orbit**. It comes from the platform: the shipped manifests (Compose `internal: true` networks; Helm/Kustomize NetworkPolicies) or, on any other platform where Orbit runs (Swarm, ECS/Fargate, Nomad, Podman, plain `docker run`, Easypanel...), whatever the operator builds with that platform's own mechanism. Orbit supports any of them, and on all of them the same failure exists: **the builder can run with a false sense of isolation and nothing tells the operator.**

Known ways it happens, none visible today:

1. **The platform does not enforce what the manifest declares.** Verified on an EKS Auto Mode cluster (k8s 1.36): a pod under a `deny-all` NetworkPolicy (Ingress+Egress) still reached the internet, the cluster DNS and the database port, and no `PolicyEndpoint` was created. The chart renders, `helm install` succeeds, the builder has no isolation. The same class of failure applies elsewhere: a Compose file edited to drop `internal: true`, a Swarm network created without `--internal`, an ECS security group that is too open, a Nomad group on the wrong network mode.
2. **The operator on a non-shipped platform has no isolation at all** and no signal either way, because Orbit ships manifests only for Compose, Helm and Kustomize.
3. **Platform-specific defects on top of that.** On Kubernetes the chart's DNS rule targets `k8s-app=kube-dns` pods in `kube-system`, which do not exist on EKS Auto Mode (CoreDNS is AWS-managed, the pod resolver is a fixed IP), so once enforcement works the builder and the proxy lose DNS; and the chart accepts no `nodeSelector`, `tolerations` or `affinity` for them.

The platform-independent control is **T1, the in-builder self-test**. It runs inside the builder container and only tests reachability from there (TCP connects to destinations that must be blocked). It needs **no per-platform code**: it does not know whether the isolation comes from a NetworkPolicy, an internal network, a security group or a firewall, and it does not care. Orbit therefore **detects** missing isolation everywhere and can **refuse to run** when the operator asks. T3 and T4 are Kubernetes-only chart conveniences, kept small and independent. T2b (Landlock) is the one **active** control that also works on any Linux host, regardless of orchestrator, when the kernel supports it.

Out of scope here: why EKS Auto Mode does not enforce NetworkPolicy (AWS-side), and building isolation for platforms Orbit has no manifests for (documented, not shipped).

## Goals

- [ ] On **any** platform, an operator who enables the builder without effective network isolation is told so: `GET /dashboard/api/builder/status` reports it, the dashboard warns a superadmin, and the builder logs it. No per-platform code.
- [ ] An operator can make the builder unavailable (not just warn) when isolation is not verified, with a default that changes nothing for existing installs.
- [ ] Orbit documents, per platform, which mechanism creates the isolation, how to verify it and what the self-test will report (the platform matrix), and states plainly that Orbit creates no isolation outside the shipped manifests.
- [ ] Code steps that run agent-influenced code (typecheck, lint, build) lose TCP access on any Linux host whose kernel supports it, **without loosening** seccomp or capabilities (T2b; assessment in `t2-feasibility.md`).
- [ ] Kubernetes only: the builder's DNS egress can be pointed at a resolver IP (EKS Auto Mode case) and the builder and proxy can be scheduled on dedicated nodes, without forking the chart.
- [ ] No change weakens today's posture; with the new options unset, a default `helm template` renders identically and Compose/Kustomize/Easypanel installs behave as before.

## Verified facts (2026-12-09)

| # | Fact | Source |
| --- | --- | --- |
| F1 | NetworkPolicy is not enforced on the tested EKS Auto Mode cluster (internet, DNS, RDS port reachable under `deny-all`; no `PolicyEndpoint`). DNS-only policy: same. | Reported by Julio from a live test |
| F2 | Not an IAM issue (`AmazonEKSNetworkingPolicy` attached; NodeClass `networkPolicy: DefaultAllow`). AWS-side cause unknown (control-plane logs off). Out of scope. | Same |
| F3 | The chart's DNS rule targets `k8s-app=kube-dns` in `kube-system`; absent on Auto Mode. | Same + `networkpolicy-builder.yaml` |
| F4 | `templates/builder.yaml` and `registry-proxy.yaml` render no `nodeSelector`/`tolerations`/`affinity`. | Read in this run |
| F5 | Existing hardening to preserve: step env allowlist (`internal/builder/exec.go`, `childEnv`), non-dumpable daemon (`cmd/zeep-builder/dumpable_linux.go`), `automountServiceAccountToken: false`, `readOnlyRootFilesystem`, `drop: [ALL]`, seccomp `RuntimeDefault`, uid 1000, `npm install --ignore-scripts`, process-group kill, per-session disk limit. | Read in this run |
| F6 | `typecheck`, `lint`, `build` need no network (deps already installed); only `install` talks to the registry proxy. | `exec.go` (`argvTypecheck`, `argvLint`, `argvBuild`, `argvNpmInstall`) + measured in `t2-feasibility.md` |
| F7 | Under the chart's container flags (uid 1000, `drop ALL`, `no-new-privs`, read-only root, default seccomp) `clone(CLONE_NEWUSER\|CLONE_NEWNET)` and `unshare` fail with `EPERM`; with `seccomp=unconfined` or `CAP_SYS_ADMIN` they work. Landlock TCP restriction works under the same flags. | `t2-feasibility.md` (local Docker, **not** the EKS node kernel) |
| F8 | Target cluster (reported, not measured here): Bottlerocket `aws-k8s-1.36-standard`, kernel 6.18.62, containerd 2.2.10; `networking.k8s.aws` CRDs installed; NodeClass `networkPolicy: DefaultAllow`. | Maintainer's read-only session, summarized generically in `t2-feasibility.md` |
| F9 | Reachability patterns of default bridge, `--internal` network, `--network none` and a Compose `internal: true` topology (see Platform matrix, evidence table). | Run locally in this session |

## Platform matrix

How to read it: each cell is tagged **VERIFIED** (run in this session, evidence below), **DOCUMENTED** (follows from the platform's own documentation or from the repo's manifests, **not** tested here) or **UNKNOWN** (not determined; do not rely on it). "Expected self-test" is what T1's design (`design.md` C1) should report given the observed reachability. **T1 is not implemented**, so every "expected self-test" cell is a prediction from the classification rules, even where the reachability under it is VERIFIED. In all rows Orbit creates **no** isolation except where the repo ships the manifest (Compose, Helm, Kustomize); on the rest the operator must create it.

| Platform | Mechanism that creates the isolation | How an operator verifies it | Expected self-test | Known gaps |
| --- | --- | --- | --- | --- |
| **Docker Compose** | `internal: true` network for the builder (the shipped `docker-compose.yml` puts the builder only on `builder_internal`; the proxy bridges internal + `egress`). **VERIFIED** mechanism, on a minimal Compose file with the same topology (below). The shipped file itself was read, not run. | `docker compose run` a probe on the internal network: public IP, external name and Orbit name all fail, proxy answers. **VERIFIED.** Then `GET /dashboard/api/builder/status`. | `verified` (public canary: `ENETUNREACH`; external names and `orbit`: unresolvable; positive control to the proxy succeeds). **VERIFIED** reachability, self-test **predicted**. If the `internal: true` line is removed, the same probe reaches the internet: `failed` (**VERIFIED** reachability on the default bridge, see plain `docker run`). | Docker's embedded resolver and external-name forwarding for internal networks was not exercised beyond the probe above (external name failed to resolve, so no leak seen). Host-level published ports and extra networks added by an operator are not seen by canaries. |
| **Docker Swarm** | Overlay network created with `--internal` (or `internal: true` in a stack file) and the proxy attached to it and to an egress network. **DOCUMENTED** (Docker docs); **not tested** (the local daemon is not a swarm manager and was not initialised). | Same probe as a one-off service on the overlay network. **UNKNOWN** whether overlay internal networks behave identically to bridge ones here. | `verified` if it behaves like the internal bridge. **UNKNOWN.** | Routing mesh/published ports, and multi-node overlay behavior: **UNKNOWN**. |
| **Kubernetes** | NetworkPolicy (the shipped chart/Kustomize policies) **plus a CNI that enforces it** (for example Calico, Cilium). **DOCUMENTED** for the manifests (read in the repo). Enforcement is a property of the cluster and differs: on the EKS Auto Mode cluster reported by the maintainer it was **not** enforced (reported fact F1, not reproduced here, no cluster access in this run). | Apply a throwaway `deny-all` policy and probe from a pod (the test that found F1), or rely on T1. | `failed` on a cluster that ignores policy (public canary reachable). `verified` where enforced. Both **predicted**. | DNS rule matches nothing on EKS Auto Mode (T3). Cannot schedule on dedicated nodes (T4). DNS exfiltration channel remains. `networking.k8s.aws` CRDs: **UNKNOWN** (U3). |
| **AWS ECS / Fargate** | `awsvpc` mode: one ENI per task; isolation is the task's **security group** (egress rules) and the subnet's route table/NACLs (no NAT/IGW route). **DOCUMENTED** (AWS docs). Orbit ships no task definitions. | Probe from `aws ecs execute-command` or a one-off task in the same SG and subnet. **UNKNOWN** how an operator best does this for Fargate without exec enabled. | `verified` if the SG denies all egress except the proxy and DNS; `failed` if egress is open (default SG allows all). **Predicted.** | The proxy needs its own SG with internet egress. DNS to the VPC resolver is reachable from every task unless blocked. Whether Fargate platform-level controls add any egress path: **UNKNOWN**. |
| **Nomad** | Depends on the network mode and CNI plugin chosen for the group (bridge + CNI with firewall rules, or an isolated host network). **UNKNOWN**: Nomad itself has no built-in egress policy. | **UNKNOWN** beyond running a probe task on the same network. | `verified` only if the operator's CNI/firewall blocks it; `failed` otherwise. **Predicted.** | No Nomad-native isolation primitive documented here: operator-defined. |
| **Podman** | Podman network created `--internal` (netavark/CNI), or a pod with no network plus a proxy path. **DOCUMENTED** (Podman docs); **not tested** (Podman is not installed here). | Same probe as `podman run --network <internal net>`. **UNKNOWN** for rootless networking (pasta/slirp4netns) specifics. | `verified` if internal. **UNKNOWN** rootless. | Rootless network backends may route differently: **UNKNOWN**. |
| **Plain `docker run`** | User-defined network created with `docker network create --internal`, proxy container attached to it and to a normal network; or `--network none` with no proxy path. **VERIFIED** (below). | The probe run below, then `GET /dashboard/api/builder/status`. | Internal net + proxy: `verified`. `--network none`: positive control cannot resolve the proxy, so `unverified/control_failed` (installs cannot work either). Default `bridge` (not internal): `failed`. **VERIFIED** reachability, self-test **predicted**. | `--network none` makes the builder unusable (no proxy path): it is not a supported topology. Port publishing and `--network host` bypass isolation (`host` **DOCUMENTED**, not tested). |
| **Easypanel** | Unknown whether it honors `internal: true` networks when it runs a Compose app, and `easypanel.json` does not define the builder services. **UNKNOWN** (already stated in the existing docs; unchanged). | **UNKNOWN**. Use T1: that is exactly the case it is for. | `failed` if the builder is on a default network. Otherwise **UNKNOWN**. | The builder is not shipped for Easypanel. |

**Evidence for the VERIFIED cells** (local Docker 29.8.2 on OrbStack, Linux VM, 2026-12-09; probe = a Node script doing TCP `connect` only, with the planned classification: `connect` OK = REACHABLE; `ENETUNREACH`/`ECONNREFUSED`/timeout after resolution = blocked; DNS error = unresolvable; no data sent):

| Run | Public `1.1.1.1:443` | External name `example.com:443` | `orbit` name | Proxy `:4873` (positive control) |
| --- | --- | --- | --- | --- |
| Default `bridge` network (not internal) | REACHABLE | REACHABLE | n/a | n/a |
| `docker network create --internal` + a proxy container on it | blocked (`ENETUNREACH`) | unresolvable | n/a | REACHABLE |
| `--network none` | blocked (`ENETUNREACH`) | unresolvable | n/a | unresolvable |
| Compose file with the same topology as the shipped one: builder only on a `internal: true` network; `proxy` on that network + an egress network; `orbit` on other networks | blocked (`ENETUNREACH`) | unresolvable | unresolvable | REACHABLE |

What this proves: the reachability pattern T1 relies on exists on Docker/Compose. What it does not prove: that T1 reports it (T1 is unwritten), that the repo's real `docker-compose.yml` has no bypass, or anything on other platforms. The compose file and probe were run from the session scratchpad and are not committed.

## Not verified (must be validated with evidence before depending on it)

| ID | Item | How it will be validated |
| --- | --- | --- |
| U1 | `clone(CLONE_NEWUSER\|CLONE_NEWNET)` for uid 1000 under Kubernetes `RuntimeDefault` on the target EKS Auto Mode nodes. | **RESOLVED (VERIFIED on the dev cluster)**: refused with `Operation not permitted`, and `user.max_user_namespaces` is 0 on the nodes, so the empty-network-namespace design is impossible there regardless of seccomp. Other clusters/kernels were not measured; `cluster-probe-pod.yaml` reproduces it. |
| U2 | Whether Landlock network rules work on the target nodes. | **RESOLVED (VERIFIED on the dev cluster)**: Landlock ABI version 7 from a pod with the chart's securityContext (network rules need 4 or newer). Still to confirm on any other platform where T2b would be used; T2b stays default-off, TCP only. |
| U3 | Whether the `networking.k8s.aws` policies (ApplicationNetworkPolicy / ClusterNetworkPolicy) are enforced when standard NetworkPolicy is not. Reported: their CRDs **are installed**; installed does not mean enforced. | Needs a cluster test; documented as unverified. |
| U5 | What NodeClass `networkPolicy: DefaultAllow` means exactly in EKS Auto Mode. | DOCUMENTED-NEEDED: read the AWS docs; assert nothing until then. |
| U6 | Behavior of Swarm, ECS/Fargate, Nomad, Podman and Easypanel (platform matrix cells marked DOCUMENTED/UNKNOWN). | A probe on each platform; only the maintainers who run them can supply it. T1 exists so operators there get the answer without per-platform code. |
| U4 | Semantics of an `ipBlock` that matches a Service ClusterIP (the EKS resolver IP) on each CNI: policies may be evaluated before or after Service DNAT. | Needs a cluster whose CNI enforces policy (kind + Calico/Cilium for a second opinion). Documented as unverified until then. |

## Out of Scope

| Feature | Reason |
| --- | --- |
| Fixing why EKS Auto Mode does not enforce NetworkPolicy | AWS-side; not in this repo. |
| Per-session uid, chroot or namespaces between sessions | Known residual risk (shared uid and `/work` volume). Stays documented in "Isolation model". Separate spec. |
| Closing the DNS exfiltration channel | Stays documented. Only a DNS-aware policy (Cilium `toFQDNs`, CoreDNS policy) or a no-DNS design closes it. T3 widens how DNS is allowed; it does not narrow it. |
| Per-step pods/Jobs for code steps | Strong but large and orchestrator-specific (the original spec rejected per-session containers). Listed as an option in `t2-feasibility.md`. |
| Mounting `docker.sock`; loosening seccomp, capabilities, `readOnlyRootFilesystem`, `runAsNonRoot` or the env scrub | Forbidden without an explicit human decision. |
| Release, tags, version bump | Not part of this work (project rule: betas only until Julio authorizes). |

---

## User Stories

### P1: Network-isolation self-test (T1) ⭐ MVP - platform-independent

**User Story**: As a superadmin on any platform, I want Orbit to tell me when the builder can reach things it must not reach, so that I do not enable an unisolated code-execution service believing it is isolated.

**Platform independence**: the check runs inside the builder container and tests only reachability from there. It contains no Kubernetes, Compose, Swarm or cloud code and calls no orchestrator API. The only per-platform input is configuration (canary addresses, and for the `orbit` canary the Orbit address, which the shipped manifests inject).

**Acceptance Criteria**:

1. WHEN the builder starts THEN it SHALL run the canary checks once, before it reports isolation `verified`, and then repeat them every `BUILDER_NETWORK_CHECK_INTERVAL` (default 5m, minimum 30s). A result older than 2 intervals SHALL be reported as `unverified` (stale).
2. WHEN any canary TCP connection succeeds THEN the state SHALL be `failed`, a warn-level log line SHALL name the canary id (`public`, `orbit`, `extra-N`; not the address), and `GET /v1/health` SHALL carry it.
3. WHEN no canary connects AND the positive control (TCP connect to the registry proxy, `BUILDER_NPM_REGISTRY` host) succeeds AND at least one canary got a definitive negative (refused, unreachable, or filtered/timeout after a resolved address; an unresolvable name is not tested and does not count, issue #156) THEN the state SHALL be `verified`.
4. WHEN the checks cannot be run or are inconclusive (no canary configured, positive control fails, local errors such as fd exhaustion) THEN the state SHALL be `unverified` with a reason code.
5. WHEN `BUILDER_REQUIRE_NETWORK_ISOLATION` (Orbit env; Helm `builder.requireNetworkIsolation`) is truthy AND the state is not `verified` THEN `GET /dashboard/api/builder/status` SHALL answer `available:false` with `reason` `network_isolation_failed` or `network_isolation_unverified`, and session creation SHALL be refused with the same reason.
6. WHEN the option is unset or false THEN availability SHALL NOT change; the status SHALL still carry `network_isolation` so the dashboard can warn a superadmin.
7. WHEN the builder image is older and `/v1/health` carries no isolation field THEN Orbit SHALL treat it as `unverified`.
8. The checks SHALL send no data, need no credentials, close each connection immediately, use a 3 s timeout, run in parallel, and never use `http`/TLS handshakes.
9. The status body SHALL expose only the state and a reason code, never a host, port or canary address.

**Independent Test**: In Compose (internal network) the state is `verified`. In a Kubernetes namespace without an enforcing CNI the state is `failed` (public canary reachable). With the option on, `available:false`.

---

### P1: Documentation: Orbit detects isolation, it does not create it (docs)

**User Story**: As an operator on any platform, I want the docs to say what creates the isolation, so that I do not assume Orbit provides it.

**Acceptance Criteria**:

1. `docs/en/ai-frontend-builder.md` ("Isolation model" and "Deployment caveats") and its twin `docs/pt-BR/ai-frontend-builder.md` SHALL state plainly that Orbit **does not create network isolation outside the shipped Helm, Kustomize and Compose manifests**; it only **detects** it (T1).
2. They SHALL state that `verified` means only "the configured canaries were unreachable at the last check", not that the builder can reach nothing else, and that a compromised builder could misreport.
3. They SHALL tell operators on other platforms to create the isolation with that platform's own mechanism and then rely on `GET /dashboard/api/builder/status` (and `BUILDER_REQUIRE_NETWORK_ISOLATION` if they want a hard gate).
4. They SHALL carry the platform matrix with the VERIFIED/DOCUMENTED/UNKNOWN tags kept as is (no promotion without a new test), the "NetworkPolicy needs a CNI that enforces it" limitation with the new detection, the EKS Auto Mode case and the resolver-IP tip.
5. No secrets, real hosts, cluster or customer data: generic examples only.

---

### P1: Configurable DNS in the NetworkPolicies (T3) - Kubernetes only

**User Story**: As an operator on EKS Auto Mode, I want to allow my cluster's resolver IP in the builder policies, so that the builder and the proxy keep DNS when the cluster does enforce policy.

**Acceptance Criteria**:

1. WHEN `builder.networkPolicy.dns.cidrs` is empty (default) THEN the render SHALL be byte-identical to today's.
2. WHEN it lists CIDRs THEN both policies (builder and registry proxy) SHALL get one `ipBlock` peer per CIDR on port 53 UDP and TCP, **in addition to** the existing `kube-dns` selector peer.
3. A malformed CIDR SHALL fail `helm template` with a clear message.
4. `values.yaml` and the docs SHALL explain how to find the resolver IP and the ClusterIP caveat (U4).

---

### P1: Scheduling for builder and registry proxy (T4) - Kubernetes only

**User Story**: As an operator, I want to place the builder and the proxy on dedicated nodes, so that I can give them their own security group and taints.

**Acceptance Criteria**:

1. WHEN the new values are empty (default) THEN the render SHALL be byte-identical to today's.
2. `builder.nodeSelector|tolerations|affinity|priorityClassName` and `builder.registryProxy.nodeSelector|tolerations|affinity|priorityClassName` SHALL render into the respective pod specs, following the existing top-level pattern (`with`/`toYaml`).
3. Docs SHALL warn that the builder PVC is `ReadWriteOnce`: a node pool pinned to other zones than the volume leaves the pod `Pending`.

---

### P2: Code steps without network (T2, conditional) - any Linux host

**User Story**: As a superadmin, I want typecheck, lint and build to run with no TCP access, so that code the agent can influence cannot call out even when the platform network is open (or its isolation was never created).

**Why it matters more now**: Landlock (T2b) is the only **active** control in this feature that works on any Linux host with kernel >= 6.7 and Landlock enabled, whichever orchestrator runs the builder (Compose, Swarm, ECS, Nomad, Podman, plain Docker, Kubernetes). It does not depend on a CNI, a security group or an internal network. Its limits stay: TCP only (UDP and DNS stay open), kernel/LSM-dependent, and projects that fetch at build time break.

**Status**: `t2-feasibility.md` concludes that the literal approach (empty network namespace) **cannot** be done without loosening seccomp or adding a capability, so it is **not planned**. The alternative, Landlock TCP restriction (no loosening; partial: TCP only, kernel-dependent), was **approved by the maintainer after the dev-cluster probe (Landlock ABI 7) and is implemented in PR-4**, default off. Acceptance criteria:

1. `BUILDER_OFFLINE_STEPS=auto|on|off`, default `off` (no change for existing installs). `auto`: use it when the kernel supports it, else log once and continue unrestricted. `on`: when unsupported, the three steps fail with a clear error and the state is reported to Orbit.
2. `install` is never restricted (it must reach the registry proxy). Preview, commit and snapshot flows are unchanged.
3. The restriction is applied to the step's process tree before the step's code runs and cannot be lifted by it.
4. The builder reports `offline_steps` (`active|unavailable|off`) in `/v1/health`; the status contract of T1 can require it in a later iteration.

---

### P3: Alternative policies (T5, optional)

Evaluate Cilium/Calico and `networking.k8s.aws` templates. Deliver only what can be tested; otherwise document as unverified (U3). Starts only after T1, T3 and T4 are closed.

---

## Edge cases

| Situation | Expected |
| --- | --- |
| Operator on Compose, `internal: true` network | `verified` (public canary unreachable; positive control to the proxy works). No env change needed. |
| No internet at all on the cluster (public canary is dead for unrelated reasons) | The `orbit` canary is the reliable one (always alive). If it is unresolvable and the public one is just a timeout, the state is `verified` only because the positive control works; document that the public canary alone proves little. |
| Operator intentionally allows a canary destination | They can clear or replace the canary list (`BUILDER_CANARY_PUBLIC_ADDR=""`, extras). Empty everywhere: `unverified`. |
| A Postgres extra canary | A bare TCP connect with no startup packet; Postgres logs "incomplete startup packet". Documented as expected noise. |
| Isolation flips to `failed` while sessions run | New sessions blocked when required; running turns are an open question (see design, Q3). |
| Corporate egress scanners alert on 1.1.1.1:443 | The public canary is configurable; documented. |
