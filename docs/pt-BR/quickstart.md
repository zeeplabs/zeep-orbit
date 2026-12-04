---
title: Início rápido
---

# Início rápido

## Docker (recomendado)

```bash
docker pull ghcr.io/zeeplabs/zeep-orbit:latest

docker run -d \
  --name zeep-orbit \
  -p 8080:8080 \
  -e DATABASE_URL=postgres://user:pass@host:5432/db \
  -e DASHBOARD_BOOTSTRAP_SECRET=my-secret \
  ghcr.io/zeeplabs/zeep-orbit:latest
```

Depois abra `http://localhost:8080/dashboard` para acessar o dashboard de gerenciamento.

## Docker Compose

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

## App de exemplo

Há um exemplo completo de lista de tarefas em React + Vite em `examples/todo-app/`:

```bash
cd examples/todo-app
npm install && npm run dev
```

Ele mostra autenticação, operações de CRUD e o uso do SDK contra qualquer instância do Orbit.

## Primeira configuração

1. Abra o dashboard em `http://localhost:8080/dashboard`
2. Você verá o assistente de onboarding
3. Informe o bootstrap secret (o valor da variável `DASHBOARD_BOOTSTRAP_SECRET`)
4. Crie a sua conta de superadmin
5. Comece a criar apps

## Binário (alternativa)

```bash
go install github.com/zeeplabs/zeep-orbit/cmd/zeep@latest
DATABASE_URL=postgres://... zeep serve --port 8080
```

## Kubernetes (Helm)

```bash
helm repo add zeeplabs https://zeeplabs.github.io/zeep-orbit/helm
helm install zeep-orbit zeeplabs/zeep-orbit \
  --set secrets.databaseUrl=postgres://... \
  --set secrets.dashboardBootstrapSecret=...
```
