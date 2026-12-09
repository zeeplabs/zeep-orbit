---
title: Armazenamento de arquivos
---

# Armazenamento de arquivos

Cada app pode habilitar, de forma opcional, armazenamento de arquivos compatível com S3 (DigitalOcean Spaces, Magalu Cloud Storage, AWS S3, MinIO etc.).

## Configuração

Habilite o armazenamento no Dashboard, na aba **Storage (S3)**, ao criar ou editar um app:

| Campo | Descrição |
|-------|-----------|
| Bucket | Nome do bucket S3 |
| Region | Região (por exemplo, `us-east-1`, `nyc3`) |
| Endpoint | URL do provedor (por exemplo, `https://nyc3.digitaloceanspaces.com`) |
| Access Key ID | Chave de acesso S3 |
| Secret Access Key | Chave secreta S3 |

## Endpoints

| Método | Caminho | Descrição |
|--------|---------|-----------|
| POST | `/{app}/files` | Envia um arquivo (multipart) |
| GET | `/{app}/files` | Lista arquivos |
| GET | `/{app}/files/{id}` | Busca os metadados de um arquivo |
| GET | `/{app}/files/{id}/download?ttl=3600` | Baixa o arquivo (302 para uma URL assinada) |
| GET | `/{app}/files/{id}/url?ttl=3600` | Gera uma URL assinada |
| DELETE | `/{app}/files/{id}` | Apaga o arquivo |

Todos os endpoints exigem o token JWT do app.

## Exemplo

```bash
# Upload
curl -X POST localhost:8080/myapp/files \
  -H "Authorization: Bearer $TOKEN" \
  -F "file=@photo.jpg"

# Response: {"id":"uuid","name":"photo.jpg","size":2048576,"mime_type":"image/jpeg","url":"/myapp/files/uuid/download"}

# Download (redirects to signed S3 URL)
curl -L localhost:8080/myapp/files/uuid/download \
  -H "Authorization: Bearer $TOKEN"

# Get signed URL with custom TTL
curl localhost:8080/myapp/files/uuid/url?ttl=7200 \
  -H "Authorization: Bearer $TOKEN"
# → {"url":"https://bucket.s3.amazonaws.com/...?AWSAccessKeyId=..."}
```
