# Realtime: Canais — Design

**Spec**: `spec.md` · **Decisões**: `context.md`
**Status**: Approved

---

## Arquitetura

Pacote novo `internal/realtime`, servido pelo mesmo binário. Toda mensagem passa pelo **bus**, inclusive com uma réplica, para existir um único caminho de entrega.

```mermaid
graph LR
  C1[Cliente A] -- wss --> H1[Hub pod 1]
  C2[Cliente B] -- wss --> H2[Hub pod 2]
  H1 <--> B[(Bus: memória ou Redis)]
  H2 <--> B
  H1 --> PG[(Postgres: config, regras, sessões)]
  H2 --> PG
```

O Postgres guarda configuração, regras e sessões. **Nunca payload.**

## Reuso

| Existente | Uso |
| --- | --- |
| `registry.Syncer` + trigger `zeep_system.state_version` (poll 2 s) | Propagar toggle, regras, origins, secret e exclusão de app entre réplicas, sem depender do Redis |
| `Server.OnShutdown` | Drain no SIGTERM |
| Verificação de JWT/app token em `JWTMiddleware` | Extrair para função compartilhada; o hub não duplica a checagem de `jti` |
| `tokencache` | Revogação de app token |
| `dashboard.RateLimiter` | Limite de handshake |
| RBAC de app (`role.CanManage()`), `h.audit` | Endpoints do dashboard |

## Ajustes obrigatórios no código atual

