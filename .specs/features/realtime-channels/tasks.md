# Realtime: Canais — Tasks

**Design**: `design.md`
**Status**: In Progress. Fase A concluída (PRs #177 e #178). Fase B (T4–T16) implementada; utilizável com 1 réplica. Falta a fase C (T17–T22). T17, T18 e T19 feitas e ligadas no servidor (cotas em `limits_redis.go`; Redis Cluster não é suportado); o serviço Redis do CI foi antecipado da T20. Desvio do design: as chaves usam o nome do app, não o `app_id` (o registry não expõe o ID; presença órfã expira sozinha).

Gate backend: `go build ./... && go vet ./... && go test -p 1 -parallel 4 ./... && gofmt -l <alterados>`
Gate frontend (`internal/dashboard/ui`): `npx tsc -b && npm test && npm run build`

Não há `.specs/codebase/TESTING.md`; vale o `AGENTS.md`. Cada task inclui os próprios testes, escritos antes do código. Testes com banco compartilham `TEST_DATABASE_URL`, então nada roda em paralelo na suíte.

---

## Plano

```
Fase A  T0 → T1 → T2
                  T1 → T3

Fase B  T4   T5   T7   T8          (sem dependência, [P])
        T1 → T9
        T4 → T6
        T5,T6,T9 → T10
        T7,T8,T10 → T11 → T12
        T3,T11 → T13
        T11 → T14
        T6,T13 → T15 → T16

Fase C  T11 → T17 → T18 → T19
        T14,T19 → T20
        T13,T19 → T21
        T16,T20,T21 → T22
```

Uma PR por fase em `develop`. A fase A entrega valor sozinha (sessões). Realtime só fica utilizável ao fim da B (1 réplica) e da C (N réplicas).

---

## Fase A — Pré-requisitos

| Task | Entrega | Onde | Depende | Pronto quando | Reqs |
| --- | --- | --- | --- | --- | --- |
| T0 | Refresh e login Google recusam usuário desativado | `internal/auth/handler.go`, `google.go` | — | Testes de refresh e Google passam. **Feito (#177)** | pré-req |
| T1 | `sid` no JWT; sessão criada antes do token | `internal/auth/jwt.go`, `handler.go` | T0 | `sid` = `_auth_sessions.id` no login, register e refresh; estável após rotação | RT-11 |
| T2 | Login Google cria sessão e devolve refresh token (#76) | `internal/auth/google.go`, docs | T1 | Critérios da #76; JWT com `sid` | pré-req |
| T3 | Listar e revogar uma sessão (usuário e dashboard), `name` e `last_used_at` | `internal/provisioner/auth.go`, `internal/auth`, `internal/dashboard`, `server.go` | T1 | Migração idempotente em app existente; sessão alheia → 404; auditoria | RT-34 |

## Fase B — Canais com 1 réplica

| Task | Entrega | Onde | Depende | Pronto quando | Reqs |
| --- | --- | --- | --- | --- | --- |
| T4 [P] | Parser e matcher de padrões, validação de regra | `internal/realtime/authz.go` | — | Tabela de casos: `{uid}`, `*` no meio e no fim, injeção de `:`, regra sem escopo rejeitada, `service` não casa `{uid}` | RT-12..15 |
| T5 [P] | Protocolo v1: tipos, codec texto e binário, códigos | `realtime/protocol.go` | — | Round-trip; fuzz no decoder binário sem panic | RT-19, 22, 23 |
| T7 [P] | Interface `Bus` e implementação em memória | `realtime/bus*.go` | — | Ordem por publicador; isolamento por app | RT-18, 20 |
| T8 [P] | Presença em memória | `realtime/presence.go` | — | Snapshot, join, leave, limite de estado | RT-26, 27, 29 |
| T9 | Verificação de token compartilhada (REST e Realtime) | `internal/server/middleware.go` + pacote novo | T1 | Testes atuais do middleware passam sem alteração | RT-05 |
| T6 | Tabelas `realtime_config`/`realtime_rules`, store, snapshot do registry, trigger | `internal/dashboard`, `internal/registry` | T4 | Migração roda 2x; mudança sobe o `state_version` | RT-02 |
| T10 | Handler `/{app}/_realtime`: `REALTIME_ENABLED`, Origin, limites pré-auth, upgrade, auth, `Unwrap()` e `logMiddleware` | `realtime/handler.go`, `internal/server` | T5, T6, T9 | Upgrade funciona pelo router real; conexão > 60 s sobrevive; tabela `realtime` continua na REST | RT-01, 05..08 |
| T11 | Conn + hub: join, subscribe, publish, direcionada, presença, renovação e expiração, consumidor lento | `realtime/conn.go`, `hub.go` | T7, T8, T10 | Teste com 2 apps sem vazamento; teste que falha ao remover a regra | RT-09, 10, 12, 18..24, 26, 27, 29 |
| T12 | Cotas locais | `realtime/limits.go` | T11 | Excesso responde erro; outro app não é afetado | RT-25 |
| T13 | Revogação: `Revoker`, call sites, consulta na conexão, varredura | `realtime/revoke.go`, `auth`, `dashboard` | T3, T11 | Logout, sessão, reset, desativação e app token fecham em ≤ 5 s; SQL manual em ≤ 60 s | RT-30..33 |
| T14 | `Reconcile`, drain no SIGTERM, `zeep_system.instances` | `realtime/hub.go`, `cmd/zeep/main.go` | T11 | Regra removida expulsa em ≤ 5 s; secret trocado e app removido fecham; 2 instâncias sem Redis recusam | RT-02, 03, 04, 16, 38 |
| T15 | API do dashboard: config, regras, templates, auditoria | `internal/dashboard`, `server.go` | T6, T13 | Editor → 403; merge por chave presente limpa lista | RT-02, 17 |
| T16 | Aba Realtime e sessões do usuário na UI | `internal/dashboard/ui` | T15 | i18n `en` e `pt-BR`; gate frontend | RT-02, 17 |

## Fase C — N réplicas e operação

| Task | Entrega | Onde | Depende | Pronto quando | Reqs |
| --- | --- | --- | --- | --- | --- |
| T17 | Bus Redis, `installation_id`, queda e reassinatura | `realtime/bus_redis.go` | T11 | Dois hubs trocam mensagens; queda fecha `1013` e recupera | RT-18, 19, 39 |
| T18 | Presença Redis com heartbeat de pod | `realtime/presence_redis.go` | T17 | Pod morto sai em ≤ 30 s, um `leave` só | RT-26..28 |
| T19 | Cotas entre pods | `realtime/limits.go` | T18 | Teto de conexões vale com 2 hubs; msg/s dentro de um lote | RT-25 |
| T20 | Chart, compose, serviço Redis no CI | `charts/`, `docker-compose`, `.github/workflows` | T14, T19 | `helm template` falha no caso proibido. **Confirmar antes: chart e workflow** | RT-04, 41 |
| T21 | Métricas, auditoria de negações, teste de vazamento de payload | `realtime/` | T13, T19 | Marcador ausente em logs do Orbit e do Postgres | RT-35..37 |
| T22 | Spec do protocolo, README (4 idiomas), envs, CHANGELOG | `docs/`, `README.md`, `i18n/` | T16, T20, T21 | Um cliente escrito só pela doc conecta e publica | RT-40, 41 |

## Fora deste plano

P2 (RT-42..44: MCP, uso no dashboard, SDK TS) e P3 (RT-45, 46: reenvio) ganham tasks depois da fase C. Teste de carga espera a meta.

---

## Validação

**Granularidade:** T11 é a maior (conn + hub juntos, porque nenhum dos dois é testável sozinho). As demais têm uma entrega cada.

**Diagrama × Depende:** conferido, T0 a T22 batem.

**Testes junto do código:** toda task tem teste próprio; T16 usa vitest; T20 usa `helm template`; T22 é verificada por um cliente de exemplo.

**Cobertura:** RT-01 a RT-41 mapeados. RT-42 a RT-46 adiados.
