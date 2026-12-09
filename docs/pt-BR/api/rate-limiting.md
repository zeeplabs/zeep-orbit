---
title: Rate limiting
---

# Rate limiting

Cada app pode habilitar, de forma opcional, rate limiting por IP para proteger as suas APIs contra abuso.

## Configuração

Habilite o rate limiting no Dashboard, na aba **API**, ao criar ou editar um app:

| Campo | Descrição |
|-------|-----------|
| Enabled | Ativa o rate limiting para este app |
| Requests per minute | Máximo de requisições por IP em uma janela de 60 segundos |

## Como funciona

- Algoritmo de janela deslizante: conta as requisições por endereço IP
- Quando o limite é excedido, a API responde `429 Too Many Requests`
- O contador é zerado após 60 segundos sem atividade daquele IP
- Vale para todas as rotas `/{app}/*` (CRUD, autenticação e arquivos)

::: info
O rate limit é por pod. Com N réplicas, o limite efetivo é de até N × o valor configurado. Veja [Implantação](/pt-BR/deployment).
:::

## Exemplo

```bash
# After exceeding the limit:
curl localhost:8080/myapp/items -H "Authorization: Bearer $TOKEN"
# → 429 {"error":"too many requests"}
```

A resposta inclui o header `Retry-After: 60`, que indica quando o cliente pode tentar de novo.
