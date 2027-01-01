# Realtime: Canais (Fase 1 da #176) — Specification

**Issue:** https://github.com/zeeplabs/zeep-orbit/issues/176
**Status:** Aprovada em 2026-12-31 (ajustes do design em RT-01, RT-05 e RT-41)
**Contexto de decisões:** `context.md`

## Problem Statement

Um app do Orbit só fala com seus clientes por REST e por webhooks de entrada. Não há canal bidirecional em tempo real, então quem precisa de chat, painel ao vivo, presença ou controle remoto mantém um backend próprio com autenticação, autorização e fan-out. Caso motivador: celular que acompanha e comanda tarefas num desktop, com conteúdo cifrado de ponta a ponta e revogação imediata do dispositivo.

## Goals

- [ ] Dois clientes do mesmo app trocam mensagens em tempo real por um canal privado, sem backend próprio.
- [ ] Autorização por canal com padrão negar e isolamento total entre apps.
- [ ] O servidor não interpreta, não registra e não persiste payload.
- [ ] Funciona com N réplicas, sem afinidade de sessão.
- [ ] Revogar uma sessão derruba as conexões dela em tempo limitado.
- [ ] Instalação que não usa Realtime não ganha dependência nova.

## Out of Scope

| Item | Motivo |
| --- | --- |
| Feed de mudanças de tabela (Fase 2) | Spec própria. Entrega respeitando RLS é o maior risco da issue. |
| Histórico ou persistência de mensagens | Quem precisa grava em tabela. |
| Entrega garantida ou exatamente-uma-vez | Contrato é at-most-once. |
| Áudio e vídeo | Outro problema. |
| Substituir webhooks | Sem relação. |
| SSE como fallback | Opcional na issue; fica para depois. |
| Adaptador NATS | A interface de bus permite; só Redis nesta fase. |
| Registro de dispositivos e pareamento | Dispositivo = sessão de login. Pareamento é lógica do app. |
| Troca de chaves E2E | Responsabilidade dos clientes. O Orbit só transporta bytes. |
| Regra de canal baseada em dado de tabela (ex.: membro de `org:{id}`) | Ver limitação em Assumptions. |

## Pré-requisitos

