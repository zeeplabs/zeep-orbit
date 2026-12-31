---
title: Criando apps
---

# Criando apps

O dashboard permite criar e gerenciar apps sem escrever YAML.

## Criar um app

1. Clique em **Novo App**
2. Informe o nome do app (minúsculas, letras, números e underscores)
3. Configure os **Login Providers**: ative e-mail/senha e/ou Google OAuth
4. Adicione as **Tabelas**: defina colunas com nome e tipo
5. Clique em **Create**

O app é provisionado na hora: o schema é criado no PostgreSQL, as tabelas são criadas e a API REST fica disponível.

## Login com Google: URLs de redirecionamento permitidas

`GET /{app}/auth/google/login?redirect=<url>` envia o JWT e o refresh token do usuário para `<url>` (como `#token=...&refresh_token=...`, leia como parâmetros de query) depois do login. O Orbit só faz isso para URLs cadastradas em **Login → Google → URLs de redirecionamento permitidas**. Qualquer outro valor é recusado com `400 redirect URL not allowed`, antes de o usuário ir para o Google. Lista vazia recusa todo `redirect`. Sem `redirect`, o callback devolve `token` e `refresh_token` em JSON. Renove com `POST /{app}/auth/refresh`.

A verificação roda de novo no callback, então remover uma entrada também interrompe logins em andamento (com várias réplicas, assim que cada uma recarregar a config do app, em alguns segundos).

Uma URL por linha. Regras:

- `https` para qualquer host. `http` só para `127.0.0.1`, `[::1]` e `localhost`.
- O host precisa ser ASCII: domínios internacionalizados vão em punycode (`xn--...`). Endereços IP precisam estar na forma canônica: `127.0.0.1` (não `127.1`, `0x7f.1` nem `2130706433`) e `[::1]`.
- Esquema, host, porta e path precisam bater exatamente. Query string no `redirect` é aceita e mantida; fragmento é recusado.
- Só dois curingas:
  - `*` como porta, em `127.0.0.1`, `[::1]` ou `localhost` (apps desktop que escutam em porta aleatória, RFC 8252).
  - `*` como último segmento inteiro do path: casa exatamente um segmento de letras, dígitos, `-` e `_` (até 128).
- No máximo 20 entradas.

Exemplos:

```
https://app.example.com/auth/done
http://localhost:5173
http://127.0.0.1:*/cb/*
```

O último aceita `http://127.0.0.1:53127/cb/Zx9_aB-3`, mas não `http://localhost:53127/cb/x` (host diferente) nem `http://127.0.0.1:53127/cb/` (segmento vazio).

## Editar um app

- Clique no card do app (ou pressione Enter sobre o nome) para abrir os detalhes
- Altere tabelas e colunas
- As alterações são aplicadas de forma idempotente
- A aba **API** tem o botão **Open API documentation**, a mesma documentação do botão **API docs** do card

## Apagar um app

- Passe o mouse sobre o card do app e clique no ícone de lixeira
- Confirme a exclusão
- Atenção: isso remove só o registro do app em `zeep_system`, não o schema do PostgreSQL
