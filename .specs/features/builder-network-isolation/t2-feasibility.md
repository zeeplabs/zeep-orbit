# T2 Feasibility: Code Steps Without Network

**Date**: 2026-12-09. **Decision needed from a human.** Nothing was implemented.

## Question

Can `typecheck`, `lint` and `build` run in a network namespace with no interfaces (keeping `install` on the network, only to the registry proxy) while keeping the chart's container security context: seccomp `RuntimeDefault`, `capabilities.drop: [ALL]`, `allowPrivilegeEscalation: false`, uid 1000, `readOnlyRootFilesystem`?

## Answer

**No, not without loosening.** An empty network namespace needs `unshare`/`clone` with `CLONE_NEWNET`; unprivileged use goes through `CLONE_NEWUSER`. The default seccomp profile blocks both. It works only with `seccomp=unconfined` (or a custom profile) or with `CAP_SYS_ADMIN`; both are explicitly forbidden without a human decision. This matches the "if only feasible by loosening" branch of the task: **no implementation is planned for the netns approach.**

**An alternative that does not loosen anything works locally**: Landlock TCP restriction (kernel feature, no capability, syscalls allowed by the default seccomp profile). It is partial (TCP only) and kernel-dependent, and its availability on the EKS Auto Mode node kernel is **unverified**. It is proposed as T2b for a human decision (design C6).

## Target cluster facts (measured by the maintainer on an EKS Auto Mode dev cluster)

