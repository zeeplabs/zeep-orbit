---
title: Zeep Orbit
---

# zeep-orbit

O **zeep-orbit** é uma plataforma open source e self-hosted para construir apps com IA do jeito certo. Defina o seu modelo de dados e receba APIs REST e schemas PostgreSQL na hora. Deixe a IA construir o frontend já conectado a esse backend, ou conecte um frontend que você já tem.

```yaml
apps:
  - name: billing
    tables:
      - name: invoices
        columns:
          - { name: amount, type: decimal, required: true }
          - { name: status, type: text, default: "pending" }
```

## Como funciona

1. **Defina** o schema (pelo Dashboard ou em YAML)
2. **Provisione**: o zeep-orbit cria os schemas e as tabelas no PostgreSQL
3. **Sirva**: uma API REST de CRUD para cada tabela, na hora
4. **Autentique**: e-mail/senha e Google OAuth por app, já embutidos

## Recursos

- Dashboard web (UI React embutida)
- API REST de CRUD com filtros, ordenação e paginação
- Autenticação por e-mail/senha e Google OAuth, por app
- Row-Level Security (`rls: owner`)
- Documentação OpenAPI/Swagger gerada automaticamente
- Métricas Prometheus e logs estruturados
- Log de auditoria (quem fez o quê, quando e de qual IP)
- Armazenamento de arquivos por app (compatível com S3)
- Rate limiting por app (RPM configurável)
- Dashboard em pt-BR e inglês (i18n)
- SDKs: TypeScript, Go, Python, Rust, Java e PHP
- Docker Compose e Kubernetes (Helm)
- Multi-app: um serviço, N schemas isolados