1. `captureResponseWriter` (`internal/server/logwriter.go`) precisa de `Unwrap()`. Sem isso o upgrade falha, porque a lib exige `http.Hijacker`.
2. `logMiddleware` não deve alimentar o histograma de latência com conexões WebSocket.
3. `POST /{app}/auth/refresh` passa a recusar usuário com `active = false`. **Bug de segurança atual**, corrigir separado e antes.
4. Login (e-mail e Google, #76) cria a sessão **antes** de emitir o JWT, para incluir `sid`.

## Rota

`GET /{app}/_realtime`. Nomes de tabela começam com letra (`identRe`), então `_realtime` não colide com `/{app}/{table}`. `/{app}/realtime` esconderia a REST de uma tabela chamada `realtime`. **Muda o texto de RT-05.**

## Componentes

| Arquivo | Responsabilidade |
| --- | --- |
| `realtime/handler.go` | Chave da instalação, Origin, limites pré-auth, upgrade, autenticação |
| `realtime/conn.go` | Loop de leitura, fila de saída, ping, expiração do token |
| `realtime/hub.go` | Conexões e canais locais, `Reconcile`, `Drain` |
| `realtime/protocol.go` | Tipos, codec, códigos de fechamento |
| `realtime/authz.go` | Parser e matcher de padrões (puro, sem I/O) |
| `realtime/bus.go`, `bus_memory.go`, `bus_redis.go` | Fan-out |
| `realtime/presence.go` (+ memória e Redis) | Presença |
| `realtime/revoke.go` | Revogação imediata e varredura periódica |
| `realtime/limits.go` | Cotas |

```go
type Bus interface {
    Publish(ctx context.Context, appID, channel string, e Envelope) error
    Subscribe(ctx context.Context, appID, channel string) error
    Unsubscribe(ctx context.Context, appID, channel string) error
    Control(ctx context.Context, c ControlMsg) error
    Receive() <-chan Event // mensagens, controle e perda de conexão
}

type Revoker interface {
    RevokeSession(ctx context.Context, appID, sessionID string)
    RevokeUser(ctx context.Context, appID, userID string)
    RevokeToken(ctx context.Context, appID, jti string)
}
```

`Revoker` é chamado por logout, `reset-sessions`, desativação, remoção de sessão e revogação de app token. Sem Realtime, é no-op.

## Transporte

- Lib: `github.com/coder/websocket` (v1.8.17 verificada). API com `context`, segue `Unwrap()` até o `Hijacker`.
- **Origin:** checagem própria antes do `Accept` (com `InsecureSkipVerify`), porque o default da lib aceita mesmo host, e RT-08 exige recusar todo browser com lista vazia.
- Subprotocolo `orbit.realtime.v1`; sem match, fecha.
- `net/http` zera os deadlines no hijack, então os 15 s do servidor não valem. Cada escrita usa contexto de 10 s. Não usar `r.Context()` após o upgrade.
- Ping a cada 25 s, timeout de 10 s.
- Fila de saída por conexão: 256 mensagens ou 1 MB; estourou, fecha `4008`. Teto adicional de bytes enfileirados por pod (1.000 × 1 MB seria 1 GB).
- `SetReadLimit` = teto da instalação + cabeçalho. Cota do app abaixo disso responde erro sem fechar.

## Protocolo v1

Frames de texto são JSON. Payload binário usa frame binário: `uint16` com o tamanho do cabeçalho, cabeçalho JSON, bytes do payload.

| Cliente → servidor | Campos |
| --- | --- |
| `auth` (também renova) | `token` |
| `join` | `ref`, `channel`, `subscribe`, `presence?` |
| `leave` | `ref`, `channel` |
| `publish` | `ref`, `channel`, `data`, `to?` (`connection_id` ou `sid`), `self?` |
| `presence_update` | `ref`, `channel`, `state` |

| Servidor → cliente | Campos |
| --- | --- |
| `auth_ok` | `connection_id`, `expires_at` |
| `joined` | `ref`, `channel`, `presence[]` |
| `ack` / `error` | `ref`, `code` |
| `message` | `channel`, `from{connection_id,sid,user_id,principal}`, `data` |
| `presence` | `channel`, `event` (join/leave/update), `member` |

`join` é pré-requisito de tudo. `subscribe` dá direito de receber, `publish` de enviar; são avaliados separadamente. `from` é sempre preenchido pelo servidor.

| Close | Significado | Cliente reconecta? |
| --- | --- | --- |
| 1009 | Frame acima do teto | Sim |
| 1012 | Restart do pod | Sim, com jitter |
| 1013 | Bus indisponível ou instalação mal configurada | Sim, com backoff |
| 4001 / 4002 | Não autenticado / timeout de auth | Só com token novo |
| 4003 | Token expirado | Após refresh |
| 4004 | Revogado | **Não** |
| 4005 | Realtime desligado ou app removido | Não |
| 4008 | Consumidor lento | Sim |
| 4009 | Cota excedida repetidamente | Sim, com backoff |

## Autorização

Regras só permitem (união); sem regra, nega.

- Canal: segmentos `[A-Za-z0-9_.-]{1,64}` separados por `:`, até 8 segmentos e 256 caracteres.
- Padrão: segmento literal, `{uid}` ou `*`. `*` no meio casa um segmento; no fim, um ou mais. Comparação segmento a segmento, sem regex montada com dado do usuário.
- Toda regra declara **um** escopo: `owner` (padrão contém `{uid}`), `role` (lista de papéis) ou `public: true`. A validação rejeita regra sem escopo, o que garante RT-15.
- `principals`: `user` (default) e/ou `service`. `service` nunca casa `{uid}`.
- Templates (canal do próprio usuário, por papel, público, serviço para usuário) servidos pela API, sem cópia em TS.

## Bus e presença

**Redis** (`go-redis/v9`)
- Chaves: `zo:{installation_id}:{app_id}:...`. Pub/sub do Redis ignora o número do DB, então duas instalações no mesmo Redis precisam do `installation_id`. `app_id` e não nome, para um app recriado não herdar canais.
- Assina o canal no primeiro membro local, cancela no último.
- Loop próprio com `Receive()`; o canal da lib descarta mensagem quando o buffer fica cheio.
- Queda ou reassinatura: fecha as conexões com `1013`. Houve perda e o cliente precisa ressincronizar.
- Ordem: o loop de leitura publica em série e um único goroutine despacha.

**Presença:** hash por canal (`connection_id` → sessão, usuário, estado, pod). Cada pod mantém `pod:{id}` com TTL 15 s, renovado a cada 5 s. Pods varrem os canais onde têm membros e removem entradas de pod morto; quem obtiver `HDEL = 1` publica o `leave`, sem duplicar. Saída em ≤ 20 s (RT-28).

**Memória** (1 réplica): `zeep_system.instances` recebe heartbeat de 5 s. Bus em memória com mais de uma instância viva nos últimos 15 s recusa conexões (RT-03). Durante rolling update há uma janela de recusa até o pod antigo sair; com 1 réplica sem Redis isso é esperado.

## Revogação

1. O call site chama `Revoker`, que publica `ControlMsg` no bus; cada pod fecha com `4004`. Prazo ≤ 5 s.
2. Rede de segurança: a cada 30 s cada pod confere em lote, por app, se os `sid` conectados existem e o usuário está ativo. Cobre SQL manual e publicação perdida (≤ 60 s).
3. Na conexão, sessão e usuário são consultados no banco (RT-33).
4. Secret trocado, app removido ou token revogado chegam pelo `state_version` → `Hub.Reconcile`.

## Cotas e limites

- **Antes do auth:** por pod, 500 conexões pendentes no total e 20 por IP. IP vem de `RemoteAddr`, ou de `X-Forwarded-For` contando `REALTIME_TRUSTED_PROXY_HOPS` da direita.
- **Conexões por app:** contador no Redis por pod, descartado quando o pod morre.
- **msg/s por app:** cada pod reserva lotes de tokens no Redis (`INCRBY` por janela). Aproximado por um lote; o payload não passa por script.
- **Por conexão** (msg/s, canais, presença): local.

## Dados

```sql
zeep_system.realtime_config (
  app_id UUID PK REFERENCES zeep_system.apps ON DELETE CASCADE,
  enabled BOOLEAN NOT NULL DEFAULT false,
  allowed_origins TEXT[] NOT NULL DEFAULT '{}',
  quotas JSONB NOT NULL DEFAULT '{}'     -- vazio = default da instalação
)
zeep_system.realtime_rules (
  id UUID PK, app_id UUID REFERENCES ... ON DELETE CASCADE,
  pattern TEXT, actions TEXT[], principals TEXT[], roles TEXT[],
  public BOOLEAN NOT NULL DEFAULT false, created_at TIMESTAMPTZ
)
zeep_system.instances (id UUID PK, bus TEXT, last_seen TIMESTAMPTZ)
"<schema>"._auth_sessions + name TEXT, last_used_at TIMESTAMPTZ
```

`realtime_config` e `realtime_rules` entram na lista do trigger `bump_state_version` e no snapshot do registry. `instances` não entra.

`Claims` ganha `sid` (`omitempty`). Tokens antigos seguem válidos na REST e são recusados no Realtime.

## API

| Rota | Quem |
| --- | --- |
| `GET /{app}/auth/sessions`, `DELETE /{app}/auth/sessions/{id}` | Usuário final, só as próprias (404 para alheias) |
| `GET/PUT /dashboard/api/apps/{id}/realtime` | Manager do app; merge por chave presente |
| `GET/POST/PUT/DELETE .../realtime/rules[/{ruleId}]`, `GET .../realtime/templates` | Manager |
| `GET/DELETE .../users/{userId}/sessions[/{sessionId}]` | Manager |

Login aceita `device_name` opcional (máx. 64, saneado).

## Configuração da instalação

| Env | Default | Uso |
| --- | --- | --- |
| `REALTIME_ENABLED` | `false` | Chave geral. **Acréscimo à spec**: sem ela o chart não tem como validar réplicas × Redis, porque o toggle por app vive no banco |
| `REALTIME_REDIS_URL` | vazio | `redis://` ou `rediss://`, via Secret |
| `REALTIME_TRUSTED_PROXY_HOPS` | `0` | IP real do cliente |
| `REALTIME_MAX_CONNECTIONS_PER_APP` | `1000` | Teto |
| `REALTIME_MAX_MESSAGE_BYTES` | `65536` | Teto |

Chart: `realtime.enabled`, `realtime.redis.existingSecret`; falha se habilitado, sem Redis e com `replicaCount > 1` ou HPA. Redis **não** é subchart. `docker-compose` ganha Redis em profile opcional.

## Erros e falhas

| Cenário | Tratamento |
| --- | --- |
| Redis fora | Fecha `1013`, recusa novas, reconecta sozinho; `/ready` inalterado |
| Postgres fora | Recusa novas; mantém abertas até o token expirar; varredura registra erro e não fecha por falha de consulta |
| SIGTERM | Para de aceitar, fecha `1012` espalhado em 10 s, apaga heartbeat (cabe nos 35 s de grace) |
| Panic em goroutine da conexão | `recover` próprio; loga só tipo e stack, nunca o valor |
| Destino ausente | `error` `target_not_found` |

## Privacidade e observabilidade

- Logs com campos fixos (app, connection_id, principal, ação, id da regra, código). Sem payload, estado de presença ou **nome de canal** (pode conter id de usuário).
- Negações agregadas por (app, principal, ação, motivo) por minuto antes de ir para a auditoria.
- Métricas `orbit_realtime_{connections,messages_total,dropped_total,denied_total,delivery_seconds}`, label só `app` e `reason`.
- Teste com marcador no payload, varrendo logs do Orbit e do Postgres.
- Redis: pub/sub não vai para AOF/RDB (conferido no código, branch `unstable`), mas o payload **é propagado para réplicas** e pode aparecer em `MONITOR`, possivelmente `SLOWLOG`, crash dump ou swap (não confirmado). A garantia "nunca toca disco" do Orbit não cobre a operação do Redis; documentar recomendações (sem persistência, ACL, TLS).

## Testes

- Unit: matcher, codec, cotas.
- Integração: dois hubs no mesmo processo com Redis real; cruzamento entre apps; revogação; queda do Redis; drain.
- CI precisa de serviço Redis em `reusable-ci.yml` (mudança em workflow, confirmar antes).
- Carga: meta ainda indefinida.

## Riscos abertos

| Risco | Situação |
| --- | --- |
| Meta de carga sem número | Bloqueia a validação final, não a implementação |
| Detecção de reassinatura no `go-redis` não testada | Primeiro teste de integração do bus |
| Ingress com idle timeout menor que 25 s | Documentar; ping cobre os defaults comuns |
| Redis vira caminho crítico do Realtime | REST não depende dele |

## Ordem de entrega sugerida

1. Correção do refresh, `sid`, #76, sessões.
2. Hub com bus em memória, protocolo, autorização, dashboard.
3. Redis, presença distribuída, revogação entre pods, chart.
4. P2: MCP, uso no dashboard, SDK.
