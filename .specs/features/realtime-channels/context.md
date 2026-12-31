# Realtime Channels Context

**Gathered:** 2026-12-31
**Spec:** `.specs/features/realtime-channels/spec.md`
**Status:** Spec e design aprovados

## Feature Boundary

Fase 1 da issue #176: canais pub/sub com presença e mensagem direcionada, por app, opt-in.

## Implementation Decisions

### Escopo
- Só Fase 1. Feed de tabela ganha spec própria.

### Fan-out
- Redis obrigatório com mais de uma réplica; memória com uma.
- Descartado `LISTEN/NOTIFY`: o payload passa pela fila do Postgres (pode ir a disco e log) e tem limite de ~8 KB.
- Descartado pod a pod: exige rede entre pods.
- Consequência: a issue pedia Postgres como padrão e Redis opcional. Comentar na #176 ao aprovar.

### Revogação
- Unidade é a sessão de login (`sid` = `_auth_sessions.id`). Depende da #76 para login Google.

### Autorização
- Padrões declarativos com ações `join`, `publish`, `subscribe`, negar por padrão. Sem consulta a tabela.

### Agent's Discretion
- Biblioteca WebSocket, formato do envelope, interface de bus e modelo de armazenamento das regras ficam para o design.

## Deferred Ideas

- Feed de mudanças de tabela, SSE, adaptador NATS, registro de dispositivos, regras por dado de tabela.
