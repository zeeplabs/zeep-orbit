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

## Editar um app

- Clique no card do app (ou pressione Enter sobre o nome) para abrir os detalhes
- Altere tabelas e colunas
- As alterações são aplicadas de forma idempotente
- A aba **API** tem o botão **Open API documentation**, a mesma documentação do botão **API docs** do card

## Apagar um app

- Passe o mouse sobre o card do app e clique no ícone de lixeira
- Confirme a exclusão
- Atenção: isso remove só o registro do app em `zeep_system`, não o schema do PostgreSQL