Read-only `kubectl` queries plus one throwaway pod (`cluster-probe-pod.yaml` in this folder, run with the chart's container securityContext and deleted afterwards). No cluster names, node names, instance ids, regions or addresses are recorded here on purpose.

| Item | Value | Status |
| --- | --- | --- |
| Node kernel | 6.18.62 (all nodes) | Reported. Above the Landlock TCP-rules minimum (6.7), so the version does not rule T2b out. |
| Node OS image | Bottlerocket, EKS Auto `aws-k8s-1.36-standard`, releases 2026.11.18 and 2026.12.3 | Reported |
| Container runtime / kubelet / arch | containerd 2.2.10 / v1.36.5 / amd64 | Reported |
| Landlock on those nodes | **VERIFIED: ABI version 7** (`landlock_create_ruleset(NULL, 0, VERSION)` from a pod with the chart's securityContext returned 7; network rules need ABI 4 or newer) | Measured. `/sys/kernel/security/lsm` is not readable inside the container, so the LSM list itself was not read; the syscall result makes it unnecessary |
| `clone(CLONE_NEWUSER\|CLONE_NEWNET)` / `unshare` under the chart's securityContext | **VERIFIED: fails with `Operation not permitted`** | Measured. The pod also reports `Seccomp: 2`, `NoNewPrivs: 1`, `CapEff: 0` (the securityContext applied) |
| `user.max_user_namespaces` on the nodes | **VERIFIED: 0** | Measured. User namespaces are disabled in the node kernel, so loosening seccomp would **not** make a network namespace possible there either |
| Pod egress to a public address (`1.1.1.1:443`) with the builder's securityContext | **VERIFIED: reachable** | Measured: the cluster applies no network isolation to such a pod (consistent with the reported non-enforcement) |
| `networking.k8s.aws` CRDs | Installed: `applicationnetworkpolicies`, `clusternetworkpolicies`, `clusterpolicyendpoints`, `policyendpoints` (plus `eks.amazonaws.com` CRDs such as `nodeclasses`, `cninodes`, `securitygrouppolicies`) | Reported. **Installed does not mean enforced**: enforcement of ApplicationNetworkPolicy/ClusterNetworkPolicy remains **UNVERIFIED** (U3) |
| NodeClass `networkPolicy` / `networkPolicyEventLogs` | `DefaultAllow` / `Disabled` | Reported. What these values mean exactly in EKS Auto Mode: **DOCUMENTED-NEEDED** (check the AWS docs; do not assert an interpretation) |
| NetworkPolicies / PolicyEndpoints at check time | 0 / 0; only `metrics-server` in `kube-system` (no kube-dns/CoreDNS or aws-node pods visible) | Reported; consistent with Auto Mode's managed add-ons |

Consequence for T2b: Landlock network rules (ABI 4 or newer) are available on these nodes (ABI 7), so T2b is viable there. An empty network namespace is not: `max_user_namespaces` is 0 and `unshare` is refused, independently of the seccomp profile. Landlock still covers TCP only (UDP and DNS stay open) and is defense in depth, not a replacement for network isolation or for the T1 self-test.

## Environment and method (local, not the cluster)

- Host: macOS, Docker 29.8.2 on OrbStack. The Linux VM kernel is `7.2.12-orbstack` (a recent kernel; `user.max_user_namespaces=32137`). **This is not the EKS node kernel**; results about kernel features are local evidence only (U1, U2 in the spec).
- Image: `node:22-bookworm-slim` (same base as `Dockerfile.builder`), probes built static with `golang:1.26-alpine`.
- Chart securityContext (read from `charts/zeep-orbit/templates/builder.yaml`; `helm template` of the chart with `builder.enabled=true` renders the same block): pod `runAsNonRoot: true`, `runAsUser/Group: 1000`, `fsGroup: 1000`, seccomp `RuntimeDefault`; container `allowPrivilegeEscalation: false`, `privileged: false`, `readOnlyRootFilesystem: true`, `capabilities.drop: [ALL]`, seccomp `RuntimeDefault`.
- Docker equivalent used in every run: `--user 1000:1000 --cap-drop ALL --security-opt no-new-privileges --read-only --tmpfs /tmp[:rw,exec] [--tmpfs /work:rw,exec]`. In-container check: `CapEff: 0000000000000000`, `NoNewPrivs: 1`, `Seccomp: 2` (filter mode).

### Where Docker's default seccomp differs from Kubernetes `RuntimeDefault`

- Docker applies its built-in default profile. Kubernetes `RuntimeDefault` applies the container runtime's default profile (containerd on EKS), which is derived from the same upstream (moby) profile. Both gate `unshare`, `setns` and `clone`/`clone3` with namespace flags behind `CAP_SYS_ADMIN`. **[Provável]** they behave the same for this question; **[Incerto]** until the probe runs as a pod on the target cluster (U1). Kubernetes also does not apply Docker's AppArmor `docker-default` profile on EKS nodes by default; the AppArmor run below shows AppArmor is not what blocks it.
- `securityContext.allowPrivilegeEscalation: false` equals `--security-opt no-new-privileges`.

## Evidence (commands run and results)

| # | Test (all with the flags above unless stated) | Result |
| --- | --- | --- |
| 1 | `unshare -Urn true` (user + net ns, map root) | `unshare failed: Operation not permitted` |
| 2 | `unshare --net true` | `Operation not permitted` |
| 3 | `unshare --user true` | `Operation not permitted` |
| 4 | Go program using `os/exec` with `SysProcAttr{Cloneflags: CLONE_NEWUSER\|CLONE_NEWNET, UidMappings…}` (the way `exec.go` would do it) | `fork/exec: operation not permitted` |
| 5 | Same, with `--security-opt seccomp=unconfined` | Works; child sees only `lo` in `/proc/net/dev` |
| 6 | Same, default seccomp **plus** `--cap-add SYS_ADMIN` | Works |
| 7 | `unshare -Urn` with `--security-opt apparmor=unconfined` only (seccomp default) | Still `Operation not permitted` -> seccomp is the blocker, not AppArmor |
| 8 | `landlock_create_ruleset(NULL,0,VERSION)` under default seccomp | ABI 10 returned (syscall allowed by the default profile) |
| 9 | Landlock ruleset handling `BIND_TCP\|CONNECT_TCP`, no rules, `restrict_self`, then `connect 1.1.1.1:443` from self and from an exec'd child | Before: reachable. After: `connect: permission denied` in self **and** in the child (inherited). UDP `connect()` to `1.1.1.1:53`: succeeds (not covered) |
| 10 | Real template (`builder/templates/default`): `npm install --ignore-scripts` (no restriction), then `tsc -b`, `npm run lint --if-present`, `vite build --base ./` each exec'd through a helper that applies the ruleset, under the chart flags | install exit 0; typecheck, lint, build all exit 0 (bundle produced); a `node` TCP connect to `1.1.1.1:443` under the helper gets `EACCES` |

Notes on the runs: `--tmpfs` is `noexec` by default in Docker, which made `node_modules/.bin/*` fail with "Permission denied" on the first attempt of test 10; re-run with `exec` on the tmpfs (the chart's `/work` is a PVC, not noexec, so this is a test artefact). The loopback self-test in the script errored because `bind_tcp` is also restricted (expected; `vite build` does not bind).

The local probes were throwaway Go programs and are not kept in the repo. To measure the same facts on a cluster, apply `cluster-probe-pod.yaml` (this folder): one namespace and one pod with the chart's container securityContext that prints the kernel, the seccomp / no-new-privs / capability state, `max_user_namespaces`, the Landlock ABI version, the result of `unshare(NEWUSER|NEWNET)` and one TCP connect to a public IP, then exits. Delete the namespace afterwards.

## What each approach needs

| Approach | seccomp | capabilities | Pod changes | Verdict |
| --- | --- | --- | --- | --- |
| Netns for code steps (`CLONE_NEWUSER\|CLONE_NEWNET`) | Must allow `clone`/`unshare` with ns flags: Localhost profile or `Unconfined` | none if the profile allows it, or `SYS_ADMIN` | Localhost profile must be **installed on nodes** (not possible on EKS Auto Mode, where nodes are managed); or `Unconfined`, which fails Pod Security `baseline`/`restricted` | **Loosens. Not planned. Human decision only.** |
| Netns + `hostUsers: false` (pod user namespace) | still blocks nested ns | n/a | Does not remove the seccomp block | Does not help |
| **Landlock TCP deny for the three steps** | `RuntimeDefault` kept (landlock syscalls allowed locally) | none, `drop ALL` kept | none (helper re-exec of the same binary, design C6) | **Feasible locally, no loosening. Partial: TCP only. Kernel support on EKS unverified (U2).** |
| Per-step pod/Job with no network | `RuntimeDefault` kept | none | Needs RBAC + a Kubernetes API client in Orbit or the builder, per-step volume handoff, and a different path on Compose/Swarm (no Docker socket allowed) | Strong but large; conflicts with the original spec's "no per-session containers". Out of scope here. |
| Dedicated nodes with their own security group (T4) | `RuntimeDefault` kept | none | Chart scheduling values | Works regardless of CNI; coarse (whole pod), does not separate install from build. Complementary. |

## Landlock: limits and risks

- **TCP only.** UDP (including DNS to the cluster resolver and arbitrary UDP), ICMP and Unix sockets are not restricted by network rules (test 9). The documented DNS exfiltration channel stays open from these steps if the pod network is open. Stronger scoping needs newer ABIs (abstract Unix sockets/signals) or netns.
- **Kernel-dependent.** Needs Linux >= 6.7 (ABI 4) for TCP rules and `landlock` in the active LSM list. AL2023/Bottlerocket kernels used by EKS may or may not meet this; the local kernel (ABI 10) proves nothing about them (U2). The design therefore probes at start and falls back (`auto`) or refuses (`on`).
- **Behavior change.** Build-time network access (a plugin that downloads at build time) fails with `EACCES`. `--ignore-scripts` already blocks install-time downloads; build-time ones are the new exposure. Default stays `off`.
- **Helper mechanics.** The restriction must be applied between fork and exec; Go cannot do that, so a helper entry of the same binary is exec'd (`/proc/self/exe`, no new file in the read-only image). The daemon is non-dumpable; the dumpable flag resets on `execve`, which the integration test must confirm. The helper runs with the step's allowlisted env, so it never sees `BUILDER_SHARED_SECRET`.
- **Does not replace T1.** Landlock hardens the steps, not the daemon; the pod network can still be open. T1 remains the signal for operators.

## Recommendation

1. Do **not** pursue the netns design. Record the finding in the docs (Isolation model): netns for code steps is not possible under `RuntimeDefault` + `drop ALL`.
2. Approve or reject **T2b (Landlock, default off)** as a defense-in-depth option. Approving it is cheap and does not change defaults, but it is partial and unverified on EKS: run the probe as a pod there first (below) to decide whether it is worth the code.
3. Whatever is decided on T2b, ship T1, T3 and T4: they do not depend on this assessment.
4. For the cluster that motivated this: dedicated nodes + a node security group that blocks the database port is the control that works when the CNI does not enforce policy (T4 enables the placement).

## How to validate on the target cluster (U1, U2)

Run one throwaway pod with the chart's exact securityContext and the probe (static binary, built from the `probe/` sources: `clone(NEWUSER|NEWNET)` and the `landlock_create_ruleset` version call). Expected outputs and what they mean:

- `clone(NEWUSER|NEWNET): err=<nil>` -> netns possible there (still needs a human decision to depend on it; unlikely).
- `fork/exec ...: operation not permitted` -> blocked, as locally.
- `landlock ABI: v=N errno=0` with N >= 4 -> T2b viable; `errno=ENOSYS/EOPNOTSUPP` or N < 4 -> T2b falls back to unavailable there.

Also read `cat /proc/sys/user/max_user_namespaces` and `uname -r` from the node's pod. Use a throwaway namespace and no mounted secrets; the probe sends no data.

## Not verified

- Behavior under the EKS node kernel and containerd's `RuntimeDefault` (U1, U2): kernel version is known (6.18.62), LSM list and seccomp behavior are not.
- `networking.k8s.aws` CRD enforcement (U3): CRDs are installed; enforcement unverified.
- Meaning of NodeClass `networkPolicy: DefaultAllow` (DOCUMENTED-NEEDED).
- Whether Vite plugins or eslint plugins in real user projects need TCP at step time (only the default template was run).
- The Docker run proves the syscall gating, not Kubernetes's admission behavior (`Unconfined` is rejected by `restricted` Pod Security).
