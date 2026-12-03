# GitHub sync: roteiro de teste da beta (T28)

Roteiro manual para validar o GitHub sync num servidor real. Cobre os Success Criteria de `spec.md`. A T1 (spike numa organização de teste) foi dispensada (decisão de 2026-11-30): o que ela mediria é medido aqui.

Tudo que foi testado até agora usou um GitHub fake. Nada abaixo foi observado contra o GitHub real.

**Regras do teste**
- Use um GitHub App instalado numa **organização**. Em conta pessoal a criação do repositório falha com `not_organization` (esse caso também é um teste, ver passo 12).
- Não cole token, chave privada nem segredo em nota, issue ou log. Registre só: passou, falhou, o que apareceu.
- `github_sync` nasce `off`. Ligue só para este teste.
- Desfazer: voltar `github_sync` para `off`. Isso para de escrever; **não apaga** os repositórios já criados no GitHub.

## 0. Antes de começar

| Item | Como conferir | Esperado |
| --- | --- | --- |
| Versão | rodapé/`/changelog` do dashboard | a beta com os PRs #93 a #100 |
| GitHub App em organização | GitHub, Settings da organização, Installed GitHub Apps | instalado, com as permissões que o Orbit pede ao App (criar repositório e escrever conteúdo) |
| Builder ligado | Integrações, AI Builder | disponível, sem aviso de indisponível |
| Render configurado | Integrações | configurado (sem ele o Publish dá `deploy_not_configured`) |
| Pendências do servidor | ver abaixo | resolvidas ou anotadas |

Pendências do servidor que apareceram antes deste teste: Ingress público do builder (remover), `BUILDER_NPM_REGISTRY` (conferir), tag da imagem (fixar em vez de usar tag móvel), probe do builder em `/healthz`.

Ligue: **Integrações, AI Builder, "Save AI Builder projects to GitHub"** para `Auto` e salve.

## 1. Projeto novo cria o repositório
1. Crie um projeto novo (nome no diálogo ou deixe a sugestão).
2. **Esperado:** no GitHub, um repositório **privado** na organização; no cabeçalho do projeto, o chip do repositório. Sem clicar em nada.
3. **Anote:** o nome criado; se `main` existe e é a branch padrão (não medido ainda: `SetDefaultBranch` roda em repositório vazio e o GitHub pode recusar com 422; se `main` não for a padrão, anote qual é).

## 2. Um commit por turno, `main` parado
1. Rode 3 turnos: dois que mudam código e um que não muda nada (por exemplo, uma pergunta).
2. **Esperado em `orbit/work`:** 2 commits de turnos (o turno sem mudança não gera commit), mais o commit inicial do projeto, se existir.
3. **Esperado em `main`:** só o commit inicial.
4. **Esperado no Render:** nenhum deploy (critério: zero deploys por turno espelhado).

## 3. Projeto nunca publicado tem o código no GitHub
Confira que os arquivos do último turno estão em `orbit/work` (critério: o código fica no GitHub mesmo sem Publish).

## 4. Publish com repositório
1. Publique. **Esperado:** nenhum repositório novo; `main` avança por fast-forward até a ponta de `orbit/work`; o app e o deploy do Render são criados.
2. **Esperado:** exatamente **um** repositório para o projeto (critério).
3. Rode mais um turno e confira que **nada** é implantado.
4. Publique de novo. **Esperado:** novo deploy; `main` avançou de novo.

## 5. Falha do GitHub durante um turno (opcional, afeta a organização)
Só faça se puder suspender a instalação do App sem atrapalhar outros projetos.
1. Comece um turno e suspenda a instalação do App no meio.
2. **Esperado:** o turno termina normalmente (status e snapshot intactos); o chip do repositório passa a mostrar atraso e depois `failed`.
3. Reative a instalação. **Esperado:** o repositório se recupera sozinho; os commits que faltavam aparecem em `orbit/work`.

