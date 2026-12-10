# Builder network isolation: validation of T1 (self-test)

Scope: PR-3 (T1, the platform-independent network self-test), and, in the last section, PR-4 (T2b, Landlock offline steps). T3 and T4 are validated in their own PRs.

## What was run

| Check | Result |
| --- | --- |
| `go build ./...`, `go vet ./...`, `gofmt -l .` over the whole tree | clean |
| Go unit tests of the builder (`internal/builder`, `cmd/zeep-builder`, `internal/agent/sandbox`) | pass (classification table, timeouts, DNS errors, control logic, config parsing, health JSON, no hosts in output) |
| Go tests of the Orbit side (`internal/dashboard`, real Postgres 16) | pass: option off never blocks; superadmin-only detail; `available:false` with the two reasons when the option is on; earlier reasons win; new work blocked but a running turn not; no process-local latch (follows the health answer each time); no addresses in the body; env parsing |
| Frontend: `npx tsc -b`, `npm test`, `npm run build`, locale JSON | pass (banner component test; reasons in both locales) |
| `helm template` builder off, defaults vs `origin/develop` | byte-identical |
| `helm template` builder on, defaults vs `origin/develop` | differs only by the new `BUILDER_CANARY_ORBIT_ADDR` env on the builder (the design's one accepted render change inside the already opt-in builder) |
| `helm template` with every new option set | renders the three canary variables, the interval and `BUILDER_REQUIRE_NETWORK_ISOLATION` on Orbit |
| `helm lint` (options on and off), `kubectl kustomize k8s/builder` vs `origin/develop` | clean; Kustomize differs only by the same canary env |
| `docker compose config` | parses; `BUILDER_REQUIRE_NETWORK_ISOLATION` is empty (off) by default and `true` when set |

## The builder binary on real networks (VERIFIED)

The real `zeep-builder` binary (linux/arm64, `CGO_ENABLED=0`) was run in Alpine containers on a local Docker daemon (OrbStack) with `BUILDER_NPM_REGISTRY` pointing at a listener container for the control, and its log line was read:

| Network | Log line | State |
| --- | --- | --- |
| Default `bridge` | `network isolation check failed: a canary was reachable canaries=[public]` | `failed` |
| `docker network create --internal` plus a proxy container | `network isolation check state=verified` | `verified` |
| `--network none` | `network isolation check state=unverified reason=control_failed` | `unverified` |

The log lines carry canary ids only; no host or port.

## Not verified

- The signed `GET /v1/health` answer of a running builder was not queried (it needs a signed request); the health JSON and the Orbit parsing are covered by unit tests.
- The shipped `docker-compose.yml` itself was not run with the builder profile; the equivalent topology (an `internal: true` network with a proxy) was.
- Kubernetes (any CNI), Swarm, ECS/Fargate, Nomad, Podman and Easypanel: not run. The "expected self-test" for those stays a prediction from the classification rules.
- The Playwright flow for the banner was not added: the banner is covered by a component test and the superadmin-only field by Go tests.
- Whether a real cluster that does not enforce NetworkPolicy reports `failed` was not run here (it follows from the default-bridge result: the public canary is reachable).


## PR-4: offline code steps (Landlock TCP restriction)

Approved by the maintainer after the dev-cluster probe (Landlock ABI 7, `unshare` refused, `max_user_namespaces` 0). Default `off`.

| Check | Result |
| --- | --- |
| Go tests on the macOS host (kernel tests skip) | pass: mode parsing, argv wrapping (only `typecheck`, `lint`, `build`; never `install`), modes `off`/`auto`/`on` with active/unavailable/not-probed status, `ErrOfflineUnavailable` mapped to 424 `offline_unavailable`, health `offline_steps`, config parsing |
| The whole `internal/builder` and `cmd/zeep-builder` packages on Linux (Docker, arm64, real kernel) | pass, including the kernel tests: the probe reports `active`; a TCP connect through the helper gets `EACCES` and is inherited by a grandchild (`sh`); a connect without the helper works; the real `Executor` denies the connect for `typecheck` and `build` with the restriction on and allows it with it off |
| Mutation: skip `landlock_restrict_self` | 3 tests fail (probe active, descendants, end to end) |
| Real default template under the chart's container flags (uid 1000, `--cap-drop ALL`, `no-new-privs`, read-only root, default seccomp) | `npm install` normal, then `tsc -b`, `npm run lint` and `vite build` through the helper: exit 0 and `dist/` produced; a TCP connect through the helper: `EACCES`; the same connect without it: connected |
| `helm template` defaults (builder on and off) vs the previous tree | byte-identical; `builder.offlineSteps=auto` renders `BUILDER_OFFLINE_STEPS`; an invalid value fails `helm template`; `helm lint` clean; `kubectl kustomize` unchanged; `docker compose config` shows the empty (off) default |

Not verified: Landlock on a Kubernetes node through the **real** builder pod (the dev-cluster probe measured the ABI and the refused `unshare` with a throwaway pod, not a running builder); kernels older than 6.7 (the code reports `landlock_abi_too_old`, covered by the ABI check, not run on such a kernel); projects with their own Vite or ESLint plugins that need the network at build time (they fail with `EACCES`, by design); other architectures (`unavailable`).
