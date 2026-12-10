---
title: AI Frontend Builder
---

# AI Frontend Builder

O AI Frontend Builder permite que um usuário do dashboard descreva um frontend em um chat e o veja rodando em um preview ao vivo, já conectado a um de seus apps de backend do Orbit. Quando o resultado estiver bom o suficiente, o usuário faz o publish pelo pipeline de app de frontend existente (um repositório privado no GitHub mais um site estático no Render).

Ele vem **desligado por padrão**. Nada é implantado e nenhuma rota executa trabalho até que você defina `BUILDER_URL` no Orbit, aponte para um serviço builder e um superadmin o habilite no dashboard.

::: warning
O builder executa código escrito por um LLM e executa `npm install` em dependências escolhidas pelo LLM. Isso é código não confiável por definição. Leia [Modelo de isolamento](#isolation-model) e [Ressalvas de implantação](#deployment-caveats) antes de habilitá-lo em uma instalação compartilhada ou de produção.
:::

## Como funciona {#how-it-works}

São três peças, todas construídas a partir deste repositório:

| Peça | Binário | Alcance de rede | Secrets que guarda |
|------|---------|-----------------|--------------------|
| **Orbit** (existente, N réplicas) | `cmd/zeep` | Postgres, o provedor de LLM, GitHub, Render, o builder | Chave do LLM, chave do GitHub App, chave do Render, `BUILDER_SHARED_SECRET` |
| **Builder** (novo, uma réplica) | `cmd/zeep-builder` | Apenas o registry proxy. Acessado somente pelo Orbit. | Somente `BUILDER_SHARED_SECRET` |
| **Registry proxy** (novo, uma réplica) | `cmd/zeep-registry-proxy` | Os registries npm upstream configurados, por HTTPS | Tokens opcionais de registry privado |

- **O loop do agente roda no Orbit, não no builder.** O Orbit monta o prompt, chama o LLM e executa cada chamada de ferramenta. O builder é apenas um executor de ferramentas: lê e escreve arquivos em uma cópia de trabalho git por sessão, executa um conjunto fixo de etapas de build e serve o último build bem-sucedido como preview.
- **O builder não tem internet, banco de dados nem chave de LLM.** Ele não tem rota para o Postgres, não faz chamadas ao LLM e não guarda nenhum secret além do secret HMAC compartilhado que usa para autenticar o Orbit.
- **O registry proxy é a única saída do builder.** Ele encaminha requisições `GET` e `HEAD` para os upstreams npm que você configura e injeta as credenciais do registry privado, de modo que o builder nunca as vê.
- **O `docker.sock` nunca é montado** em nenhum container do Orbit ou do builder, em nenhum manifesto distribuído.
- **Os turnos ficam em fila no Postgres.** Uma mensagem cria um turno. Qualquer réplica do Orbit pode reivindicá-lo (row lease, `FOR UPDATE SKIP LOCKED`), então uma sessão sobrevive à reinicialização de uma réplica e nunca é executada por duas réplicas ao mesmo tempo. O navegador consulta (polling) um log de eventos append-only com um cursor; não há streaming.
- **Tudo o que o agente pode fazer é uma ferramenta fixa.** `list_dir`, `read_file`, `write_file`, `edit_file`, `run_build` (somente `install`, `typecheck`, `lint`, `build`), `get_build_logs`, `orbit_get_app_schema`, `orbit_list_auth_providers` e `propose_backend_change`, além de `ask_user` e `propose_build_plan` enquanto o [planejamento](#planning) está ativo. Não há ferramenta de shell.
- **Mudanças no backend exigem confirmação.** As duas ferramentas de leitura do Orbit são restritas ao app de backend vinculado à sessão e rodam com as permissões do dono da sessão. Quando o agente quer uma nova tabela, coluna ou policy, ele emite uma proposta e o turno pausa. O usuário confirma ou rejeita; uma proposta confirmada é aplicada pelo mesmo caminho do "Edit with AI" (mesma validação e RBAC, origem de auditoria `ai_builder`) e exige acesso de escrita no app de backend.
- **Um commit por turno.** Após cada turno o builder faz o commit das mudanças e o Orbit guarda no Postgres um `git bundle` incremental desse commit (`builder_snapshots`). O volume do builder é um cache: se ele for perdido, o Orbit restaura a sessão a partir desses snapshots.
- **Reverter** restaura a cópia de trabalho para o estado após um turno anterior como um *novo* commit (o histórico não é reescrito), reconstrói o preview e não faz nenhuma chamada ao modelo, então não gasta tokens.
- **Reconstruir o preview.** O preview é dado derivado que vive na workspace do builder (`.orbit/preview`); só o histórico git é salvo como snapshot no Postgres. Quando a workspace se perde (o builder reinicia onde `/work` não é um volume persistente, ou o volume é trocado), o código pode ser restaurado, mas o preview some. Ao abrir a sessão, `POST /dashboard/api/builder/sessions/{id}/preview-token` responde `available: false` (uma sondagem que falha responde `true`) e o dashboard pede uma reconstrução com `POST /dashboard/api/builder/sessions/{id}/preview/rebuild`: `202` com um turno `rebuild_preview`, `409` quando um turno já está em andamento ou a sessão não tem snapshot para restaurar, `404` para uma sessão que não é sua ou está arquivada. O worker restaura a workspace se preciso, instala e faz o build: sem chamada ao modelo, sem commit, sem orçamento, então custa o tempo de um install mais um build e nenhum token. Uma reconstrução que falha não é repetida sozinha; o painel mostra o erro e o botão **Reconstruir pré-visualização**. Um volume persistente em `/work` evita a espera (o chart Helm monta um).
- **As sessões são exclusivas do dono.** Um superadmin não pode ler as sessões de outros usuários. Usar o builder exige pelo menos acesso de visualizador no app de backend; confirmar uma mudança no backend exige editor ou admin.

## Chat inicial e My projects {#home-chat-and-my-projects}

Quando o builder está disponível, o dashboard abre em uma home no formato de chat, em vez da lista de apps. Esta é uma segunda porta de entrada; as telas e os deep links existentes não mudam.

- **Home (`/dashboard/`).** Uma caixa de mensagem. Iniciar um projeto cria uma sessão do builder e envia a mensagem como seu primeiro turno, depois abre `/builder/:id`. Um campo opcional **Nome do projeto** fica abaixo da mensagem: o nome digitado ali é mantido como título do projeto (o plano nunca o substitui) e dá nome ao repositório no GitHub. Vazio, o Orbit nomeia o projeto a partir da mensagem e, quando o plano é aprovado, a partir do título do plano. Um seletor escolhe o backend: um novo (criado pelo builder) ou um dos apps de backend que o usuário já pode ver. Quatro sugestões preenchem a caixa sem enviar. "Continue where you left off" lista as três sessões atualizadas mais recentemente.
- **Se a primeira mensagem falhar** (por exemplo, por limite de taxa), a sessão que acabou de ser criada é mantida e a próxima tentativa envia a mensagem para ela, de modo que nenhuma sessão vazia fica para trás e nada é apagado. Um backend criado pelo builder não é removido quando uma sessão é arquivada; apague-o em **Apps** se não for mais necessário.
- **My projects (`/dashboard/projetos`).** Um card por sessão do builder de que o usuário é dono (título, status, app de backend, última atualização, "Open chat" e "Backend") e um card por app de backend que o usuário pode ver e que nenhuma das sessões do usuário usa ("Open backend" e "Create frontend with AI", que inicia uma sessão nesse backend). O status é *Published* quando a sessão tem um frontend publicado, *Building* com o marco atual (por exemplo "milestone 2 of 4") quando ela tem um brief, e um rótulo neutro nos demais casos; um backend sem sessão é *Backend only*. Os filtros (All, Building, Published, Backend only) e a caixa de busca funcionam sobre a lista carregada. Um backend usado apenas pela sessão de outro usuário também aparece como *Backend only*, porque as sessões são exclusivas do dono.
- **A página do builder** abre no mesmo shell, com a barra lateral recolhida em ícones (cada um com nome e tooltip). `/builder/usage` e todos os outros deep links (`/apps/:id`, `/data-browser`, `/logs` e assim por diante) mantêm o layout avançado.
- **Modo avançado.** Um seletor no cabeçalho (shell simples) e na parte inferior da barra lateral avançada alterna entre as duas interfaces. A escolha é guardada no navegador (`localStorage`, chave `orbit.mode`, `simple` ou `advanced`); vale por navegador, não por conta, e recorre à memória quando o storage está bloqueado. Com o builder disponível, o padrão é o simples. No modo avançado, `/dashboard/` abre `/apps`.
- **Mudança de comportamento:** após o login, e em `/dashboard/` para um usuário autenticado, o Orbit agora vai para `/dashboard/` (antes ia para `/dashboard/apps`). Usuários cujo modo salvo é avançado, e todos os usuários de uma instalação em que o builder não está disponível (`BUILDER_URL` não definido, desabilitado ou qualquer outro motivo em `GET /dashboard/api/builder/status`), continuam indo para `/apps`; a home e My projects nunca são exibidas sem o builder. Um superadmin vê o motivo em **Apps**, na entrada desabilitada "Create with AI".
- **API.** Cada linha de `GET /dashboard/api/builder/sessions` traz `brief_version`, `milestones_total` e `milestones_done` (zeros quando a sessão não tem brief), calculados para a lista inteira em duas consultas.
- **Em um celular** a barra lateral é substituída por uma barra inferior (Chat, My projects, More); More abre uma folha com New project, projetos recentes e as ações da conta.

## Projetos sem backend {#projects-without-a-backend}

Um projeto pode ser um site estático ou uma landing page sem app de backend. Na home em chat, o seletor de backend oferece **No backend (a site)** ao lado de **New backend** (o padrão) e dos apps existentes. `POST /dashboard/api/builder/sessions` aceita `backend: {"mode": "none"}`; `template_id` é rejeitado nesse modo.

- **O que ele cria.** Uma sessão com `backend_origin = none` e `backend_app_id = null` (a visão HTTP retorna `null`). Nenhum app Orbit, nenhum `orbit.config.ts`, nenhum SDK, nenhum login. O workspace parte do template `site` (`builder/templates/site`): Vite, React, TypeScript, Tailwind e o mesmo kit `orbit-ui` do template padrão, uma página de seções com âncoras. A sessão mantém `template_kind = default`; é o `backend_origin` que diferencia os dois.
- **O que o agente não pode fazer.** `orbit_get_app_schema`, `orbit_list_auth_providers`, `propose_backend_change` e `propose_backend_plan` ficam ocultas e respondem "unknown tool". Confirmar uma proposta de backend em uma sessão assim retorna `409` (`this project has no backend`). O prompt informa isso e diz ao agente para não inventar fatos de negócio e para usar links de contato, não um formulário que armazene dados.
- **Planejamento.** Um turno de planejamento pergunta se o projeto salva dados ou tem contas. Se o usuário responder que sim, o plano cobre apenas a parte estática e diz que a parte de armazenamento precisa de um backend: o card do plano e o cabeçalho do projeto oferecem **Add a backend** e, depois que ele é adicionado, o assistente planeja a parte de dados (as páginas existentes são mantidas; o plano lista o que deve ser conectado). O assistente nunca adiciona um backend por conta própria.
- **Adicionando um backend depois.** O cabeçalho do builder de um projeto assim tem **Add a backend**, e o card do plano o oferece ao lado de **Approve**. Uma caixa de diálogo pede um app novo e vazio ou um dos seus apps existentes e informa o que acontece: arquivos de SDK e um guia para o assistente são adicionados ao projeto, o preview é reconstruído e isso não pode ser desfeito (versões anteriores a essa etapa não podem mais ser restauradas). `POST /dashboard/api/builder/sessions/{id}/backend` com `{"mode": "new"}` ou `{"mode": "existing", "app_id": "..."}` registra um turno `attach_backend` (`202`) que não faz chamada ao modelo; o worker adiciona os arquivos, faz o commit, cria o app (modo new) e define o backend da sessão, depois instala e faz o build. Se qualquer etapa antes de a sessão ser atualizada falhar, o workspace volta à versão que tinha. `409` quando o projeto já tem um backend ou um turno está em execução, `404` para um app que você não pode ver, `400` para um projeto criado a partir de um template da empresa. Um card de plano ou de pergunta que estava pendente é fechado na mesma etapa, e o builder então pede ao assistente, no idioma da interface, que planeje a parte que salva dados.
- **Padrão.** **New backend** continua sendo o padrão na home em chat. Em uma medição com o modelo real (5 briefs: 2 sites, 3 apps que salvam dados), os sites foram construídos diretamente e todos os apps passaram do plano estático para **Add a backend** e depois para um plano de dados, com o attach e sua reconstrução verdes. Iniciar um app em "No backend" custa um clique extra e uma rodada extra de planejamento, e não há dados de uso sobre qual caso é mais comum, então a home mantém o caminho mais curto para apps; "No backend (a site)" está a uma seleção de distância.
- **Imagem do builder.** O `Dockerfile.builder` copia os dois templates; o health do builder informa `site_template_version`, que o Orbit fixa na sessão.
- **Upgrade.** A migração torna `backend_app_id` anulável e amplia o check de `backend_origin` para aceitar `none`. Ela é idempotente e roda junto com o restante do provisionamento.

## Como habilitar {#enabling-it}

O Orbit lê três variáveis do seu lado (o daemon do builder e o proxy têm as suas, listadas em [Variáveis de ambiente](#environment-variables)).

| Variável | Padrão | Comportamento |
|----------|--------|---------------|
| `BUILDER_URL` | vazio | URL base do builder, por exemplo `http://builder:8081`. **Vazio significa que o recurso está desligado**: nenhuma goroutine de worker e nenhum cliente de sandbox são criados, e toda rota do builder, exceto `GET /dashboard/api/builder/status`, responde `503 {"error":"builder not configured"}`. |
| `BUILDER_SHARED_SECRET` | nenhum | Chave HMAC compartilhada pelo Orbit e pelo builder. Usada para assinar as requisições do Orbit para o builder e o token de preview. No mínimo 16 bytes. Obrigatória quando `BUILDER_URL` está definido: o Orbit se recusa a iniciar se ela estiver ausente ou menor, e o daemon do builder se recusa a subir da mesma forma. |
| `BUILDER_WORKER_CONCURRENCY` | `2` | Número máximo de turnos que uma réplica do Orbit executa ao mesmo tempo. Não definido, vazio, não numérico ou menor que 1 volta para `2`. |

Use o mesmo valor de `BUILDER_SHARED_SECRET` no Orbit e no builder. Gere-o você mesmo, por exemplo com `openssl rand -hex 32`, e nunca faça commit dele.

### Docker Compose {#docker-compose}

O `docker-compose.yml` do repositório define os serviços `builder` e `registry-proxy` sob o profile `builder` e constrói suas imagens a partir de `Dockerfile.builder` e `Dockerfile.registry-proxy`. Sem o profile, apenas `zeep` e `db` sobem.

No `.env`:

```bash
DASHBOARD_BOOTSTRAP_SECRET=<a long random value, from your secret store>
BUILDER_URL=http://builder:8081
BUILDER_SHARED_SECRET=<at least 16 bytes, from your secret store>
```

Depois:

```bash
docker compose --profile builder up -d
```

A topologia distribuída:

- `builder` está conectado **somente** a `builder_internal`, uma rede declarada com `internal: true` (sem gateway, sem rota de saída). Ele não consegue alcançar `db:5432` nem a internet.
- `registry-proxy` está conectado a `builder_internal` e a `egress` (uma rede normal). É o único serviço em `egress`.
- `zeep` está conectado a `default` e `builder_edge`, **não** a `builder_internal`, então o código que roda no builder não consegue abrir uma conexão com `zeep:8080`. Ele alcança o builder por meio de `builder-edge`, um encaminhador TCP (`alpine/socat`, sem lógica de aplicação) em `builder_edge` e `builder_internal`, ambas `internal: true`. Em `builder_edge` o encaminhador responde como `builder`, então `BUILDER_URL=http://builder:8081` não muda. O builder nunca inicia uma conexão com o Orbit; o Orbit sempre chama o builder.
- O builder roda como uid 1000 com sistema de arquivos raiz somente leitura, todas as capabilities removidas, `no-new-privileges`, `pids_limit: 512`, `cpus: 2` e `mem_limit: 4g`. Os workspaces ficam no volume `builder_work`.

As variáveis opcionais do proxy são lidas do `.env` (`REGISTRY_PROXY_UPSTREAMS`, `REGISTRY_PROXY_TOKEN_DEFAULT`, `REGISTRY_PROXY_TOKEN_COMPANY`).

### Helm {#helm}

`builder.enabled` é `false` por padrão. Com ele desligado, o chart não renderiza nenhum objeto do builder e os Pods do Orbit não recebem nenhuma variável `BUILDER_*`.

```yaml
# values.yaml
builder:
  enabled: true
  # Pick one. Prefer an existing Secret over a plain value.
  existingSecret: "orbit-builder"   # a Secret with the key BUILDER_SHARED_SECRET
  # sharedSecret: "<at least 16 bytes>"
```

Quando `builder.enabled` é `true`, o chart renderiza um Deployment do builder (uma réplica, estratégia `Recreate`), um PersistentVolumeClaim (padrão `10Gi`, `ReadWriteOnce`), um Deployment e Services do registry-proxy e, quando `builder.networkPolicy.enabled` é `true` (o padrão), as NetworkPolicies descritas abaixo. Ele também define `BUILDER_URL` e `BUILDER_SHARED_SECRET` nos Pods do Orbit. O chart falha ao renderizar se nem `builder.sharedSecret` nem `builder.existingSecret` estiver definido.

Valores relevantes (veja `charts/zeep-orbit/values.yaml` para a lista completa):

| Valor | Padrão | Notas |
|-------|--------|-------|
| `builder.image.repository` | `ghcr.io/zeeplabs/zeep-orbit-builder` | A tag padrão é o `appVersion` do chart. |
| `builder.registryProxy.image.repository` | `ghcr.io/zeeplabs/zeep-orbit-registry-proxy` | A tag padrão é o `appVersion` do chart. |
| `builder.resources.limits.memory` | `4Gi` | Veja [Dimensionamento](#sizing). |
| `builder.resources.limits.cpu` | `2` | |
| `builder.persistence.size` | `10Gi` | |
| `builder.networkPolicy.dns.cidrs` | `[]` | Somente Kubernetes. Destinos de DNS extras (CIDRs) adicionados às **duas** políticas, builder e registry proxy, ao lado do par padrão (pods `k8s-app=kube-dns` em `kube-system`). Vazio mantém o render inalterado. Necessário no EKS Auto Mode, que não tem pods `kube-dns`: leia o resolvedor com `cat /etc/resolv.conf` em qualquer pod (linha `nameserver`, por exemplo `172.20.0.10`) e defina `["172.20.0.10/32"]`. Uma entrada malformada falha o render, e também um prefixo mais largo que `/24` (IPv4) ou `/64` (IPv6): essas entradas abrem a porta 53 (TCP e UDP) para a faixa inteira, então liste cada resolvedor separadamente (`/32`). **UNVERIFIED:** se um `ipBlock` que casa com o ClusterIP de um Service (geralmente o caso do resolvedor) tem efeito depende de o CNI avaliar a política antes ou depois da tradução do Service; não foi testado em um CNI que aplique políticas, então verifique no seu. Não faz nada em um cluster que não aplica NetworkPolicy. |
| `builder.requireNetworkIsolation` | `false` | Define `BUILDER_REQUIRE_NETWORK_ISOLATION` no Orbit: novas sessões e turnos do builder são recusados enquanto o autoteste de rede não estiver `verified`. |
| `builder.networkCheck.publicAddr` | `""` | `host:port` do canário público (vazio = `1.1.1.1:443`, `off` desativa). |
| `builder.networkCheck.extraAddrs` | `[]` | `host:port` extras que devem estar inacessíveis. |
| `builder.networkCheck.interval` | `""` | Período entre autotestes (vazio = `5m`, mínimo `30s`). |
| `builder.offlineSteps` | `""` | `off` (vazio), `auto` ou `on`: define `BUILDER_OFFLINE_STEPS` no builder. Qualquer outro valor faz o `helm template` falhar. |
| `builder.registryProxy.upstreams` | `https://registry.npmjs.org` | Vira `REGISTRY_PROXY_UPSTREAMS`. |
| `builder.registryProxy.tokenDefault`, `tokenCompany` | vazio | Guardados em um Secret próprio (`<fullname>-registry-proxy`, renderizado somente quando um token está definido) e expostos apenas ao proxy como `REGISTRY_PROXY_TOKEN_DEFAULT` e `REGISTRY_PROXY_TOKEN_COMPANY`. Não estão no Secret principal do chart, que os Pods do Orbit carregam inteiro com `envFrom`. |
| `builder.nodeSelector`, `tolerations`, `affinity`, `priorityClassName` | `{}`, `[]`, `{}`, vazio | Somente Kubernetes. Agendamento do pod do builder. Vazio não renderiza nada, então os manifests padrão não mudam. |
| `builder.registryProxy.nodeSelector`, `tolerations`, `affinity`, `priorityClassName` | igual | Os mesmos quatro valores para o registry proxy. |

**Nós dedicados.** Colocar o builder e o registry proxy em nós dedicados com security group próprio é o único controle desta lista que não depende de o CNI aplicar NetworkPolicy: um security group no pool de nós que bloqueie a porta do seu banco e as portas internas vale para todo pod desses nós, seja qual for o comportamento do CNI. Aplique um taint no pool e adicione um `tolerations` correspondente para que outras cargas fiquem fora dele. É um controle grosseiro (o pod inteiro, e o builder e o proxy têm necessidades diferentes: o proxy precisa de egress para a internet, o builder não pode ter), então dê aos dois pools ou security groups próprios. No EKS Auto Mode isso significa um NodeClass com seletor de security group próprio mais um NodePool com taint; consulte a documentação da AWS para os campos exatos. Isso não substitui as verificações de isolamento do próprio builder: teste de dentro do builder que ele não alcança o seu banco nem a internet.

**Atenção: o volume do builder é zonal.** O PVC do builder é `ReadWriteOnce` e, na maioria das nuvens, preso a uma única zona. Se `nodeSelector` ou `affinity` restringir o pod a nós que não cobrem essa zona, o pod do builder fica `Pending`. Restrinja-o à zona do volume (ou crie o volume onde o pool está, antes da primeira instalação). O Deployment usa `Recreate`, então a perda de um nó interrompe os builds em execução até o pod ser reagendado.

`priorityClassName` é opcional e não tem padrão: uma prioridade alta pode despejar outros pods, uma baixa pode deixar o builder sem recursos.

O Component do Kustomize não tem valores: adicione os mesmos campos aos Deployments do builder e do proxy com um patch no seu overlay.

### Kustomize {#kustomize}

`k8s/builder` é um **Component** do Kustomize. Um Component não pode ser aplicado sozinho, e o Kustomize rejeita um overlay que fica dentro do diretório base, então use-o a partir de um overlay **fora** de `k8s/`:

```yaml
# my-overlay/kustomization.yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../k8s
components:
  - ../k8s/builder
```

```bash
kubectl apply -k my-overlay
```

O Component adiciona o builder, o registry proxy e as NetworkPolicies, e aplica um patch no Deployment `zeep-orbit` com `BUILDER_URL` e `BUILDER_SHARED_SECRET`. Crie o Secret antes de aplicá-lo, fora do GitOps (`k8s/builder/secret.example.yaml` é um template, não um valor para fazer commit):

```bash
kubectl create secret generic zeep-orbit-builder-secret \
  --from-literal=BUILDER_SHARED_SECRET="$(openssl rand -hex 32)"
```

Os manifestos referenciam `ghcr.io/zeeplabs/zeep-orbit-builder:latest` e `ghcr.io/zeeplabs/zeep-orbit-registry-proxy:latest`. Fixe as tags no seu overlay.

O Component não tem valores: para permitir um resolvedor de cluster que não é um pod `kube-dns` (EKS Auto Mode), aplique um patch nas duas NetworkPolicies no seu overlay com um par `ipBlock` extra na porta 53. `k8s/builder/networkpolicy.yaml` traz um exemplo comentado. Vale a mesma ressalva do ClusterIP do valor do Helm (UNVERIFIED).

### Imagens {#images}

O workflow de release publica duas imagens ao lado da principal, com o mesmo esquema de tags: `ghcr.io/<repository>-builder` e `ghcr.io/<repository>-registry-proxy` (para este repositório, `ghcr.io/zeeplabs/zeep-orbit-builder` e `ghcr.io/zeeplabs/zeep-orbit-registry-proxy`). O nome e as tags da imagem principal não mudam. Ainda não foi verificado se o primeiro release com tag realmente publica as três imagens.

## Configuração do superadmin {#superadmin-configuration}

Após o deploy, um superadmin conclui a configuração no dashboard, em **Integrations**. Até lá, o builder se reporta como indisponível e ninguém consegue iniciar uma sessão.

1. **Provedor de modelo** (a aba **AI**). O builder usa uma linha de provedor da configuração de provedores de IA já existente. Três tipos são suportados:
   - `openai`: a API da OpenAI, com uma chave de API e um modelo.
   - `openai_compatible`: qualquer servidor que fale a API OpenAI Chat Completions (por exemplo Ollama, vLLM, Azure OpenAI ou um gateway). Exige uma **base URL** e um modelo. A chave de API é opcional para este tipo.
   - `anthropic`: a API Anthropic Messages, com uma chave de API e um modelo. Não tem configuração de base URL (um gateway é acessado por meio de `openai_compatible`).

   Para `openai` e `anthropic`, o modelo é escolhido no catálogo de modelos do Orbit (veja [Preços de modelos](#model-prices)); a API recusa qualquer outro modelo com `model is not in the catalog`. Uma linha de provedor que permaneça em um modelo fora do catálogo (por exemplo, um salvo antes de o catálogo existir) mantém o builder indisponível com o motivo `model_not_in_catalog` até que um superadmin escolha um modelo do catálogo. Os drawers "Build with AI" e "Edit with AI" continuam funcionando com ele.

   A chave é criptografada em repouso e nunca é retornada pela API (apenas `has_key`). Atualizar o modelo sem enviar a chave mantém a chave armazenada.

   A base URL deve ser uma URL `http` ou `https` absoluta, sem credenciais, query string ou fragmento. Hosts privados e de loopback são permitidos (um container Ollama em uma rede interna é uma configuração suportada); endereços link-local e de metadados de nuvem são rejeitados. A verificação é feita ao salvar e novamente quando a conexão é feita, sobre o endereço IP efetivamente discado, de modo que um hostname que resolve para um endereço bloqueado também é recusado. Se `HTTP_PROXY` ou `HTTPS_PROXY` estiver definido no ambiente do Orbit, a conexão vai para esse proxy, então a verificação no momento da conexão enxerga o endereço do proxy. Por isso o Orbit também verifica o host de destino (endereços literais e resolvidos) antes de escolher o proxy; o que o próprio proxy resolve é coberto pela política de egress do proxy.

2. **Configurações do builder** (a aba **AI Builder**).

   | Configuração | Padrão | Faixa permitida |
   |---------|---------|---------------|
   | Enabled | desligado | |
   | Model provider | `openai` | `openai`, `openai_compatible` ou `anthropic` |
   | Context window (tokens) | `128000` | 4096 a 2000000 |
   | Session token budget | `0` (não definido) | 0 a 10^12 |
   | Monthly token budget per user | `0` (não definido) | 0 a 10^12 |
   | Currency | `USD` | um código ISO 4217 de três letras |
   | Session cost budget | `0` (sem limite em dinheiro) | um valor em USD |
   | Monthly cost budget per user | `0` (sem limite em dinheiro) | um valor em USD |
   | Max steps per turn | `40` | 1 a 200 |
   | Max fix iterations (failed builds per turn) | `3` | 1 a 20 |
   | Max seconds per turn | `600` | 10 a 3600 |
   | Planning | `required` | `required`, `suggested` ou `off` (veja [Planejamento](#planning)) |
   | Planning model | vazio (o modelo do próprio provedor) | um modelo do provedor selecionado (veja [Modelo de planejamento](#planning-model)) |

   **Max steps per turn** conta as chamadas ao modelo que realizam trabalho. Um turno interrompido por ele, ou por **Max fix iterations**, termina com `limit_reached` depois de uma chamada de encerramento extra, fora do limite e com as ferramentas desativadas, que pede ao modelo uma passagem de bastão: o que está feito, o que falta e o que perguntar em seguida (no caso do limite de correções, qual erro de build persiste e o que verificar). Um turno que termina dentro do limite não tem chamada de encerramento, e uma chamada de encerramento que falha ou não cabe no orçamento ou no tempo do turno significa apenas que não há passagem de bastão. A chamada de encerramento é cobrada como qualquer outra.

   Os orçamentos de tokens contam todos os tokens de uma chamada: entrada, entrada em cache, escrita em cache e saída. **Os dois orçamentos de tokens devem ser maiores que zero.** Com qualquer um deles em `0`, o builder se reporta como indisponível (`budget_not_configured`) e **Create with AI** fica desabilitado; enviar uma mensagem para uma sessão existente é recusado da mesma forma. Se um limite for redefinido para `0` enquanto um turno já está em execução, a próxima chamada ao modelo desse turno é recusada e o turno termina com um evento `budget_exceeded`. O orçamento é verificado antes de cada chamada ao modelo, contra o que já foi registrado, então a chamada que ultrapassa o limite é a última. O orçamento mensal conta o mês civil em UTC. Uma alteração de configuração se aplica ao próximo turno sem reiniciar o Orbit.

   Os dois orçamentos de custo são opcionais e funcionam da mesma forma, em dinheiro: veja [Uso e custo](#usage-and-cost). Quando o uso atinge 80% de qualquer orçamento, a linha do tempo da sessão mostra um aviso, uma vez por sessão e por orçamento.

3. **Persona e regras** (a aba **AI Builder**). Texto da empresa adicionado a toda sessão, depois do prompt central do próprio Orbit. O prompt central tem precedência: uma regra da empresa não pode desativar a confirmação de alterações de backend, o isolamento de chaves nem o escopo por app. Persona e regras juntas são limitadas a 8000 caracteres. Todo salvamento que altera o conteúdo cria uma nova versão (autor e horário registrados, versões anteriores mantidas e visíveis no histórico). Uma sessão usa a versão que estava ativa quando foi criada; edições posteriores se aplicam apenas a sessões iniciadas depois. Os salvamentos são registrados no log de auditoria com tamanhos e ids de versão, não com o texto.

4. **Templates base** (a aba **AI Builder**). Uma sessão começa a partir do template padrão embutido (React, Vite, TypeScript e o cliente TypeScript do Orbit), que está sempre disponível, ou a partir de um template do GitHub registrado que um superadmin marcou como disponível para o builder. Templates inativos ficam ocultos para os usuários mesmo quando habilitados. Um template pode documentar suas próprias convenções em um arquivo `ORBIT_AGENT.md` na raiz, que é adicionado ao prompt, e pode incluir sua própria configuração de lint: `run_build lint` a executa e o agente recebe as violações. Cada sessão registra o template e a versão a partir dos quais começou.

   **UI kit.** O template padrão (versão 2) inclui Tailwind CSS 4 e um pequeno kit de componentes, `orbit-ui`, em `src/components/ui` (button, fields, table, dialog, select, tabs, toast, empty state, skeleton, badge; dialog, select e tabs são construídos sobre Base UI, os ícones vêm de `lucide-react`). Os design tokens (cores, tipografia, raio, sombra, movimento) são variáveis CSS no topo de `src/index.css`; o agente altera a identidade de um app ali e monta as telas a partir do kit em vez de escrever os primitivos novamente. O autor de um template pode declarar seu próprio kit em `orbit-template.json`:

   ```json
   "ui_kit": {
     "name": "acme-ui",
     "components": "src/components/ui",
     "tokens": "src/index.css",
     "notes": "UI_KIT.md"
   }
   ```

   `name`, `components` e `tokens` são obrigatórios; `notes` é opcional e nomeia um arquivo que o agente lê para conhecer as props dos componentes. Os caminhos são relativos à raiz do template, formados por letras, dígitos, pontos, hifens e underscores, e devem existir no template (`components` precisa de pelo menos um arquivo dentro dele). O Orbit valida a declaração e escreve no prompt uma frase fixa a partir dos valores, de modo que o manifesto não pode adicionar instruções. Uma declaração inválida (chave desconhecida, caminho inválido, arquivo ausente, manifesto acima de 16 KB) é ignorada e registrada em log; o turno prossegue sem kit. A precedência não muda: regras centrais, padrões da empresa, o guia do template (o bloco do kit faz parte dele), depois as skills. Um template sem `ui_kit` não recebe nada injetado. Coloque as convenções usuais em `ORBIT_AGENT.md` e documente os componentes no arquivo de notas.

5. **Skills** (a aba **AI Builder**). Uma skill é um guia curto em markdown que o agente carrega sob demanda, da mesma forma que agentes de código usam arquivos `SKILL.md`. O agente sempre vê, no seu prompt, um índice de uma linha das skills habilitadas (nome e descrição) e carrega o texto completo de uma skill com a ferramenta somente leitura `load_skill` quando a descrição corresponde à tarefa. Sem nenhuma skill habilitada, não há seção de skills no prompt e o agente não recebe a ferramenta `load_skill`.

   - **Skills embutidas** vêm dentro do Orbit (os nomes começam com `orbit-`). Elas aparecem na aba com um cadeado: você pode ativá-las ou desativá-las, mas não editá-las nem excluí-las, e o servidor recusa qualquer tentativa (`409`, `skill_builtin_readonly`). Seis acompanham hoje: `orbit-frontend-design`, `orbit-accessibility`, `orbit-react-patterns`, `orbit-responsive-layout`, `orbit-forms-and-states` e `orbit-crud-screens`. Elas são escritas para a stack deste builder (React, Vite, TypeScript, `HashRouter`, as ferramentas do builder; o guia do template diz como o app é estilizado), e a skill de design cede ao design system da empresa e ao guia do template. Duas delas adaptam skills de código aberto (Apache-2.0 e MIT); as atribuições estão em `internal/agent/skills/builtin/NOTICE.md`. O espaço de índice reservado às skills embutidas é de 2500 caracteres, de modo que uma futura skill embutida não empurre suas próprias skills para fora da visão do agente.
   - **Skills personalizadas** são enviadas por um superadmin como um arquivo `SKILL.md` (um seletor de arquivo ou texto colado). O arquivo começa com um bloco de frontmatter entre linhas `---` com `name` e `description` (e opcionalmente `license`), seguido do corpo em markdown. Toda outra chave do frontmatter (`allowed-tools`, `hooks`, `model`, `version`, `source`, ...) é ignorada e listada como aviso após o envio: uma skill nunca altera as ferramentas ou as permissões do agente. Enviar um nome que já existe cria uma nova versão; conteúdo idêntico não cria nada. As versões são mantidas e podem ser visualizadas; uma skill personalizada pode ser desativada ou excluída (exclusão lógica, o histórico permanece para auditoria, e o nome pode ser enviado novamente como uma nova skill). Nomes que começam com `orbit-` são reservados.
   - **Limites** (fixos no código, sem configuração): nome de até 64 caracteres, com letras minúsculas, dígitos e hifens simples; descrição de até 1024 caracteres (o limite do formato Agent Skills), em uma linha; corpo de até 24 KiB; arquivo de até 64 KiB; um turno pode carregar no máximo 5 skills diferentes; o índice de skills pode conter até 8000 caracteres no total, e um envio ou uma habilitação que ultrapasse isso é recusado (`409`, `skills_index_budget_exceeded`). Toda descrição habilitada faz parte do índice que o agente lê a cada turno, então descrições longas consomem rapidamente o orçamento de 8000 caracteres: mantenha-as ao que o agente precisa para decidir quando carregar a skill.
   - **Precedência.** Uma skill é orientação de referência com a menor prioridade: as regras centrais do Orbit vencem, depois a persona e as regras da empresa, depois o guia do template, depois as skills. Uma skill não pode adicionar ferramentas, ampliar permissões nem remover a confirmação do usuário para alterações de backend, e o agente é informado disso toda vez que uma é carregada.
   - **As alterações se aplicam no próximo turno.** As skills são resolvidas no início de cada turno e não ficam fixadas em uma sessão (diferente da persona), então desativar ou excluir uma skill tem efeito nas sessões em andamento na próxima mensagem. A linha do tempo mostra quais skills o agente usou.
   - **Privacidade.** O texto de uma skill é enviado ao provedor de modelo configurado sempre que o agente o carrega. Não coloque segredos nem dados pessoais em uma skill. Envios que contenham uma credencial reconhecível (chave privada, chaves de API `sk-` e similares, tokens da AWS, GitHub, Slack ou Google, JWTs) são rejeitados; essa verificação é uma rede de segurança, não uma garantia. As alterações em skills são registradas no log de auditoria (`builder.skill.create`, `version`, `enable`, `disable`, `delete`) com nome, versão, hash e tamanho, nunca o texto.
   - **API.** `GET`/`POST /dashboard/api/builder/skills` e `GET`/`PATCH`/`DELETE /dashboard/api/builder/skills/{name}`, somente superadmin. Os erros trazem um `reason` legível por máquina; falhas de validação (`400`, `skill_invalid`) acrescentam `fields` com um código por campo.

## Planejamento {#planning}

Antes de escrever código, o agente pode fazer ao usuário algumas perguntas e propor um plano de build. O plano aprovado se torna o **brief** da sessão: o agente o lê em todos os turnos seguintes, e o app é construído um marco de cada vez. O objetivo é reduzir as suposições erradas no primeiro build, que são os turnos mais caros.

### A configuração {#the-setting}

Um superadmin define **Planning** em **Integrations**, **AI Builder** (`planning_mode` em `PUT /dashboard/api/builder/settings`).

| Valor | Nova sessão | Mais adiante na sessão | Chave "Plan first" |
|-------|-------------|----------------------|---------------------|
| `required` (padrão) | Começa com perguntas e um plano para aprovar. Nenhum código é escrito antes de o plano ser aprovado. | O agente pode perguntar ou propor um plano antes de uma alteração grande ou pouco clara. | Exibida |
| `suggested` | Começa a construir como antes. O agente planeja primeiro quando o pedido é novo, grande ou pouco claro. | Igual a `required`. | Exibida |
| `off` | Começa a construir como antes. | As ferramentas de planejamento não são oferecidas. | Oculta |

::: info Mudança de comportamento no upgrade
`required` também é o padrão para instalações que já usavam o builder: após o upgrade, **novas** sessões começam com as perguntas. As sessões que já existem continuam construindo como antes e não têm brief até que um plano seja aprovado nelas. Defina **Planning** como `suggested` ou `off` para manter o comportamento anterior.
:::

Mudar de `required` para `off` enquanto uma sessão ainda está nas perguntas move essa sessão para a construção na próxima mensagem. As respostas permanecem na conversa, que o agente lê, mas nenhum brief é criado a partir delas. Um turno já pausado em uma pergunta ou em um plano termina como começou.

### Modelo de planejamento {#planning-model}

O planejamento é uma parcela do gasto que não escreve código: o agente faz perguntas e escreve um plano. Um superadmin pode executar esses turnos em um modelo mais barato com **Planning model** em **Integrations**, **AI Builder** (`planning_model` em `PUT /dashboard/api/builder/settings`).

- **O padrão não muda nada.** Se ficar vazio, toda chamada de todo turno usa o modelo do próprio provedor, como antes.
- **Somente o mesmo provedor.** O modelo de planejamento é um modelo do provedor selecionado em **Model provider**: uma chave, um conjunto de modos de falha. Para `openai` e `anthropic`, deve ser um modelo do catálogo (a API recusa qualquer outro com `planning_model must be a model of the selected provider's catalog`); um modelo descontinuado que a configuração já contém continua válido. Para `openai_compatible`, é qualquer texto curto. Trocar o provedor limpa o modelo de planejamento salvo, a menos que a mesma requisição defina um novo.
- **O que roda nele.** As chamadas de um turno em modo de planejamento: as perguntas, o plano e a revisão de um plano rejeitado. Quando o usuário aprova um plano e o mesmo turno segue para construir, as chamadas de build usam o modelo do próprio provedor. A compactação do histórico sempre usa o modelo do próprio provedor. Cada chamada é registrada e precificada sob o modelo que a respondeu.
- **Ele nunca interrompe o builder.** Se o modelo de planejamento não puder ser usado (por exemplo, saiu do catálogo ou o provedor não pode ser construído), o turno de planejamento roda no modelo de build e um aviso é registrado em log. Somente o modelo de build decide se o builder está disponível.
- **Orçamentos.** Os orçamentos de tokens e de custo contam as chamadas dos dois modelos em conjunto.
- **Verifique a parcela.** No relatório de uso, agrupe por **Purpose** (`group_by=purpose`) para ver quanto o planejamento custa em comparação com a construção, e por **Model** para ver qual modelo respondeu.
- **Decida com evidências.** Se um modelo mais barato planeja bem o suficiente é uma questão de qualidade. Um teste que vem desligado por padrão e gasta tokens reais (`go test -tags planningeval`, veja o cabeçalho de `internal/agent/planning_eval_test.go`) envia os mesmos 12 briefs pelo turno real em modo de planejamento em cada modelo e imprime uma linha de resultado por brief, com o texto do plano anonimizado para uma leitura às cegas.

### Perguntas {#questions}

Durante o planejamento, um turno roda em **plan mode**: o agente recebe apenas as ferramentas de leitura (`list_dir`, `read_file`, `get_build_logs`, `orbit_get_app_schema`, `orbit_list_auth_providers` e `load_skill` quando as skills estão habilitadas) e as duas ferramentas de planejamento. Ele não pode alterar arquivos, executar um build nem propor uma alteração de backend. Isso é imposto pelo loop do agente, que recusa qualquer outra chamada de ferramenta sem executá-la, e não apenas pelo prompt. Com um app de backend existente, o agente é instruído a ler o schema dele antes de perguntar.

`ask_user` mostra um card no chat com 1 a 4 perguntas, cada uma com 2 a 5 opções (escolha única ou múltipla). O card sempre acrescenta um campo de texto e **Decide for me**; uma pergunta deixada em branco também é decidida pelo agente. **Send answers** envia a rodada; **Start building now** envia o que foi escolhido e encerra as perguntas, e o agente então propõe o plano com o que tem, listando os pontos em aberto como suposições.

O agente pode fazer no máximo 3 rodadas em um turno em modo de planejamento e 1 rodada em um turno de build. Acima disso, a chamada é recusada e o agente é instruído a propor o plano. "Back to questions" no card do plano permite mais uma rodada.

### Plano de build {#build-plan}

`propose_build_plan` mostra o plano como um card: um resumo, as telas, os dados (cada tabela com quem pode lê-la), o visual, as **suposições** do agente (destacadas, porque o usuário não as decidiu), o que não está incluído, de 1 a 8 marcos numerados e uma estimativa de custo (abaixo). Uma tabela legível por qualquer pessoa sem login, ou sem acesso declarado, é destacada. A lista de dados é a intenção em palavras: as tabelas são criadas depois, por meio de uma proposta de backend, que o usuário confirma como de costume.

- **Build this** aprova o plano. Ele é armazenado como a próxima versão do brief e o mesmo turno segue para construir o primeiro marco que não está concluído, sem nenhuma outra mensagem.
- **Ask for changes** envia as palavras do usuário (até 2000 caracteres) de volta ao agente, que propõe um novo plano.
- **Back to questions** pede mais uma rodada de perguntas e, em seguida, um novo plano.

Os argumentos de um plano devem caber em 8 KiB e sua forma compacta em 6000 caracteres; acima de qualquer um dos limites, a chamada é recusada e o agente encurta o plano. O brief no prompt, portanto, nunca é cortado.

### Brief e marcos {#brief-and-milestones}

- **Versões.** Cada aprovação armazena uma nova versão do brief (`builder_briefs`). A mais recente é o brief. Uma sessão com brief tem um botão **Brief** no cabeçalho, com os marcos construídos (por exemplo "Brief · 1/3"), que abre o brief, o estado de cada marco e as versões anteriores, somente leitura. Para alterar o brief, peça ao agente no chat: ele propõe um plano revisado, que o usuário aprova como uma nova versão.
- **No prompt.** O brief é adicionado ao prompt do agente como `APP BRIEF`, depois das regras da empresa, do guia do template e do índice de skills, com prioridade menor que as regras centrais do Orbit e os padrões da empresa. O marco atual e o progresso vão no contexto da sessão.
- **No código.** Os turnos de build escrevem o brief em `ORBIT_BRIEF.md` na raiz do projeto, ao lado de `ORBIT_AGENT.md`, quando o arquivo difere do brief. Ele vai no ZIP baixado e não faz parte do site construído.
- **Um marco por turno.** O agente é instruído a construir um marco, parar e dizer o que vem em seguida. Após um turno, **Continue: \<next milestone\>** constrói o próximo. Um marco está concluído quando um turno que o construiu termina em `completed`, ou quando um plano revisado o marca como já construído. Um turno que falha ou atinge um limite deixa o marco pendente, e **Continue** o oferece novamente. Um turno encerrado antecipadamente pelo agente ainda conta como concluído; o usuário corrige com palavras.
- **Plan first.** Em uma sessão que já está construindo, a chave **Plan first** ao lado da caixa de mensagem envia a próxima mensagem como um turno em modo de planejamento: perguntas e um plano, e nenhum código é escrito até que seja aprovado.

### Estimativa {#estimate}

O card do plano mostra uma faixa de tokens e, quando os dados permitem, de custo, para um marco e para os marcos do plano ainda não construídos. Ela é calculada pelo servidor a partir dos turnos de build concluídos da instalação nos últimos 90 dias, para o provedor e o modelo configurados agora: do 25º ao 75º percentil por turno. Com menos de 10 desses turnos, o card diz que ainda não há estimativa; com menos de 10 turnos com preço para todas as chamadas, mostra apenas tokens. O custo usa apenas turnos posteriores à última mudança de moeda.

- Os números vêm de todos os usuários da instalação, agregados. Um usuário pode, portanto, inferir o custo típico de um build na instalação.
- O primeiro build de um app costuma custar mais que um marco posterior. Quando há pelo menos 10 turnos concluídos do marco 1 e pelo menos 10 de marcos posteriores, a faixa do plano é a faixa do primeiro marco mais a faixa dos posteriores para cada marco restante (`basis: "split"`). Com menos em qualquer um dos grupos, uma única faixa é usada para todos os marcos (`basis: "single"`). Turnos que planejaram não fazem parte de nenhuma das amostras.
- É uma estimativa a partir de builds passados, não uma cotação e não um orçamento.

### Dados e auditoria {#data-and-audit}

Respostas e planos são conteúdo de chat: são enviados ao provedor de modelo configurado e armazenados com a conversa, como as mensagens. Não são gravados no log de auditoria. Responder uma rodada, aprovar e revisar um plano são auditados sem o texto (`builder.questions.answer`, `builder.plan.approve` com a versão e o número de marcos, `builder.plan.revise`). As chamadas ao modelo de turnos em modo de planejamento são registradas com o propósito `planning` e contam para os orçamentos como qualquer outra chamada.

### API {#api}

Todas as rotas são exclusivas do dono, em `/dashboard/api/builder/sessions/{id}`. As três rotas `POST` têm limite de taxa como `confirm` e exigem o `tool_call_id` do card sobre o qual o usuário agiu: um card que foi substituído responde `409`, e uma requisição repetida responde `200` com `already_resolved`.

- `POST .../turns/{turn}/answers` com `{tool_call_id, answers: [{id, choices, text, decide}], skip}`.
- `POST .../turns/{turn}/plan/approve` com `{tool_call_id}`.
- `POST .../turns/{turn}/plan/revise` com `{tool_call_id, feedback, more_questions}`; `feedback` é obrigatório, a menos que `more_questions`.
- `GET .../turns/{turn}/plan/estimate`: `{available, sample_turns, currency, milestones, milestone, plan, basis}` (`basis` é `split` ou `single`, ausente quando não disponível), cada faixa com `tokens_low`, `tokens_high`, `cost_micros_low` e `cost_micros_high` (`null` sem preço).
- `GET .../brief` (`version: 0` quando não há nenhum) e `GET .../brief/versions/{v}`.
- `POST .../messages` aceita `plan_first` (recusado quando o planejamento é `off`) e `milestone` (somente o próximo marco pendente do brief, caso contrário `400`). O detalhe da sessão traz `phase`, `brief_version`, `milestones_total`, `milestones_done` e `next_milestone`; cada turno traz `mode`, `brief_version` e `milestone`.

## Uso e custo {#usage-and-cost}

O Orbit registra toda chamada ao modelo feita pelo builder: o provedor e o modelo, para que a chamada serviu (um passo de chat ou uma compactação de histórico) e seus tokens em quatro classes (entrada na tarifa cheia, entrada em cache, escrita em cache, saída). O registro contém apenas contagens e identificadores, nunca o texto do prompt ou da resposta.

### Preços de modelos {#model-prices}

Os preços são **por milhão de tokens**, em USD, para entrada, entrada em cache, escrita em cache e saída. Eles aparecem em **Integrations**, **AI Builder**, no card **Model prices**.

- **OpenAI e Anthropic.** Os modelos e seus preços de tabela vêm de um catálogo que acompanha o Orbit e muda apenas com uma release do Orbit; o Orbit nunca busca preços. O card os mostra somente leitura, com a data em que foram conferidos nas páginas de preços dos provedores, e a API de preços recusa escrevê-los. Um modelo pode ter preços por tamanho de prompt: o Claude Haiku 5.5 custa cinco vezes mais quando o prompt (entrada, entrada em cache e escrita em cache da chamada) passa de 100,000 tokens, e cada chamada é cobrada na faixa em que seu prompt se enquadra. Uma release também pode trazer um preço que começa em uma data posterior; o card o mostra com essa data.
- **Servidores compatíveis com OpenAI.** Seus modelos não têm preço de tabela, então um superadmin informa uma linha por modelo no mesmo card. Quando um preço opcional (entrada em cache, escrita em cache) está vazio, esses tokens são cobrados ao preço de entrada.

O card também lista os modelos usados nos últimos 30 dias que não têm preço: modelos compatíveis com OpenAI sem linha, e modelos OpenAI ou Anthropic que não estão no catálogo.

O custo de uma chamada é calculado uma vez, quando a chamada é registrada, e armazenado com ela. Uma mudança de preço (uma nova release, ou uma linha editada de um modelo compatível com OpenAI) afeta apenas chamadas novas; não reescreve o histórico.

**"No price set"** significa que o modelo de uma chamada não tinha preço quando a chamada foi feita. Essa chamada não tem custo: não é contada como zero, não interrompe a chamada e não conta para os orçamentos de custo. Um total que mistura chamadas com e sem preço é mostrado como o valor conhecido mais o número de chamadas sem preço, nunca como um valor completo.

Os números são estimativas a partir de preços de tabela e das suas próprias linhas. Não são uma fatura: descontos, impostos e o arredondamento do próprio provedor não estão incluídos, então compare com a cobrança do provedor antes de confiar neles.

### Moeda {#currency}

Todos os preços, custos e orçamentos em dinheiro estão em USD, a moeda em que os dois provedores publicam; ela não pode ser alterada. Uma instalação que usava outra moeda é movida para USD uma vez, quando o Orbit inicia nesta versão: os números dos orçamentos de custo são mantidos como estavam, e o card **Costs** pede ao superadmin que os revise até que o card seja salvo. Os custos já registrados não são convertidos, e o relatório de uso mostra um aviso quando a moeda mudou dentro ou depois do período selecionado.

### Orçamentos de custo {#cost-budgets}

O card **Costs** tem dois orçamentos opcionais em dinheiro, ao lado dos orçamentos de tokens: um por sessão e um por usuário por mês civil (UTC). `0` significa sem limite em dinheiro. Eles são verificados antes de cada chamada ao modelo contra o custo já registrado, então a chamada que ultrapassa o limite é a última. Chamadas sem preço não contam, então um orçamento de custo não limita um modelo que não tem preço (um modelo compatível com OpenAI sem linha); o card avisa quando um orçamento de custo está definido e o modelo em uso não tem preço. Os orçamentos de tokens sempre se aplicam.

Quando um turno para por causa de um orçamento, o chat diz qual deles (sessão ou mês, tokens ou custo).

### Onde é exibido {#where-it-is-shown}

- **No chat.** Cada passo concluído mostra seus tokens e custo em uma linha. Ao abri-lo, aparece o recibo: chamadas ao modelo, tokens por classe, custo, tempo de trabalho, arquivos alterados, builds e o modelo.
- **Na sessão.** Uma faixa sob o cabeçalho da página mostra o total da sessão e, para cada orçamento definido, quanto dele foi usado.
- **No relatório de uso** (`/dashboard/builder/usage`, com link a partir da página de apps, de uma sessão e do card **Costs**). Ele mostra um período de até 366 dias, agrupado por dia, modelo, propósito (chat, planning ou compaction) ou sessão, com os totais, a parcela de tokens gasta na compactação do histórico e um download em CSV com uma linha por chamada ao modelo. Os dias são contados em UTC. Um superadmin vê o uso de todos os usuários, pode agrupar por usuário e pode selecionar um usuário para ver apenas o dele. Todos os demais veem apenas o próprio uso.

O uso por usuário é informação sobre a atividade de uma pessoa. Somente superadmins podem ler o uso de outros usuários, e o título de uma sessão é mostrado no relatório apenas ao dono da sessão.

### API {#api-1}

- `GET /dashboard/api/builder/catalog` (qualquer usuário autenticado): o catálogo de modelos: `currency`, `reviewed_at` e, por provedor, os modelos com `deprecated` e seus `prices`, cada um com `effective_from` e `tiers` (`max_prompt_tokens`, `0` significando sem limite, e os quatro preços como strings decimais, `null` quando cobrado ao preço de entrada).
- `GET`/`PUT`/`DELETE /dashboard/api/builder/prices` (superadmin): a tabela de preços dos modelos compatíveis com OpenAI. Uma linha de preço tem `provider`, `model`, `input_per_mtok`, `output_per_mtok` e os opcionais `cached_input_per_mtok` e `cache_write_per_mtok`, como strings decimais. Uma escrita ou exclusão para `openai` ou `anthropic` é recusada com `prices of catalog providers cannot be changed`.
- `GET /dashboard/api/builder/sessions/{id}/usage` (dono da sessão): totais, orçamentos em uso e um recibo por turno.
- `GET /dashboard/api/builder/usage?from&to&group_by=day|user|model|purpose|session` e `GET /dashboard/api/builder/usage.csv?from&to`: o relatório e sua exportação. `from` e `to` são dias UTC (`YYYY-MM-DD`), ambos inclusivos; o padrão são os últimos 30 dias. Um superadmin pode acrescentar `user_id`; `group_by=user` é exclusivo de superadmin. A exportação é recusada acima de 100000 linhas.

O dinheiro é representado em micros inteiros (1 USD = 1,000,000 micros) em `cost_micros`; `null` significa sem preço.

## Modelo de isolamento {#isolation-model}

O que os manifests fornecidos aplicam:

- O builder não alcança o Postgres, a API do Kubernetes, os metadados da nuvem nem a internet. Seu único par alcançável é o registry proxy (Compose: rede `internal: true`; Kubernetes: NetworkPolicy).
- O builder não possui chave de LLM, chave do GitHub nem chave do Render. Seu ambiente contém apenas suas próprias configurações e `BUILDER_SHARED_SECRET`. Os passos de build rodam com um ambiente montado do zero a partir de uma lista de permissão (sem variáveis herdadas), de modo que o segredo compartilhado não chega ao código que o agente pode influenciar.
- Os comandos de build são listas de argumentos fixas executadas diretamente, nunca por um shell: `npm ci` (ou `npm install` quando o lockfile mudou, com `--ignore-scripts`), `npx tsc -b`, `npm run lint --if-present` e `npx vite build`. Cada passo tem um timeout e todo o grupo de processos é encerrado quando o timeout é atingido.
- Os caminhos de arquivo são resolvidos e rejeitados se saírem do diretório da sessão ou apontarem para `.git`, `node_modules` ou `dist`. Apenas arquivos de texto são gravados, dentro de limites de tamanho por arquivo e por sessão.
- O builder roda como usuário não root, com sistema de arquivos raiz somente leitura e todas as capabilities removidas. No Kubernetes, ele também não tem token de service account.
- As requisições do Orbit para o builder carregam um token assinado que expira após 60 segundos e é vinculado à sessão, ao método e ao caminho. O proxy aceita apenas `GET` e `HEAD`.
- O registry proxy envia um token de registro privado somente ao seu próprio upstream e se recusa a enviá-lo a um upstream `http` simples, a menos que o host seja loopback.
- O registry proxy encaminha apenas os dois endpoints de leitura de que o npm precisa para instalar: metadados de pacote (`/<name>`, `/@scope/<name>`, `/@scope%2F<name>`) e tarballs (`/<name>/-/<file>.tgz`, `/@scope/<name>/-/<file>.tgz`). Todo o resto, incluindo o namespace `/-/...` do próprio registro (`/-/whoami`, `/-/npm/v1/tokens`, busca, audit, dist-tags), recebe `403` sem chegar ao upstream, de modo que o código de build não pode usar o token do registro privado para endpoints de conta ou de token.

O que ele **não** protege:

- **Um builder compartilhado para todas as sessões: trate o builder como single-tenant.** Todas as sessões rodam no mesmo container, sob o mesmo usuário (uid 1000), no mesmo volume e no mesmo cache do npm. Os passos de build apenas mudam o diretório de trabalho para a raiz da sessão; não há uid, chroot nem namespace por sessão. Uma dependência maliciosa ou um script de build alvo de prompt injection (a configuração do Vite, um script do npm) rodando na sessão de um usuário pode ler ou modificar os arquivos de outra sessão em `/work`, inclusive código não publicado, e pode envenenar o cache compartilhado do npm (`/work/.npm-cache`) para instalações posteriores. O design pressupõe que uma instalação pertence a uma empresa cujos usuários confiam uns nos outros; ele **não** é isolamento entre usuários hostis nem entre clientes. Rode um builder por tenant se isso importar para você. O daemon se marca como não dumpable no Linux, então um passo de build não consegue ler `BUILDER_SHARED_SECRET` em `/proc/<daemon pid>/environ` nem se anexar ao daemon; isso protege o segredo, não os arquivos das outras sessões.
- **O código que o agente escreve ainda é executado.** `npm run lint` e a configuração do Vite são arquivos que o agente pode editar, então podem executar comandos arbitrários como o usuário do builder. O raio de impacto é o container: nenhum segredo no ambiente, apenas `/work` e `/tmp` graváveis e os limites de rede acima.
- **Os limites de disco são flexíveis.** Todas as sessões compartilham um volume (`/work`). O builder limita cada raiz de sessão a 1 GiB em disco (incluindo `node_modules`, `dist`, `.git` e `.orbit`): o tamanho é medido a cada 5 segundos enquanto um passo de build roda, o grupo de processos do passo é encerrado quando passa do limite, e uma sessão acima do limite após um passo faz esse passo falhar e perde `node_modules/` e `dist/` (o próximo `install` e `build` os recriam). O cache compartilhado do npm (`/work/.npm-cache`) é esvaziado quando passa de 2 GiB e nenhum passo está rodando. Esses limites são constantes no builder, não configurações. Eles não são uma cota: um passo pode ultrapassar o limite pelo que grava em 5 segundos, e o código rodando em um passo pode gravar fora da sua sessão (em qualquer lugar de `/work`, em `/tmp`) porque toda sessão roda como o mesmo usuário. Dimensione o volume com folga e monitore o uso.
- **Os limites de CPU e memória vêm do runtime de containers, não do builder.** O processo do builder não define limites de recursos por conta própria. Se você o rodar fora de um container, apenas o timeout dos passos e o limite de saída se aplicam.
- **O proxy confia nos pacotes públicos.** O proxy encaminha o que o registro npm servir. Não há lista de pacotes permitidos, e `--ignore-scripts` é a única proteção contra scripts de instalação.
- **Comprometimento do segredo compartilhado.** Quem possuir `BUILDER_SHARED_SECRET` pode chamar o builder e gerar tokens de preview. Proteja-o como qualquer outra credencial e faça a rotação atualizando o Orbit e o builder juntos.
- **O Orbit detecta o isolamento de rede, não o cria.** Fora dos manifests Helm, Kustomize e Compose fornecidos, o Orbit não cria nenhum isolamento de rede, e mesmo com esses manifests o isolamento é aplicado pela plataforma (uma rede `internal: true`, uma NetworkPolicy aplicada pelo CNI), não pelo Orbit nem pelo builder. Se a plataforma não aplica o que o manifest declara, o manifest instala normalmente e o builder **não fica isolado**, sem nenhum erro. Em qualquer outra plataforma (Swarm, ECS/Fargate, Nomad, Podman, `docker run` simples, Easypanel...) você precisa criar o isolamento com o mecanismo da própria plataforma e verificá-lo de dentro do builder antes de habilitar o recurso. O builder traz um [autoteste de rede](#network-self-test) que informa o que ele alcança em `GET /dashboard/api/builder/status`; `verified` significa apenas "os destinos canário configurados estavam inacessíveis na última verificação", não "o builder não alcança mais nada", e um builder comprometido poderia informá-lo incorretamente. Você também pode verificar manualmente (veja [Ressalvas de implantação](#deployment-caveats)).
- **Namespaces de rede por passo de build não estão disponíveis com o contexto de segurança fornecido.** Dar a `typecheck`, `lint` e `build` um namespace de rede vazio exige `unshare`/`clone` com flags de namespace. Com seccomp `RuntimeDefault`, todas as capabilities removidas e uid 1000 (o que o chart define), essa chamada falha com `EPERM`; só funciona com um perfil seccomp irrestrito ou customizado ou com `CAP_SYS_ADMIN`, que o builder não usa. Verificado em um daemon Docker local, não em um nó Kubernetes. Veja `.specs/features/builder-network-isolation/t2-feasibility.md` no repositório.
- **O DNS é um canal de exfiltração no Kubernetes.** A NetworkPolicy do builder permite a porta 53 para o `kube-dns`, porque o builder alcança o registry proxy pelo nome do Service. O resolvedor do cluster encaminha os nomes que não são dele para resolvedores upstream, então o código em um passo de build pode vazar dados consultando nomes sob um domínio controlado pelo seu autor (por exemplo `<data>.attacker.example`), mesmo que não consiga abrir uma conexão com a internet. Os dados alcançáveis dessa forma são o que o passo de build consegue ler: os arquivos de sessão em `/work`, incluindo outras sessões (veja acima). Remover a regra de DNS exigiria que o builder alcançasse o proxy por IP (um `clusterIP` fixo no Service do proxy, ou `hostAliases` com esse IP), o que depende do CIDR de Services de cada cluster e não foi testado, então o chart não faz isso. Opções se isso importar para você: uma política que entenda DNS e resolva apenas nomes do cluster (Cilium `toFQDNs`, ou um plugin de view ou política do CoreDNS para o namespace do builder), ou um `clusterIP` fixo mais `hostAliases` no seu próprio overlay e nenhum egress na porta 53. No Docker Compose, o builder fica em uma rede `internal: true`; se o resolvedor embutido do Docker encaminha nomes externos para containers em redes somente internas depende da versão do Docker e não foi verificado aqui.
- **Um escopo privado que não está configurado vai para o registro público.** Um escopo de pacote sem entrada `@scope=URL` em `REGISTRY_PROXY_UPSTREAMS` é resolvido no upstream padrão (o npm público, por padrão), e o proxy não consegue distingui-lo de um escopo público como `@types`. Se um operador esquecer ou digitar errado um escopo privado, um atacante que tenha publicado um pacote com esse nome no registro público poderia fazê-lo ser instalado (dependency confusion), incluindo scripts de instalação. Liste todos os escopos privados explicitamente e registre o escopo no registro público quando a organização for dona dele.
- **Redirecionamentos de tarball para outro host são recusados.** O proxy segue um redirecionamento apenas para um host que seja ele próprio um upstream configurado, e responde `403` caso contrário. Um registro privado que sirva tarballs de outro host (um CDN ou armazenamento de objetos) falhará na instalação até que esse host seja alcançável por outro meio. Não foi verificado aqui se os registros em uso redirecionam dessa forma.
- **Registros privados com escopo são limitados.** O proxy escolhe o upstream pelo primeiro segmento do caminho da requisição. Um registro com escopo cujas URLs de tarball não começam com `/@scope/` (por exemplo, um servido sob um caminho base, como `/reg/`) cai no upstream padrão e as instalações falham com `E404`. Isso foi reproduzido com o Verdaccio; espera-se que outros registros servidos sob um caminho base (Artifactory, Nexus) e o GitHub Packages se comportem da mesma forma, mas não foram testados. Apenas registros que servem tarballs no caminho raiz `/@scope/...` são suportados.

### Autoteste de rede {#network-self-test}

O Orbit não cria isolamento de rede, então o builder o verifica. De dentro do próprio container, que divide a rede com os passos de build, ele tenta conexões TCP simples a destinos que **devem estar bloqueados** (canários) e ao único destino que **deve funcionar** (o registry proxy, o controle positivo). Roda uma vez na inicialização e depois a cada 5 minutos. Não tem código específico de plataforma: não sabe o que cria o isolamento, só o que consegue alcançar.

| Canário | O que tenta | Configuração |
|---------|-------------|--------------|
| `public` | `1.1.1.1:443`, um endereço público | `BUILDER_CANARY_PUBLIC_ADDR` / `builder.networkCheck.publicAddr`; `off` desativa |
| `orbit` | O Service do Orbit (o chart e a base do Kustomize já definem) | `BUILDER_CANARY_ORBIT_ADDR`; nas outras plataformas defina você, com o endereço em que o Orbit responde visto da rede do builder |
| `extra-1`, `extra-2`, ... | Até 8 `host:port` a mais que devem estar inacessíveis (por exemplo o seu banco) | `BUILDER_CANARY_EXTRA_ADDRS` / `builder.networkCheck.extraAddrs` |
| `control` | O registry proxy, derivado de `BUILDER_NPM_REGISTRY` | nenhuma; ele precisa estar **acessível** |

Cada verificação envia só um handshake TCP (timeout de 3 segundos) e fecha a conexão na hora: nenhum byte é escrito e nenhuma credencial é usada. Hosts e portas nunca aparecem nos logs nem na API, só os ids dos canários acima.

**O nome de um canário precisa resolver a partir do builder.** Se o nome de um canário não resolve, o builder não consegue distinguir nome errado de isolamento (numa rede interna do Docker o resolvedor dá a mesma resposta aos dois), então esse canário não é testado: ele nunca falha e não conta para `verified`. O builder registra um aviso no log com o id do canário quando isso acontece. Aponte `BUILDER_CANARY_ORBIT_ADDR` para um nome que o resolvedor da plataforma responde (no Kubernetes, o nome do Service do Orbit que o chart define); no Compose o nome `orbit` não resolve de propósito, por isso não há canário `orbit` lá e o canário `public` faz o trabalho.

| Estado | Significado |
|--------|-------------|
| `verified` | Nenhum canário foi alcançado, o controle positivo funcionou e pelo menos um canário recebeu uma negativa definitiva (recusado, inalcançável, ou filtrado depois de o nome resolver). Um canário cujo nome não resolve não foi testado e não conta. |
| `failed` | Pelo menos um canário foi alcançado: o builder **não** está isolado dele. Razão `reachable`. |
| `unverified` | A verificação não consegue provar o isolamento. Razões (na resposta de health e nos logs do builder; o Orbit lê só o estado e trata um builder que não informa nada, como uma versão antiga, como `unverified`): `not_run` (nenhuma verificação terminou), `no_canary`, `no_control` (nenhum registry configurado), `control_failed` (o proxy está inacessível: tudo bloqueado, ou o proxy caiu), `inconclusive` (nenhum canário recebeu negativa definitiva: só erros locais, ou nomes que não resolvem), `stale` (o último resultado tem mais de dois intervalos). |

**Onde ver.** `GET /dashboard/api/builder/status` devolve `available` e `reason` a todo usuário logado, e `network_isolation` (`verified`, `unverified` ou `failed`) só a um superadmin, que também vê um banner na página do builder quando o estado não é `verified`. O estado é lido da resposta de health do builder a cada requisição; o Orbit não guarda cópia, então todas as réplicas concordam.

**Exigir o resultado.** Por padrão o resultado só é informado. Defina `BUILDER_REQUIRE_NETWORK_ISOLATION=true` no Orbit (Helm: `builder.requireNetworkIsolation`) para tornar o builder indisponível quando o estado não for `verified`: `available` vira `false` com a razão `network_isolation_unverified` ou `network_isolation_failed`, e novas sessões, mensagens, reversões e anexos de backend respondem `503`. Um turno que já está rodando **não** é interrompido, porque uma verificação pode oscilar por um instante e interromper um turno perde o trabalho do usuário. Instalações em que a verificação é inconclusiva de propósito (sem internet, rede incomum, Easypanel) devem deixar desligado.

**O que `verified` não significa.** Apenas que os canários configurados estavam inacessíveis na última verificação. Não prova que o builder não alcança mais nada, não cobre UDP nem exfiltração por DNS, e um builder totalmente comprometido poderia informar `verified`. Ele detecta isolamento ausente ou mal configurado, que é a falha comum (veja o caso do EKS Auto Mode em [Ressalvas de implantação](#deployment-caveats)).

**Resultados medidos.** O binário do builder foi executado em containers Alpine num daemon Docker local e a linha de log dele foi lida; a resposta assinada de `/v1/health` foi coberta por testes unitários, não consultada:

| Rede | Resultado |
|------|-----------|
| `bridge` padrão (internet alcançável) | `failed`, canário `public` alcançado |
| Rede `--internal` mais um container proxy | `verified` |
| `--network none` | `unverified`, razão `control_failed` |

Numa plataforma em que os manifests entregues se aplicam (Compose, Helm, Kustomize) você não define nada e recebe os padrões. Nas demais, defina as três variáveis de canário no container do builder, crie o isolamento com o mecanismo da sua plataforma e leia `GET /dashboard/api/builder/status`.

### Passos de código offline {#offline-steps}

O builder executa código que o agente escreveu em três passos: `typecheck` (`tsc -b`), `lint` (`npm run lint`) e `build` (`vite build`). Nenhum deles precisa de rede, porque as dependências já estão instaladas. Com `BUILDER_OFFLINE_STEPS` ligado, esses três passos rodam por um helper que primeiro restringe o `connect` e o `bind` TCP com o [Landlock](https://docs.kernel.org/userspace-api/landlock.html), um módulo de segurança do Linux, e depois executa o comando real. A restrição é herdada por todo processo que o passo inicia e não pode ser removida por eles. Não exige capability extra nem mudança no perfil seccomp: o container mantém `drop: [ALL]`, o seccomp padrão, `runAsNonRoot` e o sistema de arquivos raiz somente leitura. O passo `install` nunca é restringido: ele precisa alcançar o registry proxy.

| Valor | Comportamento |
|-------|---------------|
| `off` (padrão, também vazio) | Os passos rodam como antes. |
| `auto` | Usa a restrição onde o host suporta. Onde não suporta, roda os passos sem restrição e registra um aviso na inicialização. |
| `on` | Exige a restrição. Onde o host não consegue fornecê-la, os três passos de código falham com `offline_unavailable` (HTTP 424, um problema de ambiente que o agente mostra ao usuário, não algo que o modelo possa corrigir). |

Na inicialização o builder pergunta ao kernel a versão do ABI do Landlock (as regras TCP exigem a versão 4 ou mais nova, Linux 6.7+) e então **prova** que a restrição funciona: abre um listener em loopback, confere que uma conexão simples funciona e confere que a mesma conexão pelo helper é recusada com `EACCES`. Só então o estado é `active`. O resultado (`off`, `active` ou `unavailable`) é registrado uma vez com um código de razão (`landlock_unavailable`, `landlock_abi_too_old`, `self_test_not_blocked`, `self_test_error`) e informado pela resposta de saúde do builder como `offline_steps`.

**Isto é defesa em camadas, não isolamento de rede.** As regras de rede do Landlock cobrem **só TCP**:

- **Todo protocolo que não seja TCP fica fora**: UDP (incluindo DNS para o resolvedor), SCTP, ICMP e sockets Unix. O código de um passo ainda pode enviar datagramas UDP, o canal de DNS descrito em [O que ele não protege](#isolation-model). O isolamento da plataforma e o [autoteste de rede](#network-self-test) continuam necessários.
- Depende do kernel: Linux com regras de rede do Landlock (6.7 ou mais novo), em amd64 ou arm64. Medido num cluster de dev do EKS Auto Mode: Landlock ABI 7 a partir de um pod com o securityContext do chart. É um recurso só de Linux; em qualquer outro host o estado é `unavailable`.
- **Risco de compatibilidade.** Um projeto cujo `lint` ou `build` busca algo na rede durante o passo (por exemplo, um plugin do Vite que baixa uma fonte) falha com `EACCES` onde antes funcionava. Downloads na instalação já falham com `--ignore-scripts`; os feitos no build são a superfície nova. Por isso o padrão é `off`.

**Medido.** Num container com as flags do chart (uid 1000, todas as capabilities removidas, raiz somente leitura, seccomp padrão), o template padrão instalou normalmente e depois `tsc -b`, `npm run lint` e `vite build` pelo helper terminaram com `0` e geraram o bundle, enquanto uma conexão TCP do mesmo helper falhou com `EACCES` e a mesma conexão sem o helper funcionou.

Defina com `BUILDER_OFFLINE_STEPS` no builder (Helm: `builder.offlineSteps`, Compose: `BUILDER_OFFLINE_STEPS` no `.env`, Kustomize: faça patch do env no seu overlay).

## Segurança do preview {#preview-security}

O preview serve uma saída estática gerada a partir de código não confiável, portanto não deve rodar com os privilégios do dashboard. Três medidas são aplicadas em conjunto:

1. Toda resposta do preview carrega `Content-Security-Policy: sandbox allow-scripts allow-forms allow-popups allow-modals`, o que dá à página uma origem opaca mesmo que ela seja aberta em sua própria aba.
2. O dashboard o incorpora em um `<iframe sandbox="allow-scripts allow-forms allow-popups allow-modals">` **sem** `allow-same-origin`.
3. O cookie de sessão do dashboard é `HttpOnly`, `SameSite=Strict` e `Path=/dashboard`, então o navegador não o envia a partir da origem opaca.

Como o frame em sandbox não tem cookie, a rota do preview autentica com um token assinado de curta duração. O dashboard solicita um com `POST /dashboard/api/builder/sessions/{id}/preview-token`. O token é um HMAC (com chave `BUILDER_SHARED_SECRET`), válido por 10 minutos e vinculado ao id da sessão e ao id de usuário do dono. Ele trafega no **caminho** da URL, não em um cookie nem em query string: a URL do iframe é `/dashboard/api/builder/sessions/{id}/p/{token}/`. O preview é construído com uma base relativa do Vite (`--base ./`), então `./assets/...` resolve sob o mesmo prefixo `/p/{token}/` e scripts e folhas de estilo também são autorizados; o proxy não define nenhum cookie. Como o token está no caminho, o Orbit oculta esse segmento (`/p/***/`) nos logs de requisição e não envia `Referer` (`Referrer-Policy: no-referrer`); mantenha-o fora de qualquer outro log que você adicione na frente do Orbit (reverse proxy, CDN) ou o token fica exposto durante seus 10 minutos de validade. Um token de outra sessão, de outro usuário, ou um token expirado ou forjado recebe `401` e nada é encaminhado. O token, o cookie do dashboard e qualquer header `Authorization` nunca são encaminhados ao builder. Apenas `GET` e `HEAD` são aceitos, e a rota substitui o `X-Frame-Options: DENY` do dashboard por `SAMEORIGIN` para que o dashboard possa incorporá-lo.

O app previsualizado se comunica com a API REST do app de backend como qualquer outro frontend. A política de CORS da API REST permite qualquer origem sem credenciais, então a página de origem opaca pode chamá-la com um header `Authorization`. O armazenamento do navegador (`localStorage`) não está disponível em uma origem opaca, então o template padrão recorre à memória para o armazenamento do token do cliente Orbit; o login não persiste entre recarregamentos do preview. Isso afeta apenas o preview, não o app publicado.

O primeiro design carregava o token em um cookie com escopo de caminho; ele foi substituído em 2026-10-27 porque os navegadores não enviam cookies de forma confiável a partir de um iframe em sandbox (origem opaca), então scripts e folhas de estilo retornavam `401` e a página ficava em branco. Consequências para os apps gerados: o roteador do template é um `HashRouter` (o app é servido sob um caminho que muda), e URLs absolutas `/something` no código não resolvem no preview (importe os assets de `src/` ou use caminhos relativos). O app publicado é construído com a base padrão `/` do Vite e não é afetado. Verifique o preview em um navegador real na sua própria implantação.

## Sincronização com o GitHub {#github-sync}

Desativada por padrão. Um superadmin a ativa em **Integrations → AI Builder → Save AI Builder projects to GitHub** (`github_sync`: `auto` ou `off`).

- **O que faz.** Com `auto`, um novo projeto recebe um repositório privado na organização do GitHub onde o GitHub App está instalado, com o nome do projeto. Um projeto com nome digitado pelo usuário o recebe na hora; um sem nome o recebe quando o plano é aprovado, com o título do plano, porque um repositório não pode ser renomeado sem mudar a URL. Um projeto sem repositório quando um plano é aprovado (por exemplo, criado enquanto o sync com o GitHub estava desligado) recebe um nesse momento. Com o planejamento em modo `suggested` ou desligado não há fase de briefing: o repositório é criado junto com o projeto, com o título que o Orbit escolheu, e esse título é mantido (um plano aprovado depois não o renomeia). Repositórios que já existem mantêm o nome. Cada turno é salvo como um commit no branch `orbit/work`. O `main` é criado com o primeiro commit (de template) do projeto quando o repositório é espelhado pela primeira vez e, depois disso, não se move até o Publish.
- **O Postgres continua sendo a fonte da verdade.** O repositório é um espelho. Se o GitHub estiver lento, com rate limit ou fora do ar, o turno ainda é concluído e o repositório é marcado como atrasado; um runner em segundo plano no worker do builder (consultando a cada poucos segundos) o atualiza com backoff. Após falhas repetidas, o repositório é marcado como `failed`; se o branch foi alterado no GitHub fora do Orbit, ele é marcado como `diverged` e o Orbit para de gravar nele. Um repositório `diverged` volta a `pending` quando `orbit/work` está novamente no commit que o Orbit gravou por último (o usuário reconciliou no GitHub) e uma sincronização é solicitada; o Orbit apenas lê o GitHub para essa verificação e nunca força. O rate limit secundário do GitHub (uma resposta `Retry-After`) pausa todas as sincronizações pelo tempo indicado; ele não é reportado como falha de permissão. Uma árvore de turno que o builder não consegue ler é tentada novamente e armazenada como `internal_error`. O cabeçalho do builder mostra um chip do repositório, avisos para esses estados e as ações aplicáveis: **Create GitHub repository** (pede o nome, sugerido a partir do título e verificado no GitHub; após uma criação que falhou, mantém o nome que foi escolhido), **Retry sync** (um repositório `failed` que existe no GitHub) e, para um `diverged`, **Check and resume sync** (o aviso indica o commit em que `orbit/work` deve ser colocado de volta). Se a divergência foi encontrada na primeira cópia, o Orbit não tem commit registrado para comparar, então a sincronização nunca pode ser retomada ali: o cabeçalho oferece **Create a new repository**, que dá ao projeto um novo repositório e deixa o antigo no GitHub exatamente como está (o Orbit nunca o exclui nem o altera). Um repositório que foi **excluído no GitHub** é registrado como `failed` com `repo_not_found` (pela próxima sincronização, ou por **Check and resume sync** em um `diverged`); o cabeçalho então oferece **Create a new repository**, que descarta a linha e os registros de turno do Orbit referentes ao repositório antigo e preenche o novo repositório novamente a partir do histórico do próprio projeto. O Orbit consulta o GitHub mais uma vez antes de fazer isso, então um repositório que volta a responder é deixado em paz (`409 repo_exists`).
- **Somente organização.** Se o App estiver instalado em uma conta pessoal, o GitHub recusa a criação de repositório para ele e o projeto permanece salvo apenas no Orbit.
- **Publish com repositório.** O Publish sincroniza o espelho de forma inline, avança o `main` por fast-forward até o trabalho mais recente (`force:false`, de modo que nunca sobrescreve commits feitos fora do Orbit) e então cria o app de frontend, a deploy key e o serviço do Render. Publicar novamente avança o `main` por fast-forward de novo. As recusas são `409` com um `reason`: `no_repository` (nada criado ainda e nunca publicado; somente quando a sincronização é `auto` e o GitHub está pronto), `sync_off` (o projeto tem um repositório, mas a sincronização está desativada), `sync_failed`, `sync_diverged`, `sync_pending` (o espelho ainda está atrasado) e `remote_moved`.
- **Fluxo inalterado.** Um projeto **sem** uma linha de repositório mantém o publish anterior quando foi publicado antes de a sincronização existir, ou enquanto a sincronização está `off`: um commit por publish em um repositório criado naquele momento. Um projeto que **tem** uma linha de repositório é diferente: com a sincronização `off`, o Publish recusa com `sync_off` (enviaria um espelho desatualizado). Quando o lock do projeto está retido (pelo runner de sincronização ou por outro publish), um projeto com repositório responde `sync_pending`; `publish_in_progress` permanece para projetos sem um.
- **Rotas.** `POST /dashboard/api/builder/sessions/{id}/repo` cria o repositório (`201`; `400` para nome inválido; `409` com um `reason`; `502` para uma falha do GitHub; `500` quando o repositório foi criado no GitHub mas nenhuma linha pôde registrá-lo, o que é logado com o nome do repositório e o deixa no GitHub). Um nome digitado pelo usuário é usado como está (nome já usado resulta em `409 repo_name_taken`); sem nome, uma criação que falhou tenta novamente o nome que registrou e, caso contrário, a sugestão a partir do título é usada, com `-2`, `-3`... (até `-6`) quando já está em uso; o nome de repositório que o diálogo sugere já é esse nome livre. A mesma rota dá um novo repositório a um projeto cuja primeira cópia foi encontrada `diverged` sem commit registrado, e a um cujo repositório foi excluído no GitHub (`failed` com `repo_not_found`, confirmado por uma nova leitura do GitHub). `POST /dashboard/api/builder/sessions/{id}/repo/sync` solicita uma sincronização (`202`; `409` quando está diverged e `orbit/work` não está onde o Orbit o deixou, o que não grava nada; `502` com um motivo fixo quando o GitHub não pode ser lido para verificar isso, incluindo `repo_not_found` quando o repositório foi excluído). Ambas exigem acesso à sessão e compartilham o rate limit por usuário das demais rotas do AI builder (30 por minuto), porque a verificação de diverged lê o GitHub.
- **Métricas.** `builder_github_sync_total{result}` conta as passagens do runner e as sincronizações que o Publish executa de forma inline; `builder_github_sync_pending` é um valor de toda a instalação que cada réplica reporta, então agregue-o com `max`, não com `sum`; `builder_github_sync_duration_seconds`, `builder_github_write_requests_total` (conta toda escrita autenticada do cliente GitHub do Orbit, o que inclui a configuração do app de frontend e da deploy key, não apenas a sincronização do builder, então leia-o como uma diferença em torno de um turno); uma linha de log por passagem de sincronização. Um repositório atrasado por mais de 15 minutos registra um aviso, uma vez por réplica (o relógio reinicia quando o Orbit reinicia).
- **Deploy gradual (rolling).** A chave de lock do projeto mudou de `builder-publish:` para `builder-repo:`. Enquanto réplicas antigas e novas rodam juntas, dois publishes de um mesmo projeto podem se sobrepor; o GitHub permanece protegido porque o pai esperado é verificado e `force:false` é sempre usado.
- **Ainda não validado.** Isso foi testado apenas contra um GitHub falso. Não foram medidos os limites reais de escrita do GitHub, se um novo repositório vazio usa `main` por padrão, nem o `main` carregando commits feitos fora do Orbit. Uma atualização de branch que o GitHub recusa com `422` (por exemplo, uma regra de proteção de branch ou ruleset em `main` ou `orbit/work`) é tratada como "alterado fora do Orbit", porque a resposta não pode ser distinguida de um branch que se moveu sem ver a resposta real do GitHub; não está verificado se o GitHub responde dessa forma. Teste em uma organização de teste antes de habilitar para os usuários.

## Publicação {#publishing}

A publicação reutiliza o pipeline existente de apps de frontend. Quando a [sincronização com o GitHub](#github-sync) está ativada e o projeto tem um repositório, o Publish usa esse repositório em vez de criar um (veja abaixo); tudo nesta seção sobre um novo repositório se aplica então apenas a projetos sem um.

- **Primeiro publish.** O usuário informa opcionalmente um subdomínio. O Orbit verifica se o GitHub e o provedor de deploy estão configurados, cria um repositório privado, envia **um commit** contendo a árvore atual da sessão, cria o registro do app de frontend vinculado ao app de backend da sessão, configura a deploy key (como para qualquer app de frontend) e cria o site estático no Render. O template padrão é usado para o comando de build e o caminho de publicação.
- **Publicar novamente.** O Orbit envia mais um commit sobre o último publicado, e o auto-deploy do Render o constrói. Os turnos entre publishes **não** são enviados.
- **Histórico.** O GitHub recebe um commit por publish, não um por turno. O histórico por turno permanece na sessão.
- **O que fica de fora.** A árvore enviada e o ZIP nunca contêm `.git` ou `node_modules` (em qualquer profundidade), `dist` e `.orbit` na raiz do projeto, nem arquivos de ambiente (`.env`, `.env.local`, `.env.production` e similares, em qualquer capitalização e em qualquer profundidade), porque podem conter um segredo. `.env.example`, `.env.sample`, `.env.template` e `.env.defaults` são mantidos. Uma pasta chamada `dist` abaixo da raiz é código-fonte e é mantida. Coloque os valores de que o app precisa em tempo de build nas configurações de ambiente do provedor de deploy, não em um arquivo.
- **Falhas.** As pré-condições são verificadas antes de qualquer efeito colateral e respondem `409` com um `reason` (`github_not_configured`, `deploy_not_configured`, `template_not_deployable`, `template_unavailable`, `nothing_to_publish`, `turn_in_progress`, `publish_in_progress`, `remote_moved` e, com a sincronização do GitHub, `no_repository`, `sync_off`, `sync_failed`, `sync_diverged`, `sync_pending`). Se o branch foi alterado fora do builder (`remote_moved`), nada é enviado e o remoto nunca é sobrescrito. Um primeiro publish que falha depois que o código é enviado, mas antes de ser vinculado à sessão, arquiva o novo repositório e o app de frontend, de modo que uma nova tentativa começa limpa. Se o próprio repositório não existe mais (excluído, renomeado ou a instalação do GitHub perdeu o acesso), o publish falha com `502`, não com `remote_moved`. Uma falha do Render depois que o código está no GitHub deixa o app de frontend no lugar com status de deploy com falha, e a nova tentativa de deploy existente se aplica. A sessão nunca é modificada por um publish que falhou.
- **Sem GitHub ou Render.** O usuário ainda pode baixar o código-fonte como um ZIP (`GET /dashboard/api/builder/sessions/{id}/download.zip`).

## Dimensionamento {#sizing}

::: warning
Esses números vêm de uma única execução local com **builds roteirizados no template padrão**, não de sessões reais com LLM. Sessões reais instalam mais dependências e rodam mais builds. Meça novamente no seu próprio hardware e modelo antes de confiar neles.
:::

Medido em uma execução local com Docker, com o container limitado a 2 CPUs e 2 GiB, template padrão:

| Medição | Resultado |
|---------|-----------|
| Um build, pico de memória do container | cerca de 487 MiB |
| Três builds ao mesmo tempo, pico de memória do container | cerca de 1177 MiB |
| `node_modules` por sessão | cerca de 110 MB |
| Cache compartilhado do npm | cerca de 23 MB |

Os valores de memória são o `memory.peak` do cgroup, que inclui o page cache, então superestimam a memória que os processos realmente mantêm.

O que isso significa para os padrões:

- O builder permite `BUILDER_MAX_ACTIVE_SESSIONS` sessões ao mesmo tempo (padrão `4`, faixa de 1 a 1024). Acima disso ele responde `429`, e o Orbit mantém o turno como `queued` e mostra um estado de espera. Os manifests fornecidos não definem essa variável, então o padrão de 4 se aplica.
- Cada réplica do Orbit executa `BUILDER_WORKER_CONCURRENCY` turnos (padrão `2`), então **2 réplicas do Orbit podem enviar até 4 builds simultâneos**. Por esse motivo, o chart do Helm e o Component do Kustomize definem o limite de memória do builder como `4Gi` (request `512Mi`, limite de CPU `2`).
- O arquivo Compose usa `mem_limit: 4g` e `cpus: 2`, a mesma memória do chart do Helm. Ele foi dimensionado a partir da medição acima, não de sessões reais com LLM; ajuste-o, ou reduza `BUILDER_MAX_ACTIVE_SESSIONS`, com base nas suas próprias medições.
- Planeje o disco do volume de workspace em cerca de 110 MB de `node_modules` por sessão, mais os códigos-fonte e o cache compartilhado do npm. O volume padrão do Helm é `10Gi`.
- Os workspaces de sessão não são removidos automaticamente (veja [Limitações conhecidas](#known-limitations)).

Nada disso foi medido com sessões reais com LLM, com vários usuários ou com um template maior.

## Ressalvas de implantação {#deployment-caveats}

- **O Orbit não cria isolamento de rede fora dos manifests fornecidos.** Só o profile Compose, o chart Helm e o Component Kustomize fornecem isolamento, e a plataforma o aplica. Em qualquer outra plataforma você o cria com o mecanismo dela e o verifica (veja a [matriz de plataformas](#platform-matrix)) antes de habilitar o recurso.
- **Easypanel e Docker Swarm: o isolamento não foi verificado.** Não foi testado se o Easypanel respeita redes e profiles `internal: true` quando roda um app Compose, e o `easypanel.json` não define os serviços do builder. Não presuma que o builder esteja isolado do banco de dados ali. Se você o implantar no Easypanel ou no Swarm, verifique de dentro do container do builder que ele não alcança o Postgres nem a internet antes de habilitar o recurso.
- **A NetworkPolicy do Kubernetes precisa de um CNI que a aplique** (por exemplo Calico ou Cilium). Em um cluster cujo CNI ignora NetworkPolicy, as políticas do chart e do Component são aceitas e não fazem nada, e o builder não fica isolado. Isso foi observado em um cluster EKS Auto Mode: um pod sob uma política `deny-all` (Ingress e Egress) ainda alcançava a internet, o DNS do cluster e a porta do banco de dados, e nenhum objeto `PolicyEndpoint` foi criado. A causa no lado da AWS não foi encontrada. Teste o seu cluster antes de habilitar o builder: crie um namespace descartável, aplique uma política `deny-all`, inicie um pod e confirme que ele não alcança mais a internet nem a porta do seu banco.
- **O DNS nas NetworkPolicies pressupõe pods `kube-dns` em `kube-system`.** O chart permite DNS apenas para pods com o label `k8s-app=kube-dns` em `kube-system`. O EKS Auto Mode não tem esses pods: o DNS é gerenciado pela AWS e os pods usam um IP de resolvedor fixo (por exemplo `172.20.0.10`; o valor segue o CIDR de serviços do cluster). Onde a política é aplicada, o builder e o registry proxy perderiam o DNS ali. Descubra o resolvedor com `cat /etc/resolv.conf` dentro de qualquer pod (linha `nameserver`). Informe esse IP em `builder.networkPolicy.dns.cidrs` (por exemplo `["172.20.0.10/32"]`); ele é adicionado às duas policies, ao lado do peer padrão. Se um `ipBlock` que casa com o ClusterIP de um Service tem efeito depende do CNI e não foi verificado.
- **O builder é uma única réplica.** Seus workspaces ficam em um volume `ReadWriteOnce` e o Deployment usa a estratégia `Recreate`, então uma atualização ou a perda de um nó interrompe brevemente os builds em execução. O Orbit restaura as sessões a partir de snapshots do Postgres quando o volume é perdido.
- **Acesso do host no Compose.** `deploy/builder.compose.yml` é uma stack de desenvolvimento e avaliação com um encaminhador TCP `edge` para que um processo do host alcance o builder; não é um arquivo de produção. O profile de `docker-compose.yml` é a topologia de referência.

### Matriz de plataformas {#platform-matrix}

O Orbit roda em qualquer plataforma capaz de executar seus containers, mas fornece isolamento de rede apenas para Compose, Helm e Kustomize. Cada célula abaixo recebe uma etiqueta:

- **VERIFIED**: executado pelos mantenedores, com evidência abaixo.
- **DOCUMENTED**: decorre da documentação da própria plataforma ou dos manifests deste repositório; **não testado**.
- **UNKNOWN**: não determinado. Não confie nisso.

| Plataforma | O que cria o isolamento | Como verificar | Lacunas conhecidas |
|------------|-------------------------|----------------|--------------------|
| **Docker Compose** | Rede `internal: true` para o builder, com o proxy fazendo a ponte para uma rede de egress (o `docker-compose.yml` fornecido). **VERIFIED** em um arquivo Compose mínimo com a mesma topologia; o arquivo fornecido em si foi lido, não executado. | Rode um container de teste na rede interna: IP público, nomes externos e Orbit devem falhar, e o proxy deve responder. **VERIFIED.** | O encaminhamento do DNS embutido em redes internas só foi exercitado pelo teste (um nome externo não resolveu). Redes extras ou portas publicadas por um operador contornam o isolamento. |
| **`docker run` simples** | `docker network create --internal` com o container do proxy nela e em uma rede normal. **VERIFIED.** `--network none` também bloqueia tudo, **VERIFIED**, mas não deixa caminho até o proxy, então instalações não funcionam: topologia não suportada. | O mesmo teste. **VERIFIED.** | `--network host` e portas publicadas contornam o isolamento (**DOCUMENTED**). A rede `bridge` padrão não é isolada (**VERIFIED**: internet alcançável). |
| **Kubernetes** | NetworkPolicy mais um CNI que a aplique (as políticas fornecidas). **DOCUMENTED** (manifests). A aplicação é uma propriedade do cluster: não foi aplicada no cluster EKS Auto Mode descrito acima (relatado pelos mantenedores, não reproduzido no repositório). | Uma política `deny-all` descartável e um pod de teste (veja acima). | O CNI precisa aplicar; o seletor de DNS não casa com o EKS Auto Mode; o DNS é um canal de exfiltração. Se os CRDs de política `networking.k8s.aws` (instalados naquele cluster) são aplicados quando a NetworkPolicy padrão não é: **UNVERIFIED**. |
| **Docker Swarm** | Uma rede overlay criada com `--internal`, com o proxy ligado a ela e a uma rede de egress. **DOCUMENTED**, não testado. | O mesmo teste, como serviço avulso nessa rede. **UNKNOWN** se redes overlay internas se comportam como as bridge. | Routing mesh, portas publicadas e comportamento multi-nó: **UNKNOWN**. |
| **AWS ECS / Fargate** | Modo `awsvpc`: regras de egress do security group da task e o roteamento da subnet. **DOCUMENTED**, não testado. O Orbit não fornece task definitions. | Uma task avulsa no mesmo security group e subnet. Como fazer isso no Fargate sem `execute-command`: **UNKNOWN**. | O proxy precisa de um security group próprio com egress para a internet. O DNS do resolvedor da VPC continua alcançável a menos que seja bloqueado. Qualquer outro caminho de egress do Fargate: **UNKNOWN**. |
| **Nomad** | Depende do modo de rede e do CNI ou firewall escolhido pelo operador. **UNKNOWN**; não há política de egress embutida em que este repositório se apoie. | **UNKNOWN** além de rodar uma task de teste na mesma rede. | Definido pelo operador. |
| **Podman** | Uma rede criada com `--internal`, ou um pod sem rede mais um caminho até o proxy. **DOCUMENTED**, não testado. | O mesmo teste com `podman run`. | Backends de rede rootless (pasta, slirp4netns): **UNKNOWN**. |
| **Easypanel** | **UNKNOWN**: não foi testado se ele respeita redes `internal: true`, e o `easypanel.json` não define os serviços do builder. | **UNKNOWN**. Verifique de dentro do builder. | O builder não é fornecido para o Easypanel. |

**Evidência das células VERIFIED.** Um script Node que faz apenas `connect` TCP (sem enviar dados) em um daemon Docker local, classificando cada destino como alcançável, bloqueado (conexão recusada, inalcançável ou timeout após o nome resolver) ou não resolvível:

| Execução | IP público `1.1.1.1:443` | Nome externo | Nome do Orbit | Proxy (controle positivo) |
|----------|---------------------------|--------------|---------------|----------------------------|
| Rede `bridge` padrão | alcançável | alcançável | n/a | n/a |
| Rede `--internal` mais um container de proxy | bloqueado (`ENETUNREACH`) | não resolve | n/a | alcançável |
| `--network none` | bloqueado (`ENETUNREACH`) | não resolve | n/a | não resolve |
| Arquivo Compose com a topologia fornecida (builder só em uma rede `internal: true`) | bloqueado (`ENETUNREACH`) | não resolve | não resolve | alcançável |

Isso mostra o padrão de alcançabilidade no Docker e no Compose. Não diz nada sobre outras plataformas nem sobre o `docker-compose.yml` fornecido além da mesma topologia. Um teste é simples: de dentro da rede do builder, tente um `connect` TCP a um IP público, ao host e porta do seu banco e ao serviço do Orbit; os três devem falhar enquanto o proxy responde.

## Variáveis de ambiente {#environment-variables}

Orbit:

| Variável | Padrão | Onde é lida |
|----------|--------|-------------|
| `BUILDER_URL` | vazia (recurso desativado) | `internal/dashboard/builder_runtime.go` |
| `BUILDER_SHARED_SECRET` | nenhum, no mínimo 16 bytes | `internal/dashboard/builder_runtime.go` |
| `BUILDER_WORKER_CONCURRENCY` | `2` | `internal/agent/worker.go` |
| `BUILDER_REQUIRE_NETWORK_ISOLATION` | `false` | `internal/dashboard/builder_runtime.go`. `true` torna o builder indisponível para trabalho novo enquanto o autoteste de rede não estiver `verified` (veja [Autoteste de rede](#network-self-test)). |

Daemon do builder (`zeep-builder`):

| Variável | Padrão | Descrição |
|----------|--------|-----------|
| `BUILDER_SHARED_SECRET` | obrigatória, no mínimo 16 bytes | Mesmo valor do Orbit. O daemon encerra na inicialização se ela estiver ausente ou curta. |
| `BUILDER_ADDR` | `:8081` | Endereço de escuta. |
| `BUILDER_WORK_DIR` | `/work` | Diretório que contém um subdiretório por sessão. |
| `BUILDER_TEMPLATES_DIR` | `/opt/templates` | Diretório que contém os templates embutidos (`default`). |
| `BUILDER_MAX_ACTIVE_SESSIONS` | `4` | Sessões ativas simultâneas, de 1 a 1024. |
| `BUILDER_NPM_REGISTRY` | não definida | URL do registry repassada ao npm; defina-a com o registry proxy. Deve ser uma URL `http` ou `https`. O host e a porta são o nome e a porta do **Service** do proxy no seu deployment, então o valor varia: o Compose usa `http://registry-proxy:4873`, o Kustomize usa `http://zeep-orbit-registry-proxy:4873` e o Helm renderiza `http://<release>-registry-proxy:4873` para você. Se o proxy roda como um serviço gerenciado pelo próprio Orbit, use o nome e a porta desse Service (geralmente a porta `80`, o que significa sem `:4873`). O nome do Compose não existe no Kubernetes. |
| `BUILDER_NPM_CACHE` | `<BUILDER_WORK_DIR>/.npm-cache` | Cache do npm compartilhado, usado por todas as sessões. |
| `BUILDER_HOME` | `/tmp` | `HOME` dos passos de build. Deve ser um caminho absoluto. |
| `BUILDER_CANARY_PUBLIC_ADDR` | `1.1.1.1:443` | `host:port` público que o autoteste espera inacessível. `off` ou vazio desativa. |
| `BUILDER_CANARY_ORBIT_ADDR` | nenhum | `host:port` do Orbit visto do builder, esperado inacessível. O chart e a base do Kustomize já definem. |
| `BUILDER_CANARY_EXTRA_ADDRS` | nenhum | `host:port` extras separados por vírgula, esperados inacessíveis (no máximo 8). |
| `BUILDER_NETWORK_CHECK_INTERVAL` | `5m` | Período entre autotestes; no mínimo `30s`. Depois de um resultado `failed` o builder verifica de novo mais cedo (15 s, dobrando até este período), porque um pod recém-iniciado pode rodar a primeira verificação antes de a plataforma aplicar a política de rede ao novo IP; uma configuração realmente errada continua falhando. |
| `BUILDER_OFFLINE_STEPS` | `off` | `off`, `auto` ou `on`: executa `typecheck`, `lint` e `build` sem `connect` nem `bind` TCP (Landlock). Veja [Passos de código offline](#offline-steps). |

Registry proxy (`zeep-registry-proxy`):

| Variável | Padrão | Descrição |
|----------|--------|-----------|
| `REGISTRY_PROXY_ADDR` | `:4873` | Endereço de escuta. |
| `REGISTRY_PROXY_UPSTREAMS` | `https://registry.npmjs.org` | Upstreams separados por vírgula. Uma URL simples é o upstream padrão; `@scope=URL` é um upstream para aquele escopo. Se houver entradas, mas nenhuma for simples, pacotes sem escopo são rejeitados com `403`. |
| `REGISTRY_PROXY_TOKEN_<NAME>` | não definida | Bearer token para um upstream, enviado somente a esse upstream. `<NAME>` é `DEFAULT` para o upstream simples; para um escopo, é o escopo em maiúsculas, sem o `@` inicial e com todo caractere não alfanumérico substituído por `_` (`@my-org` vira `MY_ORG`). Recusado para um upstream `http` simples, a menos que o host seja loopback. O arquivo Compose, o chart e o Component passam apenas `REGISTRY_PROXY_TOKEN_DEFAULT` e `REGISTRY_PROXY_TOKEN_COMPANY`. |

## Limitações conhecidas {#known-limitations}

- **Sem hot reload.** O preview serve a saída do último build bem-sucedido e recarrega quando um build é concluído com sucesso. Não há Vite HMR.
- **Links diretos no app publicado retornam 404 no Render.** O app de frontend publicado é um site estático do Render e nenhuma regra de rewrite de SPA está configurada, então abrir uma rota do lado do cliente diretamente (sem passar pela página inicial) retorna `404`.
- **Sem limpeza de sessões órfãs.** Os workspaces de sessões que nunca são excluídas permanecem no volume do builder, e as sessões arquivadas mantêm seus snapshots no Postgres. Não há job de retenção.
- **Sem limite de sessões por usuário.** Um usuário pode criar sessões sem limite. Apenas os orçamentos de tokens e a capacidade do builder limitam o uso.
- **As rotas de configuração não são condicionadas a `BUILDER_URL`.** `GET`/`PUT /dashboard/api/builder/settings`, `/prompt` e `/prompt/versions`, `GET /dashboard/api/builder/templates` e `PATCH /dashboard/api/github/templates/{id}/builder` funcionam antes de um builder ser implantado, para que um superadmin possa preparar a configuração primeiro. As rotas de sessão respondem `503` até que `BUILDER_URL` seja definida.
- **Excluir uma sessão que tem um turno ativo a arquiva.** `DELETE /dashboard/api/builder/sessions/{id}` arquiva a sessão e destrói o workspace sem esperar o turno em execução. Os apps de frontend publicados não são afetados.
- **Um turno por vez em cada sessão.** Enviar uma mensagem enquanto um turno está em execução é rejeitado.
- **Uma réplica do builder.** Múltiplas instâncias do builder e containers por sessão não são suportados.
- **Suporte a providers.** `openai`, `openai_compatible` e `anthropic` são suportados. Um adaptador nativo para Gemini não está implementado. O endpoint compatível com OpenAI do Gemini é documentado pelo Google como beta; não foi verificado aqui se ele trata chamadas de ferramentas corretamente com este builder.
- **Provider Anthropic.** Os blocos de thinking do modelo não são reenviados entre os passos. O prompt caching é solicitado nas chamadas ao modelo de um turno (um breakpoint em nível de requisição com a entrada padrão de 5 minutos), de modo que cada passo lê o prompt do passo anterior pelo preço de entrada em cache; ele não é solicitado para o resumo de compactação do histórico, uma chamada única. O cache pertence ao workspace da chave de API, e um passo que começa mais de 5 minutos depois do anterior paga uma nova escrita no cache. Um modelo cujo prompt mínimo cacheável é maior que o prompt não usa cache (entrada em cache e escrita no cache permanecem em zero no relatório de uso).
- **O modelo de planejamento é do mesmo provider que o modelo de build.** Um modelo de planejamento de outro provider não é suportado: seriam necessárias duas chaves e dois orçamentos. É uma configuração por instalação, não por usuário ou sessão.
- **Prompt cache na troca de planejamento para build.** As ferramentas oferecidas diferem entre o modo de planejamento e o modo de build, então o cache de uma chamada de planejamento nunca foi reutilizável pelas chamadas de build. Em uma verificação local na Anthropic (um marco, uma execução com a configuração e outra sem), a primeira chamada de build não leu nada do cache em ambas as execuções e escreveu a mesma quantidade nele (dentro de 1%), então definir um modelo de planejamento não adicionou custo na troca.
- **O custo cobre apenas o builder.** O chat de backend "Build with AI" não é registrado no relatório de uso.
- **A sincronização com o GitHub exige uma organização.** Um GitHub App instalado em uma conta pessoal não consegue criar os repositórios do projeto.
- **Publicar exige GitHub e Render.** Outros destinos de publicação não são suportados.
- **Ainda sem alterações automáticas no backend e sem verificação de publicação em tabelas abertas.** As configurações `backend_approval_mode` e `publish_rls_gate` existem em `GET /dashboard/api/builder/settings`, mas apenas seus valores padrão são aceitos (`ask` e `warn`): `PUT` responde `400` para `auto` e `block`. Toda alteração no backend aguarda o usuário, e a publicação não lista nem recusa tabelas que qualquer pessoa pode ler; revise o acesso de cada tabela antes de publicar.
- **Reverter não reverte o brief.** Restaurar um turno anterior mantém todas as versões do brief e o progresso dos marcos. O `ORBIT_BRIEF.md` é restaurado junto com o código, e o próximo turno de build escreve o brief atual novamente.
- **Rodadas de perguntas por turno.** O limite de rodadas de perguntas conta por turno. Se um turno de planejamento termina antes do fim (por um orçamento ou um erro), a mensagem seguinte começa com uma nova cota.
- **Planejamento e providers reais.** Um turno plan-first em uma sessão que já fez build tem, no histórico, chamadas a ferramentas de escrita enquanto essas ferramentas não são oferecidas. Ambos os adaptadores enviam esse histórico sem alterações; como cada endpoint de provider real o trata foi verificado apenas com test doubles.

## Solução de problemas {#troubleshooting}

`GET /dashboard/api/builder/status` retorna `{"available": false, "provider_configured": ..., "reason": "..."}`. O dashboard mostra uma mensagem com base no `reason`. As verificações rodam nesta ordem, e a primeira que falhar é a reportada.

| `reason` | Significado | O que verificar |
|----------|-------------|-----------------|
| `not_configured` | O Orbit não tem um builder conectado: `BUILDER_URL` está vazia. | Defina `BUILDER_URL` e `BUILDER_SHARED_SECRET` em todas as réplicas do Orbit e reinicie. No Compose, inicie com `--profile builder`. No Helm, defina `builder.enabled=true`. Com o Kustomize, verifique se o Component está incluído no overlay. |
| `disabled` | O builder está conectado, mas **Enable AI Builder** está desativado nas configurações. | Um superadmin o ativa em **Integrations**, aba **AI Builder**. |
| `provider_not_configured` | O provider de modelo escolhido nas configurações do builder não é utilizável. | Na aba **AI**, verifique a linha do provider: ela deve estar ativada e ter um modelo e, para `openai`, uma chave de API; para `openai_compatible`, é necessária uma base URL; para `anthropic`, uma chave de API. |
| `model_not_in_catalog` | A linha do provider `openai` ou `anthropic` contém um modelo que não está no catálogo de modelos do Orbit, então suas chamadas não puderam ser precificadas. | Na aba **AI**, escolha um modelo da lista e salve. |
| `budget_not_configured` | Um limite de tokens é `0` (não definido), então todo turno terminaria com `budget_exceeded`. | Na aba **AI Builder**, defina o limite de tokens por sessão e o limite mensal de tokens por usuário com um valor maior que zero. Até lá o builder fica indisponível e **Create with AI** fica desativado. |
| `builder_unreachable` | O Orbit não obteve uma resposta saudável do builder. | Verifique se o container ou pod do builder está em execução, se `BUILDER_URL` resolve a partir do Orbit e se a rede (rede do Compose, ingress da NetworkPolicy a partir dos pods do Orbit na porta 8081) permite a passagem do Orbit. Um `BUILDER_SHARED_SECRET` diferente nos dois lados faz toda requisição falhar com `401`, o que também aparece como inalcançável. O endpoint de capacidade `GET /v1/health` exige um token assinado, então um `curl` simples nele responde `401`; use os logs do builder. Para uma probe de orquestrador, use `GET /healthz` na porta 8081: ele é público e responde um `ok` fixo (sem versão, capacidade ou dados de sessão), e apenas prova que o processo serve HTTP. |

Outros sintomas:

- **Um turno termina imediatamente com `budget_exceeded`.** Um orçamento foi atingido ou foi definido como `0` enquanto o turno estava em execução. O chat indica o orçamento que interrompeu o turno. Verifique os orçamentos de tokens da sessão e mensal (ambos devem ser maiores que zero) e, se definidos, os orçamentos de custo.
- **O custo aparece como "no price set".** Para um modelo compatível com OpenAI, ele não tem linha no card **Model prices**: adicione uma. Para OpenAI ou Anthropic, o modelo não está no catálogo: escolha um modelo do catálogo na aba **AI**. As chamadas já registradas continuam sem custo.
- **Um turno permanece `queued`.** O builder está na capacidade máxima (`BUILDER_MAX_ACTIVE_SESSIONS`), ou as réplicas do Orbit estão executando o número máximo de turnos (`BUILDER_WORKER_CONCURRENCY`). O turno começa quando uma vaga é liberada.
- **Um turno termina com um erro genérico.** Os usuários veem apenas uma mensagem genérica por design; o texto de erro do provider e do builder é registrado em log no servidor do Orbit, não retornado. Consulte os logs do servidor do Orbit.
- **O assistente diz que o registry do npm está inalcançável e para.** Antes de cada passo `install`, o builder faz uma probe em `GET <BUILDER_NPM_REGISTRY>/healthz` (3 segundos, sem credenciais). Um erro de conexão, uma falha de DNS, um timeout ou uma resposta `5xx` encerra o passo antes de o npm iniciar, instrui o assistente a não tentar de novo e não conta para `max_fix_iterations`. Qualquer outro status HTTP conta como alcançável. O builder registra em log a causa real (`registry_unreachable`, com o erro de DNS ou de conexão). Verifique se `BUILDER_NPM_REGISTRY` corresponde ao nome e à porta do Service do registry proxy no seu deployment e se o proxy tem um pod pronto, e então peça ao assistente para tentar de novo. A probe é ignorada quando `BUILDER_NPM_REGISTRY` está vazia.
- **`npm install` trava por minutos e falha com `getaddrinfo ENOTFOUND registry-proxy` (ou `Exit handler never called!`).** `BUILDER_NPM_REGISTRY` aponta para um host que não resolve a partir do pod do builder, geralmente o nome do Compose copiado para o Kubernetes. Verifique o valor real com `kubectl exec deploy/<builder> -- env | grep -i registry` e compare-o com `kubectl get svc | grep registry-proxy`. O valor pode vir de um ConfigMap ou Secret (`envFrom`) em vez do Deployment, então corrija-o onde ele é definido e reinicie o builder. Cada nova tentativa do assistente gasta tokens do modelo, então corrija o registry antes de pedir que ele tente de novo.
- **`npm install` falha com `E404` para um pacote privado.** Veja a limitação do registry com escopo em [Isolation model](#isolation-model) e verifique `REGISTRY_PROXY_UPSTREAMS` e o `REGISTRY_PROXY_TOKEN_<NAME>` correspondente.
- **O preview mostra `401`.** O token do preview expirou (10 minutos) ou pertence a outro usuário ou sessão. Recarregue a página da sessão.
- **O preview diz que está reconstruindo.** O builder perdeu a workspace (reinício sem `/work` persistente). Espere a reconstrução terminar, ou use **Reconstruir pré-visualização** se ela falhou. Se continuar falhando, peça ao assistente para corrigir o build.
