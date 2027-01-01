<div align="center">
  <img src="../docs/public/img/orbit-logo.png" alt="Zeep Orbit" width="200" />
  <p><strong>Vibe coding do jeito certo: apps criados por IA sobre um backend de verdade.</strong></p>

  <p>
    <a href="https://github.com/zeeplabs/zeep-orbit/actions"><img src="https://github.com/zeeplabs/zeep-orbit/actions/workflows/docker-publish.yml/badge.svg" alt="CI" /></a>
    <a href="https://github.com/zeeplabs/zeep-orbit/blob/main/LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License" /></a>
    <a href="https://go.dev/doc/devel/release"><img src="https://img.shields.io/badge/go-1.26+-00ADD8?logo=go" alt="Go" /></a>
    <a href="https://github.com/zeeplabs/zeep-orbit/releases"><img src="https://img.shields.io/github/v/release/zeeplabs/zeep-orbit" alt="Release" /></a>
  </p>

  <p>
    <a href="../README.md">🇺🇸 English</a> ·
    <a href="README.pt-BR.md">🇧🇷 Português (Brasil)</a> ·
    <a href="README.pt-PT.md">🇵🇹 Português (Portugal)</a> ·
    <a href="README.es.md">🇪🇸 Español</a>
  </p>
</div>

---

**Zeep Orbit** é uma plataforma open-source e self-hosted para criar apps com IA do jeito certo. Defina o schema do banco de dados e ganhe um backend de verdade para cada app — schema PostgreSQL isolado, API REST, autenticação, row-level security e webhooks. Depois descreva o frontend em um chat e deixe a IA construí-lo, já conectado a esse backend, e publique com domínio customizado — ou conecte um frontend que você já tem. Tudo de um único dashboard. Sem serviços externos, sem lock-in. Sua infraestrutura, seus dados.

<p align="center">
  <img src="../docs/public/img/diagram.svg" alt="Diagrama de Arquitetura" width="800" />
</p>

```bash
# Apps backend — defina tabelas, tenha APIs REST instantâneas
docker compose up -d
curl -H "Authorization: Bearer $TOKEN" localhost:8080/meu-app/tarefas
# → {"data":[],"count":0}

# Apps frontend — escolha um template, tenha um site no ar com domínio customizado
# Conecte o GitHub, escolha Vite + React, deploy no Render em um clique
```

---

## 📑 Índice

