---
title: Endpoints de CRUD
---

# Endpoints de CRUD

Todas as rotas de app exigem um JWT Bearer assinado com o `jwt_secret` do app (HS256).

| Método | Caminho | Descrição |
|--------|---------|-----------|
| GET | `/{app}/{table}` | Lista registros |
| POST | `/{app}/{table}` | Cria um registro |
| GET | `/{app}/{table}/{id}` | Busca por ID |
| PUT/PATCH | `/{app}/{table}/{id}` | Atualiza (parcial) |
| DELETE | `/{app}/{table}/{id}` | Apaga (ou faz soft delete, se estiver ativo) |
| GET | `/{app}/health` | Health check do app (sem autenticação) |
| POST | `/{app}/files` | Envia um arquivo (multipart) |
| GET | `/{app}/files` | Lista arquivos |
| GET | `/{app}/files/{id}` | Busca os metadados de um arquivo |
| GET | `/{app}/files/{id}/download` | Baixa o arquivo (302 para uma URL assinada) |
| GET | `/{app}/files/{id}/url` | Gera uma URL assinada |
| DELETE | `/{app}/files/{id}` | Apaga o arquivo |

## Exemplo

```bash
TOKEN=$(jwt encode --secret "$MY_JWT_SECRET" '{}')

# Create
curl -X POST localhost:8080/billing/invoices \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"amount": 150.00, "status": "pending"}'

# List
curl localhost:8080/billing/invoices \
  -H "Authorization: Bearer $TOKEN"

# Get
curl localhost:8080/billing/invoices/018e4c72-... \
  -H "Authorization: Bearer $TOKEN"
```

## Ordenação

Use `?order=campo.desc` ou `?order=campo.asc`:

```bash
curl "localhost:8080/billing/invoices?order=created_at.desc"
```

## Soft delete

Com o soft delete ativo (Dashboard → Settings → Soft Delete), o endpoint `DELETE` executa `UPDATE SET deleted_at = now()` no lugar. As listagens excluem automaticamente as linhas apagadas dessa forma. Use `?deleted=true` para incluí-las:

```bash
curl "localhost:8080/billing/invoices?deleted=true"
```

## Health check

Cada app expõe um endpoint de saúde sem autenticação:

```bash
curl localhost:8080/my-app/health
# {"status":"ok","app":"my-app","healthy":true,"checks":{"database":true,"schema":true}}
```

## Formato das respostas

**Lista:**
```json
{ "data": [...], "count": 42, "limit": 50, "offset": 0 }
```

**Registro único:**
```json
{ "id": "018e4c72-...", "title": "Hello", "created_at": "...", "updated_at": "..." }
```

**Erro:**
```json
{ "error": "not found" }
```

As mensagens de erro da API são sempre em inglês.
