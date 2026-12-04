---
title: Configuração
---

# Configuração

## Variáveis de ambiente

| Variável | Obrigatória | Descrição |
|----------|-------------|-----------|
| `DATABASE_URL` | ✅ | String de conexão do PostgreSQL |
| `DASHBOARD_BOOTSTRAP_SECRET` | ✅ | Segredo da configuração inicial do admin. Também é a chave de fallback que criptografa credenciais em repouso (Google OAuth, GitHub App, chaves de provedores de deploy, chaves de sync dos frontend apps) quando `GOOGLE_OAUTH_ENCRYPTION_KEY` não está definida; se nenhuma das duas estiver definida, salvá-las falha |
| `GOOGLE_CLIENT_ID` | ❌ | Client ID do Google OAuth (login no dashboard) |
| `GOOGLE_CLIENT_SECRET` | ❌ | Client Secret do Google OAuth |
| `GOOGLE_REDIRECT_URL` | ❌ | URL de redirecionamento do Google OAuth |
| `GOOGLE_ALLOWED_DOMAINS` | ❌ | Domínios de e-mail permitidos, separados por vírgula |
| `GOOGLE_OAUTH_ENCRYPTION_KEY` | ❌ | Criptografa em repouso os client secrets do Google OAuth, as credenciais do GitHub App, as API keys dos provedores de deploy e as chaves de sync dos frontend apps. Padrão: `DASHBOARD_BOOTSTRAP_SECRET`; se nenhuma das duas estiver definida, salvá-las falha |
| `WEBHOOK_TOKEN_ENCRYPTION_KEY` | ❌ | Criptografa em repouso os tokens de webhook inbound. Padrão: `DASHBOARD_BOOTSTRAP_SECRET`; separada para que rotacionar uma chave não invalide a outra |
| `AI_PROVIDER_ENCRYPTION_KEY` | ❌ | Criptografa em repouso a API key do provedor de IA do "Build with AI". Padrão: `DASHBOARD_BOOTSTRAP_SECRET`; separada para rotação independente |
| `BRAND_THEME` | ❌ | Tema padrão (`azure`, `emerald`, `ruby`, `amber`, `orange`) |
| `BRAND_COMPANY_NAME` | ❌ | Nome da empresa para white-label |
| `LOG_LEVEL` | ❌ | Use `debug` para a saída de desenvolvimento |
| `DB_MAX_CONNS` | ❌ | Máximo de conexões Postgres por pod (padrão: 10). Cada pod também abre 1 para a readiness probe e até 4 para a deduplicação de webhooks: mantenha réplicas × (este valor + 5) abaixo do `max_connections` do servidor. Um valor inválido impede a inicialização |

## Nomes de app

O nome de um app aceita letras minúsculas, números, hífens (`-`) e underscores (`_`). Os hífens do nome são convertidos automaticamente em underscores no schema do PostgreSQL (por exemplo, `my-app` vira o schema `my_app`, e a URL continua `/my-app/todos`).

## Apps e tabelas

Apps, tabelas, colunas, referências e índices são criados e editados inteiramente pelo Dashboard (`/dashboard`). Não existe arquivo YAML para escrever. O JWT secret de cada app é gerado automaticamente e guardado no banco, e o schema de cada app fica no seu próprio schema do PostgreSQL, isolado de todos os outros.

## Tipos de coluna

| Tipo | PostgreSQL |
|------|-----------|
| `text` | TEXT |
| `integer` | INTEGER |
| `bigint` | BIGINT |
| `decimal` | DECIMAL |
| `boolean` | BOOLEAN |
| `uuid` | UUID |
| `timestamptz` | TIMESTAMPTZ |
| `jsonb` | JSONB |

## Opções de coluna

| Campo | Descrição |
|-------|-----------|
| `required` | Restrição NOT NULL |
| `unique` | Restrição UNIQUE |
| `default` | Valor DEFAULT (expressão SQL) |
| `rename_from` | Renomeia a coluna no próximo provisionamento |
| `references` | Chave estrangeira para outra tabela do mesmo app (veja abaixo) |

## Referências (chaves estrangeiras)

Uma coluna pode declarar uma chave estrangeira para outra tabela do mesmo app:

| Campo | Descrição |
|-------|-----------|
| `table` | Nome da tabela de destino (precisa existir no mesmo app) |
| `column` | Coluna de destino: precisa ser `id` ou uma coluna declarada `unique` |
| `on_delete` | `cascade`, `restrict`, `set_null` ou `no_action` (padrão) |

Referências entre apps não são suportadas, porque o schema de cada app é isolado. Dependências circulares de chave estrangeira entre tabelas são recusadas antes de qualquer alteração de schema.

## Índices

Uma tabela pode declarar quantos índices quiser, cada um com uma ou mais colunas:

| Campo | Descrição |
|-------|-----------|
| `name` | Nome do índice, único dentro do app |
| `columns` | Uma ou mais colunas, na ordem em que o índice deve usá-las |
| `unique` | Cria um `UNIQUE INDEX` em vez de um índice comum |

Os índices são criados de forma idempotente. Remover um índice da definição da tabela **não** o apaga do banco: apagar um índice é uma operação manual.