## 6. Alguém mexeu na branch (`diverged`)
1. No GitHub, faça um commit manual em `orbit/work`.
2. Rode um turno. **Esperado:** estado `diverged`; o commit manual continua lá; **nada é sobrescrito**; aviso no cabeçalho.
3. Tente publicar. **Esperado:** recusa com mensagem de repositório alterado fora do Orbit (`sync_diverged`).
4. **O aviso nomeia o commit** em que o Orbit deixou `orbit/work`. Com o commit manual ainda lá, use **Check and resume sync** (ou "Verificar e retomar sincronização"). **Esperado:** continua `diverged`, mensagem `diverged` (reconcilie no GitHub), nada escrito no GitHub.
5. No GitHub, volte `orbit/work` para o commit nomeado (por exemplo, reset da branch para esse commit; faça isso só num repositório de teste). Use **Check and resume sync** de novo. **Esperado:** o repositório volta a `pending` e depois `synced`; o próximo turno é espelhado.
6. Se aparecer **Create a new repository** em vez do resume (divergência no primeiro push, sem commit registrado): crie, confira que o nome sugerido já é um nome livre (o slug do título está ocupado pelo repositório antigo, então deve vir com `-2`), e anote que o repositório antigo continua no GitHub sem alteração.
7. (Opcional, afeta só um repositório de teste) Apague o repositório no GitHub de um projeto `diverged` e use o resume. **Esperado:** erro de repositório não encontrado (502 `repo_not_found`), não "diverged". O projeto passa a `failed` com `repo_not_found` e o cabeçalho oferece **Create a new repository**: crie e confira que o novo repositório recebe os turnos de novo e que nada foi escrito no antigo. Num projeto `synced`, apague e tente publicar: **esperado** erro do GitHub (502), não "repositório alterado fora do Orbit"; no próximo turno o projeto fica `failed` com `repo_not_found` e o mesmo botão aparece.

## 7. Mensagens do Publish
Provoque, quando possível, e anote a mensagem exibida: `sync_pending` (publicar logo após um turno, com o repositório atrasado), `sync_failed` (após o passo 5), `sync_off` (desligue o sync num projeto que já tem repositório e tente publicar), `no_repository` (com o sync em `auto`, um projeto sem repositório e nunca publicado). Para `no_repository` e `sync_failed` a UI tem os botões **Create GitHub repository** (abre o nome do repositório; com o nome sugerido já ocupado, teste digitar outro e ver o aviso de nome em uso) e **Retry sync** no cabeçalho do projeto; as rotas `POST /dashboard/api/builder/sessions/{id}/repo` e `.../repo/sync` (sessão autenticada) servem para conferir as respostas (`201`, `202`, `409`, `502`).

## 8. GitHub desconectado
Desconfigure o GitHub (ou use um ambiente sem ele). **Esperado:** aviso com link adequado ao papel do usuário e Publish desabilitado.

## 9. Projeto publicado antes do sync
Use um projeto publicado antes da beta, ou publicado com o sync `off`. **Esperado:** republicar funciona pelo fluxo antigo (um commit por publish), sem criar repositório novo.

## 10. Sync `off`
Com `off`, um projeto novo **não** cria repositório e o primeiro Publish cria o repositório como antes. Religar o sync num projeto com turnos acumulados deve fazer o repositório alcançar os turnos pendentes.

## 11. Chamadas ao GitHub por turno (critério ainda sem medida)
No endpoint de métricas do Orbit, leia `builder_github_write_requests_total` antes e depois de um turno que muda N arquivos. Anote N e o aumento. O critério pede custo proporcional a N; a medida real de limite de escrita do GitHub **não existe ainda**. Leia também `builder_github_sync_total{result}`, `builder_github_sync_pending` e `builder_github_sync_duration_seconds`.

## 12. App em conta pessoal (opcional)
Se tiver uma conta pessoal com o App instalado, crie um projeto. **Esperado:** nenhum repositório criado; o projeto fica salvo só no Orbit, com aviso de que a instalação não é de organização.

## Registro
Para cada passo: **passou / falhou / não verificado**, com o motivo. Se algo sair do esperado, anote o passo, o estado do chip e o que apareceu no GitHub, sem segredos, e volte com isso para corrigir.

## Ainda sem verificação
- Limite de escrita do GitHub sob uso real.
- Resposta real do GitHub (422 ou outra) quando uma regra de proteção de branch rejeita a atualização de `main` ou `orbit/work`: o Orbit a trata como "alterado fora do Orbit".
- Contagem de `builder_github_write_requests_total`: ela inclui todo write do cliente GitHub (inclusive app de frontend e chave de deploy), então compare a diferença antes e depois de um turno.
- Branch padrão de repositório novo e vazio.
- `main` com commits feitos fora do Orbit antes do primeiro Publish.
- Acesso de administrador (não dono) às rotas do repositório e ao republish.
- App instalado em organização versus conta pessoal no servidor de teste.