| Item | Situação hoje |
| --- | --- |
| Claim `sid` no JWT de usuário final, igual ao `id` da linha em `_auth_sessions` | Não existe (`internal/auth/jwt.go`). |
| Login Google criar sessão e refresh token (#76) | Não cria. Sem isso, usuário Google não tem `sid` nem renova token. |
| `/auth/refresh` recusar usuário desativado | Não recusa: bug de segurança atual. |
| Listar e revogar **uma** sessão | Só existe apagar todas (`/logout` e `reset-sessions` no dashboard). |

## Assumptions & Open Questions

| Assunto | Default escolhido | Racional | Confirmado? |
| --- | --- | --- | --- |
| Escopo | Só Fase 1 | Destrava o caso motivador | Sim |
| Fan-out entre réplicas | Redis obrigatório com mais de 1 réplica; bus em memória com 1 | Payload não passa pelo Postgres | Sim |
| Unidade de revogação | Sessão de login | Reusa `_auth_sessions` | Sim |
| Autorização | Padrões declarativos, avaliados em memória | Sem consulta por mensagem | Sim |
| `org:{id}` | Não suportado como regra por usuário nesta fase. Um padrão só pode amarrar `{id}` a claim existente no JWT (`{uid}`) ou liberar por `role` | Não há claim de organização no JWT. **A issue cita `org:{id}` como exemplo** | Sim |
| App token | Pode conectar como principal `service`; só casa com regra que o permita explicitamente, nunca com `{uid}` | Token de app não identifica usuário | Sim |
| Prazo de revogação | ≤ 5 s com bus saudável; ≤ 60 s com bus fora (revalidação periódica no banco) | A issue pede que o time defina | Sim |
| Retomada após queda de pod | Cliente reconectado em ≤ 30 s, com jitter | Idem | Sim |
| Cotas default por app | 1.000 conexões, 100 msg/s por app, 10 msg/s por conexão, 64 KB por mensagem, 20 canais por conexão, 2 KB de presença | Ponto de partida, sem teste de carga | Sim |
| Modelo de cotas | Default e teto na instalação; admin ajusta por app até o teto | Protege a instalação compartilhada | Sim |
| Meta de carga | A definir antes da validação | Sem número, o critério não é verificável | **Não** |
| Versão alvo | v1.16.0 | Próxima minor | Sim |
| SDK TypeScript | P2, depois do protocolo documentado | Protocolo é o contrato | Sim |

**Open questions:** só a meta de carga, ainda sem número.

---

## User Stories

### P1: Ligar Realtime por app ⭐ MVP

**User Story**: Como admin do app, quero ligar Realtime só onde preciso, para não expor superfície em apps que não usam.

**Acceptance Criteria**:

1. WHEN a instalação (`REALTIME_ENABLED`) ou o app não habilitou Realtime THEN o sistema SHALL recusar a conexão (RT-01).
2. WHEN o admin habilita ou desabilita pelo dashboard THEN todas as réplicas SHALL aplicar em ≤ 5 s, fechando conexões no caso de desabilitar (RT-02).
3. WHEN há mais de uma instância viva e nenhum Redis configurado THEN o sistema SHALL recusar conexões Realtime com erro explícito no log e no dashboard, em vez de entregar mensagens pela metade (RT-03).
4. WHEN Realtime não está habilitado em nenhum app THEN o sistema SHALL funcionar sem Redis (RT-04).

**Independent Test**: habilitar um app, conectar; tentar em outro app e receber recusa; subir 2 instâncias sem Redis e ver a recusa.

### P1: Conectar e autenticar ⭐ MVP

**User Story**: Como cliente de um app, quero conectar com as credenciais que já tenho.

**Acceptance Criteria**:

1. WHEN o cliente abre `wss` em `/{app}/_realtime` com subprotocolo versionado THEN o sistema SHALL aceitar o JWT de usuário final ou app token por header `Authorization` ou primeira mensagem, nunca pela URL (RT-05).
2. WHEN a primeira mensagem não autentica em 5 s THEN o sistema SHALL fechar a conexão (RT-06).
3. WHEN conexões não autenticadas excedem o limite por IP ou global THEN o sistema SHALL recusar novas; o IP vem de proxy confiável, não de header arbitrário (RT-07).
4. WHEN o request traz `Origin` fora da lista do app THEN o sistema SHALL recusar o handshake; sem `Origin` (cliente nativo) é aceito. Lista vazia recusa todo browser (RT-08).
5. WHEN o cliente envia um novo access token do mesmo usuário e `sid` THEN o sistema SHALL renovar sem derrubar a conexão e reavaliar as políticas (RT-09).
6. WHEN o token expira sem renovação THEN o sistema SHALL fechar com código próprio (RT-10).
7. WHEN o JWT de usuário não tem `sid` THEN o sistema SHALL recusar (RT-11).

**Independent Test**: conectar com token válido, inválido, sem `sid`, Origin estranho; deixar expirar.

### P1: Autorização por canal ⭐ MVP

**User Story**: Como admin do app, quero definir quem entra, publica e assina cada canal, negando o resto.

**Acceptance Criteria**:

1. WHEN nenhuma regra permite a ação THEN o sistema SHALL negar `join`, `publish` e `subscribe`, avaliados separadamente (RT-12).
2. WHEN a regra é `user:{uid}:*` THEN o sistema SHALL permitir só o usuário cujo `sub` é igual a `{uid}` (RT-13).
3. WHEN a regra restringe por `role` ou principal (`user`, `service`) THEN o sistema SHALL aplicar a restrição (RT-14).
4. WHEN um canal é público THEN isso SHALL exigir marcação explícita na regra; público significa qualquer principal autenticado do app, nunca anônimo (RT-15).
5. WHEN uma regra é alterada ou removida THEN o sistema SHALL reavaliar canais já abertos em ≤ 5 s e remover quem perdeu acesso (RT-16).
6. WHEN o admin cria regra THEN o dashboard SHALL oferecer templates (RT-17).
7. WHEN clientes de apps diferentes usam o mesmo nome de canal THEN nenhum SHALL receber ou ver presença do outro, inclusive via Redis compartilhado (RT-18).

**Independent Test**: teste que passa com a regra e falha ao removê-la; teste cruzado entre dois apps.

### P1: Publicar, assinar e mensagem direcionada ⭐ MVP

**User Story**: Como cliente, quero trocar mensagens com todos no canal ou com um destino específico.

**Acceptance Criteria**:

1. WHEN um cliente publica texto ou binário THEN o sistema SHALL entregar o payload sem alteração aos assinantes, em qualquer réplica (RT-19).
2. WHEN um publicador envia várias mensagens num canal THEN cada assinante SHALL recebê-las na ordem de envio, podendo faltar (at-most-once) (RT-20).
3. WHEN o publicador endereça uma conexão ou um `sid` presente no canal THEN só esse destino SHALL receber (RT-21).
4. WHEN a mensagem é entregue THEN o envelope SHALL trazer identidade do remetente preenchida pelo servidor (`connection_id`, `sid`, `user_id`), nunca a declarada pelo cliente (RT-22).
5. WHEN o frame excede o limite THEN o sistema SHALL rejeitar e informar o erro (RT-23).
6. WHEN o consumidor é lento e o buffer de saída enche THEN o sistema SHALL fechar a conexão com código próprio e contar a métrica (RT-24).
7. WHEN a cota é excedida THEN o sistema SHALL responder erro identificável, sem afetar outros apps (RT-25).

**Independent Test**: 2 instâncias + Redis; publicar numa, receber na outra.

### P1: Presença ⭐ MVP

**User Story**: Como cliente, quero saber se o outro lado está online.

**Acceptance Criteria**:

1. WHEN um cliente entra num canal THEN SHALL receber o snapshot de presença e os demais um evento de entrada (RT-26).
2. WHEN sai, fecha ou é revogado THEN os demais SHALL receber evento de saída (RT-27).
3. WHEN o pod morre sem avisar THEN a presença dele SHALL expirar por TTL (≤ 30 s) com evento de saída (RT-28).
4. WHEN o estado de presença excede o limite THEN o sistema SHALL rejeitar (RT-29).

**Independent Test**: matar um pod com `kill -9` e observar a saída no outro.

### P1: Revogação ⭐ MVP

**User Story**: Como usuário ou admin, quero revogar um dispositivo perdido e derrubá-lo na hora.

**Acceptance Criteria**:

1. WHEN uma sessão é revogada (pelo próprio usuário via REST ou pelo admin no dashboard) THEN as conexões com aquele `sid` SHALL fechar em todas as réplicas dentro do prazo (RT-30).
2. WHEN o usuário é desativado ou tem as sessões resetadas THEN todas as conexões dele SHALL fechar no mesmo prazo (RT-31).
3. WHEN um app token é revogado THEN as conexões dele SHALL fechar no mesmo prazo (RT-32).
4. WHEN um usuário revogado tenta reconectar com JWT ainda não expirado THEN o sistema SHALL recusar, consultando a sessão no banco (RT-33).
5. WHEN o usuário lista as próprias sessões THEN o sistema SHALL mostrar id, nome opcional do dispositivo e último uso, só das próprias (RT-34).

**Independent Test**: duas sessões do mesmo usuário; revogar uma e ver que a outra continua.

**Limite conhecido**: a revogação vale para Realtime. O mesmo JWT continua aceito pela REST por até 1 h.

### P1: Privacidade e operação ⭐ MVP

**Acceptance Criteria**:

1. WHEN qualquer mensagem trafega, em qualquer nível de log, inclusive erro e panic, THEN payload e estado de presença SHALL não aparecer em log, métrica ou banco (RT-35).
2. WHEN há falha de conexão ou negação por política THEN o sistema SHALL auditar app, principal, ação e regra, sem payload, com rate limit para não virar vetor de flood (RT-36).
3. WHEN o sistema roda THEN SHALL expor conexões, mensagens, descartes, negações e latência de entrega, sem label de usuário ou canal (RT-37).
4. WHEN o pod recebe SIGTERM THEN SHALL parar de aceitar conexões e fechar as abertas com código de reinício dentro do `terminationGracePeriodSeconds` (RT-38).
5. WHEN o Redis cai THEN o sistema SHALL fechar as conexões com código de indisponibilidade, recusar novas e voltar sozinho; `/ready` não deve derrubar a REST por causa disso (RT-39).
6. WHEN a feature é publicada THEN SHALL existir especificação do protocolo (handshake, mensagens, códigos de fechamento, reconexão) suficiente para implementar um cliente sem SDK (RT-40).
7. WHEN a feature é publicada THEN chart e docs SHALL cobrir Redis (inclusive `rediss://`), timeouts de ingress e o aviso de que o recurso é efêmero; o chart SHALL falhar com `replicaCount > 1` (ou HPA) e `realtime.enabled` sem Redis (RT-41).

### P2: Gestão por MCP e uso no dashboard

1. WHEN um agente usa tools `orbit_*` THEN SHALL poder habilitar, gerenciar regras e ver uso pelo mesmo caminho e auditoria do dashboard (RT-42).
2. WHEN o admin abre a tela do app THEN SHALL ver conexões ativas e consumo (RT-43).

### P2: SDK TypeScript

1. WHEN o app usa o SDK (web ou React Native) THEN ele SHALL cuidar de autenticação, renovação, reconexão com jitter e reentrada nos canais (RT-44).

### P3: Reenvio ao reconectar

1. WHEN uma regra habilita buffer (desligado por padrão) e o cliente reconecta com cursor, em qualquer réplica, THEN o sistema SHALL reenviar o que está no buffer em memória, limitado por quantidade e tempo (RT-45).
2. WHEN o cursor não está mais no buffer THEN SHALL sinalizar a lacuna, nunca omitir em silêncio (RT-46).

---

## Edge Cases

- WHEN o nome do canal tem caractere fora do permitido, `*` ou excede o tamanho THEN o sistema SHALL rejeitar (nome nunca vira padrão).
- WHEN um `{uid}` ou segmento tenta injetar `:` THEN o matcher SHALL comparar segmento a segmento.
- WHEN o app é excluído ou renomeado THEN conexões SHALL fechar e chaves de presença expirar.
- WHEN o JWT secret do app é trocado THEN conexões autenticadas com o antigo SHALL fechar.
- WHEN o destino direcionado não está presente THEN o remetente SHALL receber erro.
- WHEN o mesmo usuário abre várias conexões na mesma sessão THEN cada uma SHALL ter `connection_id` próprio.
- WHEN a rede passa por proxy com idle timeout THEN ping/pong SHALL manter a conexão.

## Riscos

| Risco | Impacto | Mitigação |
| --- | --- | --- |
| Redis com persistência grava **estado de presença** em disco (mensagens pub/sub não são persistidas) | Contraria a promessa de privacidade se o estado for sensível | Documentar que estado de presença não deve conter dado sensível; recomendar Redis sem persistência |
| `ReadTimeout`/`WriteTimeout` de 15 s no servidor HTTP | Conexão longa cortada | Teste de conexão > 60 s; validar no design o comportamento pós-upgrade |
| CORS `*` atual não protege WebSocket | Sequestro cross-site | RT-08 |
| Conexões longas concentram em pods antigos | Desbalanceamento após rollout | Drain com jitter (RT-38) |
| Mensagens direcionadas a desktop executam comandos | Regra frouxa vira execução remota na máquina do usuário | Padrão negar, RT-22, e o app deve validar remetente e cifrar E2E |

## Requirement Traceability

| IDs | Story | Prioridade | Status |
| --- | --- | --- | --- |
| RT-01..04 | Ligar por app | P1 | Pending |
| RT-05..11 | Conectar | P1 | Pending |
| RT-12..18 | Autorização | P1 | Pending |
| RT-19..25 | Mensagens | P1 | Pending |
| RT-26..29 | Presença | P1 | Pending |
| RT-30..34 | Revogação | P1 | Pending |
| RT-35..41 | Privacidade e operação | P1 | Pending |
| RT-42..44 | MCP, dashboard, SDK | P2 | Pending |
| RT-45..46 | Reenvio | P3 | Pending |

**Coverage:** 46 requisitos, 0 mapeados em tasks (Design pendente).

## Success Criteria

- [ ] Caso desktop + celular demonstrado ponta a ponta com 2 réplicas, sem backend próprio.
- [ ] Nenhum vazamento entre apps nos testes cruzados.
- [ ] Busca por um payload marcador nos logs (Orbit e Postgres) e no banco não acha nada.
- [ ] Meta de carga (a definir) atingida.