- [Funcionalidades](#-funcionalidades)
- [Início rápido](#-início-rápido)
  - [Docker Compose](#docker-compose)
  - [Kubernetes (Helm)](#kubernetes-helm)
  - [Binário](#binário)
  - [AI Frontend Builder, passo a passo](#ai-frontend-builder-passo-a-passo)
- [Dashboard](#%EF%B8%8F-dashboard)
- [Apps Backend](#%EF%B8%8F-apps-backend)
- [Apps Frontend](#%EF%B8%8F-apps-frontend)
- [SDK Clients](#-sdk-clients)
- [CLI](#-cli)
- [Servidor MCP](#-servidor-mcp)
- [Observabilidade](#-observabilidade)
- [Deploy](#-deploy)
  - [Docker](#docker)
  - [Kubernetes (Helm)](#kubernetes-helm-1)
- [Configuração](#-configuração)
- [Changelog](#-changelog)
- [Roadmap](#%EF%B8%8F-roadmap)
- [Desenvolvimento](#%EF%B8%8F-desenvolvimento)
- [Contribuindo](#-contribuindo)
- [Licença](#-licença)

---

## ✨ Funcionalidades

### Apps Backend

| Funcionalidade          | Descrição                                                |
| ----------------------- | -------------------------------------------------------- |
| **Schema → REST**       | Defina tabelas no dashboard → API CRUD instantânea       |
| **Relacionamentos e Índices** | Foreign keys (`references` + `on_delete`) e índices (inclusive índices únicos parciais, com condição) no schema builder, validados e ordenados automaticamente |
| **Auth por Email**      | Registro e login com email/senha por app                 |
| **Google OAuth**        | Login com Google — tanto no dashboard quanto por app     |
| **Row-Level Security**  | Filtro automático por dono (`rls: owner`/`rls: enabled`), com opção de "exigir RLS por padrão" em tabelas novas; `rls: policy` remove o filtro automático de dono por completo, delegando visibilidade e permissão de escrita 100% às table policies nativas do Postgres — incluindo policies que dão a um role acesso a linhas de outros usuários |
| **Row Policies para Usuário Final** | Regras de acesso por linha, por tabela/ação, combinando o papel de negócio do usuário final com uma condição sobre os dados da própria linha, aplicadas por RLS nativo do Postgres (`CREATE POLICY`) — não um filtro na camada Go |
| **Papéis de Usuário Final Configuráveis** | Defina sua própria lista de papéis de negócio por app, usada pelas row policies e exibida na gestão de usuários do app, e escolha qual papel os novos usuários recebem no primeiro login |
| **App Tokens**          | Gestão de JWT para apps sem auth por email (criar, revogar, renovar) |
| **Health por App**      | `GET /{app}/health` para monitoramento e readiness       |
| **Soft Delete**         | Exclusão lógica configurável (toggle nas configurações)  |
| **Retenção e Purge**    | Job em background remove definitivamente registros soft-deleted fora da janela de retenção (desligado por padrão, auditado) |
| **Retenção de linhas por tabela** | Por tabela, apaga linhas cuja coluna de data (ex.: `created_at`) passou de N dias, com condição literal opcional — job no servidor, em lotes e seguro com várias réplicas, com log de execução que nunca guarda dado das linhas (dashboard + MCP) |
| **Canais Realtime**    | Desligado por padrão. Pub/sub via WebSocket com presença e mensagens direcionadas, autorizado por regras de canal por app; revogar o acesso fecha a conexão. Mais de uma réplica exige Redis |
| **Timeout de Query**    | `statement_timeout` global nas queries de dados dos apps (padrão 30s, `0` desliga) |
| **Rate Limiting**       | Limite por app, por IP com janela deslizante (RPM)       |
| **Armazenamento S3**    | Storage S3-compatível por app (DO Spaces, AWS, MinIO)    |

### Apps Frontend

| Funcionalidade            | Descrição                                                |
| ------------------------- | -------------------------------------------------------- |
| **Integração GitHub**     | Conecte um GitHub App, gerencie templates e deploy keys  |
| **Sistema de Templates**  | Templates pré-configurados (Vite + React + TypeScript)   |
| **Deploy em Um Clique**   | Crie repositório do template, deploy automático no Render |
| **Domínios Customizados** | Configure domínio + CNAME DNS para cada frontend         |
| **Credenciais de Sync**   | Deploy keys por app para sincronizar local↔repo          |
| **Deploys Recentes**      | Lista ao vivo dos últimos deploys no Render dos seus apps frontend |
| **AI Frontend Builder**   | Descreva um frontend no chat, aprove o plano proposto, veja o preview ao vivo ligado ao seu app backend e publique (opcional, requer o serviço builder) |
| **Sincronização do AI Builder com GitHub** | Opcional: um repositório privado no GitHub por projeto, um commit por turno em `orbit/work`, `main` criado com o primeiro commit e atualizado no Publish (desligado por padrão, exige GitHub App em uma organização) |
| **Home em chat e Meus projetos** | Home em formato de chat para iniciar um frontend a partir de uma mensagem, página de projetos com status e marco atual e um switch para a interface avançada (requer o builder) |

### Plataforma

| Funcionalidade           | Descrição                                                |
| ------------------------ | -------------------------------------------------------- |
| **Web Dashboard**        | Interface dark premium para gerenciar tudo, totalmente responsiva (barra inferior mobile, rail de ícones tablet, sidebar desktop, cap de conteúdo ultra-wide) |
| **Build with AI**       | Descreva um app em linguagem natural num drawer de chat, revise o plano proposto (tabelas, auth), confirme para criar; depois de criado, use "Edit with AI" no app para adicionar tabelas/colunas/índices/relacionamentos ou alternar RLS/auth uma mudança por vez — usa uma chave OpenAI configurada pelo superadmin (Gemini/Claude em breve) |
| **Data Browser**         | Navegar, filtrar, ordenar, editar, excluir e exportar CSV (limite de linhas configurável) |
| **Gestão de Usuários**   | Gerencie usuários do dashboard e usuários dos apps      |
| **Acesso por papel**     | 4 papéis de plataforma (superadmin/admin/auditor/member) com matriz de permissão para UI e backend |
| **Papéis por app**       | 3 papéis por app (admin/editor/viewer) com UI de gestão de membros; invariante ≥1 admin enforced via transação |
| **Audit Log**            | Histórico de ações com filtros (quem fez o quê, quando)  |
| **CORS**                 | Suporte cross-origin para SPAs e apps mobile             |
| **Docs OpenAPI**         | Swagger UI gerado automaticamente por app                |
| **White-label**          | Branding customizado, temas, nome da empresa             |
| **Métricas Prometheus**  | `zeep_http_requests_total`, histogramas de latência      |
| **Multi-app**            | Um serviço, N apps, schemas e JWT isolados               |
| **CLI**                  | `zeep serve`, `zeep status`                              |
| **Kubernetes**           | Helm chart produção (HPA, PDB, ingress, IRSA)            |
| **SDK Clients**          | TypeScript, Go, Python, Rust, Java, PHP                  |
| **i18n**                 | Dashboard em pt-BR / English, seletor de idioma          |
| **Changelog**            | Histórico de releases no app, embarcado no binário       |
| **Aviso de Atualização** | Alerta no sidebar quando há novo release no GitHub       |
| **Servidor MCP**        | Servidor Model Context Protocol — cria e inspeciona apps, tabelas, políticas de linha, membros, tokens e webhooks a partir do Claude Code, Codex, Cursor, OpenCode (PAT) ou Claude Desktop (OAuth 2.1) |

---

## 🚀 Início rápido

### Docker Compose

```yaml
services:
  zeep:
    image: ghcr.io/zeeplabs/zeep-orbit:latest
    ports:
      - "8080:8080"
    environment:
      DATABASE_URL: postgres://zeep:zeep@db:5432/zeep?sslmode=disable
      DASHBOARD_BOOTSTRAP_SECRET: change-me
    depends_on:
      db:
        condition: service_healthy

  db:
    image: postgres:16-alpine
    environment:
      POSTGRES_USER: zeep
      POSTGRES_PASSWORD: zeep
      POSTGRES_DB: zeep
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U zeep"]
      interval: 5s
      timeout: 5s
      retries: 5
    volumes:
      - pgdata:/var/lib/postgresql/data

volumes:
  pgdata:
```

```bash
docker compose up -d
```

Depois acesse **http://localhost:8080/dashboard** para fazer a configuração inicial.

> **Nota:** Se o PostgreSQL estiver rodando na máquina host (não em outro container), use `host.docker.internal` no lugar de `localhost` no `DATABASE_URL`.

> **AI Frontend Builder (opcional):** desligado por padrão. Para habilitar, use o `docker-compose.yml` do repositório (ele faz o build das imagens do builder), defina `DASHBOARD_BOOTSTRAP_SECRET`, `BUILDER_URL=http://builder:8081` e `BUILDER_SHARED_SECRET` (no mínimo 16 bytes) no `.env` e suba com `docker compose --profile builder up -d`. Veja [AI Frontend Builder](../docs/en/ai-frontend-builder.md).

### Binário

```bash
go install github.com/zeeplabs/zeep-orbit/cmd/zeep@latest
zeep serve
```

### Kubernetes (Helm)

```bash
helm repo add zeeplabs https://zeeplabs.github.io/zeep-orbit/helm
helm install zeep-orbit zeeplabs/zeep-orbit \
  --values values.yaml
```

→ Veja a seção [Kubernetes (Helm)](#kubernetes-helm-1) em **Deploy** para o guia completo.

### AI Frontend Builder, passo a passo

Desligado por padrão. Três peças trabalham juntas: o **Orbit**, o **builder** (executa o código gerado, isolado e sem internet) e o **registry proxy** (a única saída do builder, para o npm). O Orbit e o builder compartilham um segredo, `BUILDER_SHARED_SECRET`. Referência completa: [AI Frontend Builder](../docs/en/ai-frontend-builder.md).

**1. Gere o segredo compartilhado** (no mínimo 16 bytes; guarde no seu cofre de segredos, nunca no git):

```bash
openssl rand -hex 32
```

**2. Suba as três peças.** Escolha uma forma:

<details>
<summary><b>Docker Compose</b> (local ou um único host)</summary>

```bash
git clone https://github.com/zeeplabs/zeep-orbit && cd zeep-orbit
cat >> .env <<'ENV'
DASHBOARD_BOOTSTRAP_SECRET=<um valor aleatório longo>
BUILDER_URL=http://builder:8081
BUILDER_SHARED_SECRET=<o valor do passo 1>
ENV
docker compose --profile builder up -d --build
```

O `docker-compose.yml` do repositório lê `DASHBOARD_BOOTSTRAP_SECRET` do `.env` e não sobe sem ele. O profile `builder` adiciona `builder`, `registry-proxy` e `builder-edge`. Nessa topologia o `BUILDER_NPM_REGISTRY` já é `http://registry-proxy:4873`; não o altere.

</details>

<details>
<summary><b>Helm</b></summary>

```yaml
# values.yaml
builder:
  enabled: true
  existingSecret: "orbit-builder"   # Secret / BUILDER_SHARED_SECRET
```

```bash
kubectl create secret generic orbit-builder \
  --from-literal=BUILDER_SHARED_SECRET="$(openssl rand -hex 32)"
helm repo add zeeplabs https://zeeplabs.github.io/zeep-orbit/helm
helm install zeep-orbit zeeplabs/zeep-orbit --values values.yaml
```

O chart cria o builder, o registry proxy, um PVC e NetworkPolicies, e define `BUILDER_URL`, `BUILDER_SHARED_SECRET` e `BUILDER_NPM_REGISTRY` para você. A renderização falha se nem `builder.existingSecret` nem `builder.sharedSecret` forem informados.

</details>

<details>
<summary><b>Kustomize</b> (<code>k8s/builder</code>)</summary>

```bash
kubectl create secret generic zeep-orbit-builder-secret \
  --from-literal=BUILDER_SHARED_SECRET="$(openssl rand -hex 32)"
```

```yaml
# my-overlay/kustomization.yaml (fora de k8s/)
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

Os manifestos usam as tags `:latest` das imagens do builder e do registry-proxy; fixe as versões no seu overlay. O `BUILDER_NPM_REGISTRY` é `http://zeep-orbit-registry-proxy:4873`.

</details>

Se você roda o builder e o registry proxy de outra forma (por exemplo, como serviços gerenciados pelo próprio Orbit), veja a nota sobre **`BUILDER_NPM_REGISTRY`** no passo 4.

**3. Configure no dashboard** (superadmin, **Integrations**):

1. Aba **AI**: escolha o provedor de modelo (`openai`, `openai_compatible` ou `anthropic`), o modelo e a chave de API.
2. Aba **AI Builder**: ligue **Enabled** e defina **os dois** limites de tokens (por sessão e por usuário por mês) com um valor maior que zero. Com qualquer um em `0`, o builder fica indisponível (`budget_not_configured`).

**4. Confira se funciona.** A home de chat do dashboard oferece criar um projeto quando o builder está disponível. Se aparecer indisponível, o motivo está em [Troubleshooting](../docs/en/ai-frontend-builder.md#troubleshooting). Duas conferências que economizam tempo:

- O mesmo `BUILDER_SHARED_SECRET` no Orbit e no builder (valores diferentes fazem toda requisição falhar com `401`).
- **`BUILDER_NPM_REGISTRY` precisa ser o nome e a porta reais do Service do registry proxy no seu deploy.** O nome do Compose, `registry-proxy`, não existe no Kubernetes. Se o proxy roda como serviço gerenciado pelo Orbit, use o nome e a porta desse Service (pode ser `80`, sem `:4873`). Um valor errado faz o `npm install` falhar com `getaddrinfo ENOTFOUND registry-proxy`; como o builder testa o registry antes de um install, o assistente para em vez de tentar de novo.

**5. Opcional: GitHub sync.** Desligado por padrão (`github_sync`). Ligado, cada projeto ganha um repositório privado na sua organização do GitHub, um commit por turno em `orbit/work`, e a `main` só avança no Publish. Veja [GitHub sync](../docs/en/ai-frontend-builder.md#github-sync).

---

## 🖥️ Dashboard

O dashboard web é embarcado no binário e acessível em `/dashboard`:

- **Apps** — crie apps backend (banco + API) ou frontend (repositório GitHub + deploy)
- **Data Browser** — navegue, filtre, ordene, edite inline, exclua e exporte CSV
- **Usuários** — gerencie usuários do dashboard (papéis superadmin/admin/auditor/member)
- **App Users** — veja usuários cadastrados em cada app, desative contas, resete sessões
- **Membros** — gestão de membros por app (papéis admin/editor/viewer); a aba "Membros" na página de detalhes do app permite ao admin adicionar, mudar papel e remover membros; o invariante ≥1 admin impede remover o último admin
- **Integrações** — config do GitHub App, templates de deploy, provider Render
- **Logs** — log de requisições em tempo real com métricas
- **Auditoria** — histórico de ações com usuário, tipo, recurso, IP e paginação
- **SDKs** — snippets de instalação para os 6 SDKs oficiais
- **Configurações** — branding white-label (temas, nome da empresa), Google OAuth
- **Changelog** — histórico de releases embarcado no binário, atualizado a cada release
- **i18n** — dashboard disponível em pt-BR e English, seletor de idioma na sidebar

---

## 🗄️ Apps Backend

Apps backend fornecem um schema PostgreSQL + API REST instantânea a partir da definição de tabelas.

### Autenticação

Cada app suporta provedores de login configuráveis:

| Provedor | Endpoint                       | Descrição                       |
| -------- | ------------------------------ | ------------------------------- |
| Email    | `POST /{app}/auth/register`    | Registrar com email + senha     |
| Email    | `POST /{app}/auth/login`       | Login com email + senha         |
| Google   | `GET /{app}/auth/google/login` | Entrar com Google               |
| Todos    | `GET /{app}/auth/providers`    | Listar provedores ativos        |
| Todos    | `GET /{app}/auth/sessions`     | Listar suas sessões             |
| Todos    | `DELETE /{app}/auth/sessions/{id}` | Revogar uma sessão              |

Após autenticação, você recebe um token JWT assinado com o segredo do app.

### API REST

| Método    | Caminho                       | Descrição                             |
| --------- | ----------------------------- | ------------------------------------- |
| GET       | `/{app}/{tabela}`             | Listar (paginado, filtrado, ordenado) |
| POST      | `/{app}/{tabela}`             | Criar                                 |
| GET       | `/{app}/{tabela}/{id}`        | Buscar por ID                         |
| PUT/PATCH | `/{app}/{tabela}/{id}`        | Atualizar (parcial)                   |
| DELETE    | `/{app}/{tabela}/{id}`        | Excluir (soft-delete se ativo)        |
| GET       | `/{app}/health`               | Health check por app (sem auth)       |
| GET       | `/health`                     | Health check global                   |
| GET       | `/metrics`                    | Métricas Prometheus                   |
| GET       | `/docs/{app}`                 | Swagger UI                            |
| GET       | `/{app}/auth/*`               | Endpoints de autenticação             |
| POST      | `/{app}/files`                | Upload de arquivo (multipart)         |
| GET       | `/{app}/files`                | Listar arquivos                       |
| GET       | `/{app}/files/{id}`           | Metadados do arquivo                  |
| GET       | `/{app}/files/{id}/download` | Download (302 → URL assinada)         |
| GET       | `/{app}/files/{id}/url`      | URL assinada com TTL                  |
| DELETE    | `/{app}/files/{id}`           | Excluir arquivo                       |

Query params para listagem: `?limit=`, `?offset=`, `?campo=eq.valor`, `?order=campo.asc`, `?deleted=true` (registros com soft-delete ativo).

Campos do body para criação: `on_conflict` (`"ignore"` | `"update"`, omitido = erro em caso de conflito) e `conflict_columns` (array de nomes de coluna, obrigatório para `"update"`) permitem insert idempotente contra uma unique constraint — por exemplo, retry de entrega de webhook. `"ignore"` não faz nada em caso de conflito (200 com a linha existente se `conflict_columns` foi informado, 204 caso contrário); `"update"` faz upsert via `ON CONFLICT DO UPDATE` (201 se realmente inserido, 200 se atualizado).

### Tipos de coluna

`text`, `integer`, `bigint`, `numeric`, `boolean`, `uuid`, `timestamptz`, `jsonb`, `enum`

Opções: `required` (NOT NULL), `unique`, `default` (expressão SQL).

Colunas automáticas: `id` (UUID), `created_at`, `updated_at`, `deleted_at` (nullable, usado quando soft delete está ativo).

### Relacionamentos e índices

Uma tabela pode declarar foreign keys (`references`: tabela/coluna alvo + `on_delete`) e índices. O schema é validado antes de qualquer DDL rodar (tabela/coluna inexistente, `on_delete` inválido, nomes de índice duplicados, dependências circulares de FK) e as tabelas são criadas em ordem de dependência. O provisionamento de índices é idempotente — nada é removido implicitamente — e dropar uma tabela ainda referenciada pela foreign key de outra é recusado com um erro claro.

### App Tokens

Para apps sem autenticação por email/senha, você pode criar tokens de API com expiração configurável (7d, 30d, 365d ou sem expiração). Tokens usam JWT com `jti` único — revogáveis individualmente, com endpoint de refresh que estende a expiração. A revogação é verificada a cada requisição via cache em memória com invalidação imediata.

---

## 🖥️ Apps Frontend

Apps frontend permitem publicar sites e web apps sem configuração:

1. **Conecte o GitHub** — instale o Zeep Orbit GitHub App na sua organização
2. **Adicione um template** — configure um repositório inicial (ex: Vite + React + TypeScript)
3. **Crie um app frontend** — escolha o template, defina um subdomínio
4. **Sincronize** — receba uma deploy key para clonar o repositório e fazer push
5. **Deploy** — deploy automático no Render com domínio customizado configurado

### Provedor de Deploy

- **Render** — configure API key, project ID, environment ID e domínio base. Cada app frontend faz deploy como um site estático no Render com domínio customizado automático. O Render associa serviços a um *Environment*, não a um Project: o environment é resolvido automaticamente quando o project tem apenas um, e precisa ser informado explicitamente caso contrário. O dashboard também mostra os deploys mais recentes dos seus apps frontend.

### Integração GitHub

O Zeep Orbit conecta no GitHub via **GitHub App** — nunca OAuth ou personal access token, então nenhuma credencial pessoal fica armazenada. Cada instância self-hosted cria e conecta o próprio App na própria org do GitHub (é um produto self-hosted: uma instância, uma empresa, um App — não existe App compartilhado/central pra instalar).

**1. Crie o GitHub App** — `https://github.com/organizations/<sua-org>/settings/apps/new` (ou nas configurações de desenvolvedor da sua conta pessoal, se não usar org):

| Campo | Valor |
|---|---|
| GitHub App name | Qualquer nome único (precisa ser único em todo o GitHub), ex: `acme-zeep-orbit` |
| Homepage URL | URL da sua instância, ou este repo |
| Callback URL | Deixe vazio — não é usado, esse fluxo nunca faz OAuth de login de usuário |
| Setup URL | `https://<sua-instancia>/dashboard/api/github/install/callback` |
| Webhook → Active | Desmarcado — nenhum evento de webhook é consumido hoje |
| Repository permissions → Administration | Read and write |
| Where can this GitHub App be installed | Only on this account |

Gere uma **private key** na página de configurações do App (baixa um arquivo `.pem`) e anote **App ID**, **App slug**, **Client ID** e **Client Secret**.

**2. Configure no dashboard** — vá em **Integrações → Configuração** e cole App ID, App slug, Client ID, Client Secret, e o conteúdo completo do arquivo `.pem` da private key.

**3. Instale** — clique em **Instalar**, que roda o fluxo nativo de instalação do GitHub. Sempre escolha **"Only select repositories"** e marque os repos que essa instância deve gerenciar — a API cria repos novos e gerencia deploy keys só dentro desse escopo, nunca "All repositories".

**4. Adicione um repositório template** — na aba **Templates**, cadastre um repo marcado como **Template repository** no GitHub (`Settings → Template repository` no próprio repo). É esse repo que é clonado toda vez que alguém cria um novo app frontend.

Depois de conectado, deploy keys são gerenciadas automaticamente por app frontend, e repos são arquivados (não excluídos) quando um app frontend é removido.

### AI Frontend Builder

O AI Frontend Builder permite que um usuário descreva um frontend em um chat e veja ele rodando em um preview ao vivo, já ligado a um dos seus apps backend. Quando o resultado estiver bom, o usuário publica pelo mesmo pipeline GitHub + Render de qualquer app frontend, ou baixa o código-fonte em ZIP.

- **Desligado por padrão.** Só funciona quando `BUILDER_URL` está definida no Orbit e um superadmin habilita em **Integrações → AI Builder**. Com `BUILDER_URL` vazia, nenhum worker é iniciado e as rotas do builder respondem `503`.
- **Plano antes de construir.** Por padrão, uma sessão nova começa com algumas perguntas e um plano de construção para o usuário aprovar. O plano aprovado fica como o brief da sessão, e o app é construído uma etapa por vez, com uma faixa estimada de tokens e custo baseada em construções anteriores. Um superadmin pode tornar o planejamento opcional ou desligá-lo.
- **Seu próprio LLM.** Um superadmin configura um provedor `openai`, `anthropic` ou `openai_compatible` (este aceita uma base URL, por exemplo Ollama, vLLM, Azure OpenAI ou um gateway) e define os limites de tokens, além de limites de custo opcionais em USD. Os modelos da OpenAI e da Anthropic e seus preços de tabela vêm de um catálogo que acompanha o Orbit; os preços de outros servidores são informados pelo superadmin. Tokens e custo aparecem por passo, por sessão e em um relatório de uso. A chave fica no Orbit; o builder nunca a recebe.
- **Execução isolada.** O loop do agente roda no Orbit. Um serviço builder separado executa o código gerado e o `npm install`, sem rota para o Postgres nem para a internet; um proxy de registry npm é a única saída. O socket do Docker nunca é montado. A força do isolamento depende da plataforma: a `NetworkPolicy` do Kubernetes exige um CNI que a aplique, e o isolamento no Easypanel/Swarm não foi verificado.
- **Mudanças no backend exigem aprovação.** O agente lê o schema do app backend vinculado, e qualquer mudança de tabela, coluna ou policy é uma proposta que o usuário precisa confirmar.
- **Sem backend, quando não precisa.** Um projeto também pode ser um site estático ou landing page: escolha **No backend (a site)** na home do chat. Ele começa de um template de site, sem app backend, sem login e sem dados salvos; um projeto pode ganhar um backend depois com **Adicionar backend** no cabeçalho do builder (um app novo ou um dos seus), embora apps que guardam dados sejam melhor iniciados já com backend.
- **Para habilitar**, use `docker compose --profile builder up -d`, `builder.enabled=true` no Helm ou o Component Kustomize `k8s/builder`.

Veja [AI Frontend Builder](../docs/en/ai-frontend-builder.md) para a arquitetura, o modelo de isolamento, os números de dimensionamento, as limitações conhecidas e o troubleshooting.

---

## 📦 SDK Clients

Clients oficiais para todas as principais linguagens. Mesma API em todas:

```typescript
// TypeScript
import { OrbitClient } from '@zeeptech/orbit-client'
const orbit = new OrbitClient({ baseURL, app: 'myapp', jwt })
const rows = await orbit.table('invoices').findMany({ limit: 10 })
```

```go
// Go
import "github.com/zeeplabs/orbit-go"
client := orbit.New(orbit.ClientConfig{BaseURL, "myapp", jwt})
rows, err := client.Table("invoices").FindMany(ctx, &orbit.FindManyParams{Limit: 10})
```

```python
# Python
from zeeplabs_orbit_client import OrbitClient, ClientConfig
orbit = OrbitClient(ClientConfig(baseURL, "myapp", jwt))
rows = orbit.table("invoices").find_many(limit=10)
```

```rust
// Rust
use orbit_client::OrbitClient;
let orbit = OrbitClient::new(cfg);
let rows = orbit.table("invoices").find_many(Some(10), None, None, None).await?;
```

```java
// Java
OrbitClient orbit = new OrbitClient(new ClientConfig(baseURL, "myapp", jwt));
ListResponse resp = orbit.table("invoices").findMany(10, 0, null, null);
```

```php
// PHP
$orbit = new Zeeplabs\Orbit\OrbitClient($baseURL, 'myapp', $jwt);
$rows = $orbit->table('invoices')->findMany(limit: 10);
```

| Linguagem | Pacote | Caminho |
|---|---|---|
| TypeScript | `@zeeptech/orbit-client` | `clients/typescript/` |
| Go | `github.com/zeeplabs/orbit-go` | `clients/go/` |
| Python | `zeeplabs-orbit-client` | `clients/python/` |
| Rust | `orbit-client` | `clients/rust/` |
| Java | `com.zeeplabs:orbit-client` | `clients/java/` |
| PHP | `zeeplabs/orbit-client` | `clients/php/` |

---

## 🔧 CLI

```
Comandos:
  serve    Provisiona o schema interno, inicia servidor HTTP + Dashboard
  status   Verifica se o servidor está rodando
```

```bash
zeep serve --port 8080
```

Apps e tabelas são criados e gerenciados inteiramente pelo Dashboard (e, futuramente, pelo servidor MCP) — não há arquivo YAML pra escrever nem passo de `apply`.

---

## 🔌 Servidor MCP

O Zeep Orbit vem com um servidor [Model Context Protocol](https://modelcontextprotocol.io) para que assistentes de código com IA criem e inspecionem apps, tabelas, políticas de linha, membros, tokens e webhooks diretamente — sem precisar clicar no dashboard.

- **Endpoint:** `https://<host>/dashboard/mcp` — Streamable HTTP, stateless (seguro atrás de load balancer não-sticky / múltiplas réplicas)
- **Autenticação:** dois métodos, ambos resolvidos contra o mesmo store de Personal Access Token:
  - **Personal Access Token (PAT)** — gere um em **Dashboard → MCP**, depois envie como bearer token. É o que Claude Code, Codex, Cursor e OpenCode usam.
  - **OAuth 2.1 + PKCE** — registro dinâmico de client, fluxo authorization code, rotação de refresh token, discovery em `/.well-known/oauth-authorization-server`. É o que o Claude Desktop usa no fluxo interativo de conexão.
- **Tools expostas:** 28 tools cobrindo gerenciamento de apps/tabelas/colunas, chaves estrangeiras, colunas enum, políticas de linha (templates e cláusulas avançadas), modo RLS, retenção de linhas, webhooks, membros, tokens e inspeção somente-leitura — ex.: `orbit_create_app`, `orbit_create_table`, `orbit_add_table_column`, `orbit_create_policy_from_template`, `orbit_set_table_rls_mode`, `orbit_create_webhook`. Mesmo caminho de validação, provisionamento e auditoria da REST API e do dashboard, sem atalhos — lista completa e schemas via descoberta de tools do MCP (`tools/list`).

### Configuração do cliente

Gere um PAT primeiro (**Dashboard → MCP**), exporte como variável de ambiente e configure seu cliente:

**Claude Code** — `.mcp.json`:
```json
{
  "mcpServers": {
    "zeep-orbit": {
      "type": "http",
      "url": "https://<host>/dashboard/mcp",
      "headers": {
        "Authorization": "Bearer ${ZEEP_ORBIT_PAT}"
      }
    }
  }
}
```

**Codex** — `~/.codex/config.toml`:
```toml
[mcp_servers.zeep-orbit]
url = "https://<host>/dashboard/mcp"
bearer_token_env_var = "ZEEP_ORBIT_PAT"
```

**Cursor** — `.cursor/mcp.json`:
```json
{
  "mcpServers": {
    "zeep-orbit": {
      "url": "https://<host>/dashboard/mcp",
      "headers": {
        "Authorization": "Bearer ${ZEEP_ORBIT_PAT}"
      }
    }
  }
}
```

**OpenCode** — `opencode.json`:
```json
{
  "mcp": {
    "zeep-orbit": {
      "type": "remote",
      "url": "https://<host>/dashboard/mcp",
      "headers": {
        "Authorization": "Bearer ${ZEEP_ORBIT_PAT}"
      },
      "enabled": true
    }
  }
}
```

> Trate o PAT como uma senha — nunca commite. Se seu cliente não suportar interpolação de variável `${VAR}` no arquivo de config, mantenha esse arquivo fora do controle de versão.

---

## 📊 Observabilidade

- **Métricas Prometheus** em `/metrics`: contagem de requisições, latência, apps ativos
- **Logging JSON estruturado** via `zap` (use `LOG_LEVEL=debug`)
- **Logs do dashboard** com buffer circular em tempo real, métricas e filtro por app

---

## 🐳 Deploy

### Docker

```bash
docker pull ghcr.io/zeeplabs/zeep-orbit:latest
docker run -e DATABASE_URL=... -p 8080:8080 ghcr.io/zeeplabs/zeep-orbit
```

### Kubernetes (Helm)

O Helm chart inclui: HPA, PDB, Ingress, ServiceMonitor, ServiceAccount pronto para IRSA, topology spread e resource limits configuráveis.

> **Importante:** O comando `zeep serve` carrega tudo do banco de dados. Apps são criados e gerenciados pelo Dashboard em `/dashboard`. Você só precisa do banco.

#### Configuração mínima

```yaml
# values.yaml
secrets:
  databaseUrl: "postgres://user:pass@host:5432/zeep?sslmode=require"
  dashboardBootstrapSecret: "my-admin-secret"
```

1. Instale com Helm → `helm install zeep-orbit zeeplabs/zeep-orbit --values values.yaml`
2. Acesse `https://seu-dominio/dashboard`
3. Use o `dashboardBootstrapSecret` no formulário de bootstrap
4. Crie usuários admin e apps pela interface

Apps criados no Dashboard persistem no banco e são carregados a cada restart.

#### Exemplo completo (dashboard + Google OAuth + storage)

```yaml
# values.yaml
secrets:
  databaseUrl: "postgres://user:pass@host:5432/zeep?sslmode=require"
  dashboardBootstrapSecret: "my-admin-secret"

  google:
    clientId: "123.apps.googleusercontent.com"
    clientSecret: "GOCSPX-xxxx"
    redirectUrl: "https://orbit.seusite.com/dashboard/api/auth/google/callback"
    allowedDomains: "seusite.com"

  storage:
    endpoint: "https://s3.amazonaws.com"
    bucket: "meu-bucket"
    region: "us-east-1"
    accessKeyId: "AKIA..."
    secretAccessKey: "wJalrX..."

brand:
  theme: "azure"
  companyName: "Minha Empresa"
```

```bash
helm repo add zeeplabs https://zeeplabs.github.io/zeep-orbit/helm
helm install zeep-orbit zeeplabs/zeep-orbit --values values.yaml
```

#### AI Frontend Builder (opcional)

Desligado por padrão (`builder.enabled: false`): o chart não renderiza nenhum objeto do builder. Para habilitar, defina `builder.enabled: true` e informe `builder.existingSecret` (um Secret com a chave `BUILDER_SHARED_SECRET`, no mínimo 16 bytes) ou `builder.sharedSecret`. O chart então adiciona os Deployments do builder e do registry-proxy, um PVC e NetworkPolicies, e define `BUILDER_URL` nos pods do Orbit. As NetworkPolicies só têm efeito em um CNI que as aplique. Sem Helm, use o Component Kustomize `k8s/builder`. Veja [AI Frontend Builder](../docs/en/ai-frontend-builder.md).

#### Atualizando

```bash
helm repo update zeeplabs
helm upgrade zeep-orbit zeeplabs/zeep-orbit -n <namespace> --reuse-values --atomic
```

`--reuse-values` mantém os values já configurados no release (secrets, config) — não precisa
ter um `values.yaml` local à mão; use `--values values.yaml` no lugar se for mudar alguma config.
`-n <namespace>` precisa bater com o namespace onde o release foi instalado (confira com
`helm list -A`). A flag `--atomic` faz rollback automático se a atualização falhar.

O `image.tag` padrão é `latest`, então só o `helm upgrade` não recria os pods se a string da tag
não mudou — o Kubernetes só faz rollout quando o pod spec muda. Force o pull da nova imagem com:

```bash
kubectl rollout restart deploy/zeep-orbit -n <namespace>
kubectl rollout status deploy/zeep-orbit -n <namespace>
```

Em produção, fixe `image.tag` ou `image.digest` no seu `values.yaml` em vez de depender do
`latest` — assim o `helm upgrade` sozinho já dispara o rollout.

---

## 📋 Configuração

### Variáveis de ambiente

| Variável                     | Obrigatória | Descrição                                           |
| ---------------------------- | ----------- | --------------------------------------------------- |
| `DATABASE_URL`               | Sim         | String de conexão PostgreSQL                        |
| `DASHBOARD_BOOTSTRAP_SECRET` | Sim         | Segredo para setup inicial do admin. Também é a chave de fallback que criptografa credenciais em repouso quando as chaves específicas não estão definidas |
| `GOOGLE_CLIENT_ID`           | Não         | Google OAuth Client ID (para login no dashboard)    |
| `GOOGLE_CLIENT_SECRET`       | Não         | Google OAuth Client Secret                          |
| `GOOGLE_REDIRECT_URL`        | Não         | URL de redirect do Google OAuth                     |
| `GOOGLE_ALLOWED_DOMAINS`     | Não         | Domínios de email permitidos (separados por vírgula) |
| `GOOGLE_OAUTH_ENCRYPTION_KEY` | Não        | Criptografa em repouso os client secrets do Google OAuth, as credenciais do GitHub App, as API keys dos provedores de deploy e as chaves de sync dos frontend apps (padrão: `DASHBOARD_BOOTSTRAP_SECRET`; se nenhuma estiver definida, salvá-las falha) |
| `WEBHOOK_TOKEN_ENCRYPTION_KEY` | Não        | Criptografa os tokens de webhook inbound em repouso (padrão: `DASHBOARD_BOOTSTRAP_SECRET`; separada de propósito, para rotacionar uma sem invalidar a outra) |
| `AI_PROVIDER_ENCRYPTION_KEY` | Não        | Criptografa em repouso a API key do provedor de IA do "Build with AI" (padrão: `DASHBOARD_BOOTSTRAP_SECRET`; separada para rotação independente) |
| `BRAND_THEME`                | Não         | Tema padrão (azure, emerald, ruby, amber, orange)   |
| `BRAND_COMPANY_NAME`         | Não         | Nome da empresa para white-label                    |
| `LOG_LEVEL`                  | Não         | `debug` para logs de desenvolvimento                |
| `REALTIME_ENABLED` | Não | Liga os canais Realtime na instalação (padrão: `false`); mais de uma réplica exige `REALTIME_REDIS_URL`; cada app também precisa ligar |
| `REALTIME_TRUSTED_PROXY_HOPS` | Não | Quantidade de proxies reversos confiáveis que acrescentam `X-Forwarded-For`, para identificar clientes Realtime (padrão: `0`) |
| `REALTIME_MAX_MESSAGE_BYTES` | Não | Maior payload de mensagem Realtime, de 1 a 1048576 (padrão: `65536`) |
| `REALTIME_MAX_CONNECTIONS_PER_APP` | Não | Máximo de conexões Realtime de um app em cada instância; no total com Redis, de 1 a 100000 (padrão: `1000`) |
| `REALTIME_REDIS_URL` | Não | `redis://` ou `rediss://`. Compartilha mensagens e presença do Realtime entre réplicas; defina em todas. Sem ela só uma réplica pode atender. Um banco clonado de outra instalação não pode usar o mesmo Redis. O estado de presença fica armazenado lá, então não coloque dado sensível, e as cotas por app valem entre réplicas |
| `DASHBOARD_LOG_BUFFER_SIZE`  | Não         | Tamanho do buffer circular de logs (padrão: 2000)   |
| `DB_MAX_CONNS`               | Não         | Máximo de conexões Postgres por pod (padrão: 10). Cada pod abre ainda 1 para o readiness probe e até 4 para a deduplicação de webhooks: mantenha réplicas × (esse valor + 5) abaixo do `max_connections` do servidor; valor inválido impede o boot |
| `ORBIT_PUBLIC_URL`           | Não         | URL base visível externamente (ex: `https://orbit.example.com`) para o documento de metadados OAuth 2.1 (`/.well-known/oauth-authorization-server`). Sem ela, a URL é derivada dos cabeçalhos `Host`/`X-Forwarded-Proto` da requisição — configure quando o Orbit não estiver atrás de um proxy que valide esses cabeçalhos, para que um cliente MCP não possa ser apontado para um endpoint de token falsificado. |
| `BUILDER_URL`                | Não         | URL base do serviço AI Frontend Builder (ex: `http://builder:8081`). Vazia (padrão) desliga o recurso |
| `BUILDER_SHARED_SECRET`      | Não         | Segredo HMAC compartilhado entre o Orbit e o builder, no mínimo 16 bytes. Obrigatório quando `BUILDER_URL` está definida (o Orbit não inicia sem ele). Assina as requisições Orbit→builder e os tokens de preview |
| `BUILDER_WORKER_CONCURRENCY` | Não         | Máximo de turnos do AI builder que uma réplica do Orbit executa ao mesmo tempo (padrão: 2) |

---

## 📝 Changelog

Toda release do Zeep Orbit é publicada com um changelog embarcado — sem dependências externas, sem banco por instância. O [changelog](../internal/dashboard/changelog.json) é um arquivo JSON estático no repositório, embarcado no binário em tempo de compilação. Usuários veem as atualizações no dashboard em `/changelog` automaticamente a cada upgrade.

Para adicionar uma nova entrada: edite `internal/dashboard/changelog.json`, adicione sua release no array `entries` (mais recente primeiro), faça commit e publique a release. Só isso.

---

## 🗺️ Roadmap

Detalhe completo (checklists por milestone, specs vinculadas) vive em [`.specs/project/ROADMAP.md`](../.specs/project/ROADMAP.md) — esta tabela é um resumo, mantido sincronizado com ele.

| Milestone | Status | Funcionalidades |
|---|---|---|
| **M1 — MVP Core** | ✅ Concluído | Schema → REST, CLI, Docker Compose |
| **M2 — Developer Experience** | ✅ Concluído | Dashboard, SDKs, relacionamentos e índices, migrações, filtro/ordenação |
| **M3 — Apps Frontend** | ✅ Concluído | Integração GitHub, Templates, Deploy Render, Domínios Customizados |
| **M4 — Governança & Segurança** | 🔵 Em desenvolvimento | Audit Log, Soft Delete + retenção/purge, SSO, Rate Limiting, [RBAC por app](../.specs/features/rbac-per-app/) (admin/editor/viewer), [roles globais do dashboard](../.specs/features/dashboard-global-roles/) (superadmin/admin/auditor/member) · planejado: [2FA](../.specs/features/two-factor-auth/), fluxo de aprovação de mudanças de schema |
| **M5 — Storage & Eventos** | 🔵 Em desenvolvimento | Storage S3, [Webhooks de Entrada](../.specs/features/inbound-webhooks/) · planejado: webhooks de saída, event bus |
| **M6 — i18n** | ✅ Concluído | pt-BR / English, seletor de idioma |
| **M7 — SDKs** | ✅ Concluído | Clients TS, Go, Python, Rust, Java, PHP |
| **M8 — Platform Services** | 🔵 Em desenvolvimento | planejado: [integração SMTP/email](../.specs/features/smtp-email-integration/) (convites, recuperação de senha), [integrações de observabilidade](../.specs/features/observability-integrations/) (OpenTelemetry, Datadog, New Relic) |
| **M9 — Enterprise Licensing** | 🔵 Em desenvolvimento | planejado: [modelo de licenciamento dual](../.specs/features/enterprise-licensing/) (núcleo MIT + features enterprise travadas, assinatura anual) |
| **M10 — Autorização de linha (usuário final)** | ✅ Concluído | [Row policies para usuário final](../.specs/features/end-user-row-policies/) (claim de papel de negócio + RLS nativo do Postgres configurado pelo admin) e [papéis de usuário final configuráveis por app](../.specs/features/enduser-roles-config/) |

### Planejado — visível no dashboard, ainda não funcional

Alguns destes itens já aparecem no dashboard como controles desabilitados ou badge "Em breve", para deixar o roadmap visível onde ele vai aterrissar. Eles **não têm backend hoje** e não fazem nada ao serem clicados:

| Item | Onde aparece |
|---|---|
| Autenticação em dois fatores ([spec](../.specs/features/two-factor-auth/)) | Configurações → Provedor de auth ("Exigir 2FA para todos os admins"), Usuários do dashboard (ação "Resetar 2FA") |
| Aprovação de mudanças de schema | Configurações → Banco de dados ("Exigir aprovação de mudanças de schema") |
| Licenciamento enterprise ([spec](../.specs/features/enterprise-licensing/)) | Configurações → Licença (preview só de UI, aba travada) |
| Code hosting: GitLab, Bitbucket | Integrações → Configuração (seletor de provedor) |
| Provedores de deploy: Cloudflare Pages, DigitalOcean, AWS, Azure, Google Cloud | Integrações → Provedores de deploy (seletor de provedor) |
| Provedores de auth do dashboard: Microsoft Entra ID, Sign in with Apple, GitHub | Configurações → Provedor de auth |
| Provedores de storage: Azure Blob Storage, Google Cloud Storage | Configurações → Storage |
| Criação de app assistida por IA | Apps → "Criar com IA" |

### Backlog

- Sign in with Apple (por app)
- Gerador de código TypeScript SDK (`@zeeptech/orbit-generate`)
- Snippets oficiais de prompt para Claude Code / Cursor / Lovable
- Geração automática de GraphQL
- Assinaturas em tempo real (WebSockets)
- Edge functions
- Suporte multi-região
- Marketplace de templates de app
- RBAC com permissões granulares por ação (além dos níveis fixos admin/editor/viewer)
- SSO Microsoft Entra ID

---

## 🛠️ Desenvolvimento

```bash
git clone https://github.com/zeeplabs/zeep-orbit
make build        # compila binário Go + UI do dashboard
make test         # testes unitários (sem DB)
make lint         # go vet
make run          # go run ./cmd/zeep
```

Testes de integração precisam de PostgreSQL:

```bash
TEST_DATABASE_URL=postgres://user:pass@localhost/testdb go test -p 1 -parallel 4 ./...
```

`-p 1 -parallel 4` importa aqui: `internal/dashboard` e `internal/mcpserver` compartilham o mesmo banco de teste, e o paralelismo padrão do Go entre pacotes faz um atrapalhar as linhas do outro (deadlocks / violações de FK espúrias, não bugs reais). Bate com o que o CI roda — ver `CONTRIBUTING.md`.

### Estrutura do projeto

```
cmd/zeep/                  Entrada da CLI
internal/
  auth/                    Handlers de autenticação (registro, login, Google OAuth)
  config/                  Carregador de config YAML + validação
  crypto/                  Criptografia AES-256-GCM
  dashboard/               Backend do dashboard web + UI React + changelog
    changelog.json         Histórico de releases (embarcado no binário)
  db/                      Client pgxpool
  deploy/                  Interface de provedor de deploy + implementação Render
  docs/                    Gerador de spec OpenAPI
  github/                  Client GitHub App (repositórios, deploy keys, templates)
  provisioner/             Provisionamento de schema/tabelas
  query/                   Construtor de queries SQL (seguro contra injeção)
  registry/                Registro de apps em memória thread-safe
  server/                  Roteador HTTP, handlers, middleware
  sshkey/                  Geração de chaves ED25519 (OpenSSH nativo)
charts/                    Helm chart
k8s/                       Manifestos Kustomize
clients/                   SDK clients (TS, Go, Python, Rust, Java, PHP)
examples/                  Apps de exemplo (Todo app)
```

---

## 🤝 Contribuindo

Veja [CONTRIBUTING.md](../CONTRIBUTING.md). Toda contribuição é bem-vinda — correções, features, docs, testes.

---

## 📄 Licença

O Zeep Orbit usa um modelo de licença dupla. O núcleo (todo o repositório,
exceto os diretórios enterprise abaixo) é **MIT** — veja [LICENSE](../LICENSE).

O código em `internal/enterprise/` e seu espelho de frontend
`internal/dashboard/ui/src/enterprise/` é source-available sob a
[Zeep Orbit Enterprise Source License](../internal/enterprise/LICENSE):
livre para ler, estudar e modificar, mas uso em produção exige uma Chave de
Licença Enterprise ativa. Veja [LICENSING.md](../LICENSING.md) para o
overview do modelo, [docs/en/enterprise-licensing.md](../docs/en/enterprise-licensing.md)
para uma explicação orientada a produto, e [COMMERCIAL_TERMS.md](../COMMERCIAL_TERMS.md)
para os termos de assinatura.

Nenhuma feature enterprise existe ainda — isso só estabelece o limite de
licença antes do próprio mecanismo de licenciamento enterprise
([spec](../.specs/features/enterprise-licensing/)).

---

## 🏢 Sobre a Zeep Tecnologia

Zeep Orbit foi criado pela [Zeep Tecnologia](https://zeeptecnologia.com.br) para resolver o que vemos em todo lugar: times usando ferramentas de IA para criar frontends em minutos — e travando quando precisam de backend e deploy.

Subir banco, escrever migrations, publicar API, gerenciar auth, lidar com secrets, configurar domínios, montar CI/CD — isso mata o ritmo. E as alternativas enviam seus dados e infraestrutura para fora do seu controle.

Zeep Orbit é a nossa resposta: **um binário, seu PostgreSQL, infinitos apps.** Faça deploy na sua própria infra, conecte qualquer frontend, mova-se rápido sem a sobrecarga.

Construímos infraestrutura open-source para a era da IA. [Junte-se a nós](https://github.com/zeeplabs/zeep-orbit/discussions).
