---
title: Licenciamento Enterprise
---

# Licenciamento Enterprise

::: warning
Tradução de conveniência. Os textos jurídicos em inglês (`LICENSE`, `internal/enterprise/LICENSE` e `COMMERCIAL_TERMS.md`) prevalecem em caso de divergência. Em dúvida sobre licenciamento, valide com o jurídico antes de decidir.
:::

O Zeep Orbit usa um modelo de licença dupla.

- **Core**: tudo neste repositório, exceto os diretórios enterprise abaixo, é licenciado sob MIT e pode ser usado, hospedado e modificado livremente, sem restrição.
- **Enterprise**: o código em `internal/enterprise/` e o seu espelho no frontend, `internal/dashboard/ui/src/enterprise/`, é source-available: você pode ler, estudar e modificar à vontade, e executar em ambientes que não são de produção sem uma chave de licença. Executar em produção exige uma Enterprise License Key ativa.

## Por quê

O produto core continua aberto e pode ser hospedado por você, sem prazo. A Zeep Tecnologia financia a evolução do código enterprise por meio de uma assinatura que libera recursos enterprise específicos em produção, sem limitar o número de usuários, apps ou servidores que você executa.

## O que você pode fazer sem chave de licença

- Ler, estudar, fazer fork e modificar o código dos diretórios enterprise.
- Executá-lo em desenvolvimento, CI, staging ou qualquer outro ambiente que não seja de produção.
- Contribuir com mudanças para o repositório oficial.

## O que exige uma Enterprise License Key

- Executar o código dos diretórios enterprise (ou uma modificação dele) em um ambiente de produção.

## O que a Enterprise License Key não restringe

- Número de usuários, assentos, aplicações, projetos, servidores ou ambientes.
- Onde você faz o deploy (qualquer país, respeitadas a lei aplicável e as sanções).
- Usar o Zeep Orbit, incluindo os recursos enterprise, como infraestrutura interna dos seus próprios produtos: um produto SaaS que você construa sobre o Zeep Orbit não passa a estar sujeito às restrições enterprise.

## O que ela restringe

Uma Enterprise License Key padrão não autoriza revender, hospedar ou, de outra forma, oferecer o Zeep Orbit a terceiros como produto ou serviço concorrente (por exemplo: hospedagem gerenciada do Zeep Orbit, white-label, OEM, ou deixar terceiros executarem tenants independentes do Orbit sob a sua chave). Isso exige uma Reseller License Key à parte, sob um contrato comercial próprio.

## Condições comerciais

Prazo da licença, preço, cobrança, renovação automática e o período de carência após uma falha de pagamento são regidos pelos [Zeep Orbit Enterprise Commercial Subscription Terms](https://github.com/zeeplabs/zeep-orbit/blob/main/COMMERCIAL_TERMS.md), e não pela licença do código-fonte. O modelo atual é uma assinatura anual via Stripe, com sete dias de carência após o vencimento ou uma renovação que falhou, antes de os recursos enterprise serem suspensos. A suspensão nunca afeta o core licenciado sob MIT e nunca apaga os seus dados.

## Texto jurídico completo

- [`LICENSE`](https://github.com/zeeplabs/zeep-orbit/blob/main/LICENSE): licença MIT do core, com a indicação da licença dupla.
- [`LICENSING.md`](https://github.com/zeeplabs/zeep-orbit/blob/main/LICENSING.md): visão geral do modelo de licenciamento.
- [`internal/enterprise/LICENSE`](https://github.com/zeeplabs/zeep-orbit/blob/main/internal/enterprise/LICENSE): Enterprise Source License (em inglês, o texto que vale).
- `internal/enterprise/LICENSE.pt-BR.md`: tradução em português, só por conveniência.
- [`COMMERCIAL_TERMS.md`](https://github.com/zeeplabs/zeep-orbit/blob/main/COMMERCIAL_TERMS.md): termos da assinatura (em inglês, o texto que vale), com tradução em português em `COMMERCIAL_TERMS.pt-BR.md`.
