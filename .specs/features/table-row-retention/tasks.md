# Table Row Retention Tasks

**Design**: `.specs/features/table-row-retention/design.md`
**Status**: Done (pending review)

Gate (backend): `go build ./... && go vet ./... && go test -p 1 -parallel 4 ./... && gofmt -l <changed>`
Gate (frontend, `internal/dashboard/ui`): `npx tsc -b && npm test && npm run build`

---

## Execution Plan

```
T1 → T2 → T3 → T4 → T5 → T6
                 └→ T7 (MCP)
                 └→ T8 (UI) → T9 (docs)
```

T1–T6 sequential (each builds on the previous). T7 and T8 depend on T4 and are independent of each other. T9 last.

---

## Tasks

### T1: `provisioner.BuildRetentionWhere`
- **Where**: `internal/provisioner/retention.go`, `retention_test.go`
- **Done when**: unit tests (written first, failing) cover: valid ref user column / `created_at`; non-timestamptz ref → error; unknown ref → error; days 0/36501 → error; `claim` clause → error; literal `=`, `IN`, unary `IS NULL`; quote escaping; `NULL` exclusion in output; AND/OR fold.
- **Reqs**: RETAIN-02, 03, 04, 08 (SQL shape)

### T2: zeep_system migration
- **Where**: `internal/dashboard/provisioner.go` (append stmts)
- **Done when**: `ProvisionZeepSystem` runs twice cleanly in integration test; tables exist.
- **Reqs**: RETAIN-01, 12

### T3: Store
- **Where**: `internal/dashboard/table_retention_store.go` (+ `_test.go`, integration), hook in `DeleteAppTable`
- **Done when**: get/upsert/delete/list-runs/record-run/purge-runs round-trip; dropping a table removes its config.
- **Reqs**: RETAIN-01, 05, 12, 13, 17

### T4: Shared `*ForUser` ops + REST handlers + routes
- **Where**: `internal/dashboard/table_retention.go`, `internal/server/server.go`
- **Done when**: handler integration tests: admin set/get/delete/preview/runs; editor → 403; text column → 400; claim clause → 400; audit rows written.
- **Reqs**: RETAIN-01–07, 13, 16

### T5: `RetentionRunner.RunOnce`
- **Where**: `internal/dashboard/retention_runner.go` (+ integration test)
- **Done when**: tests prove: only expired+matching+non-NULL rows deleted; disabled/unset untouched; >500 rows drained in batches; invalid config → `error/invalid_config`, nothing deleted; FK restrict → `fk_violation`; two concurrent `RunOnce` delete each row once (sum of reported = rows removed); run log has no row values; last_* fields updated; 0-row ok run not logged.
- **Reqs**: RETAIN-08–12, 17

### T6: Runner lifecycle wiring
- **Where**: `cmd/zeep/main.go`
- **Done when**: `Start` on boot, `srv.OnShutdown(runner.Stop)`; build passes.
- **Reqs**: RETAIN-10

### T7: MCP tools
- **Where**: `internal/mcpserver/tools.go`, `instructions.go`, tests in `tools_write_test.go`/`tools_test.go`
- **Done when**: set/get/remove round-trip; claim clause → error; non-admin → error.
- **Reqs**: RETAIN-14

### T8: Dashboard Retention tab
- **Where**: `ui/src/components/TableRetentionTab.tsx`, `TableCard.tsx`, `ui/src/lib/api.ts`, locales en + pt-BR, vitest
- **Done when**: tab renders config, timestamptz-only picker incl. system columns, days input, literal-only clause editor, enable toggle, destructive confirmation, preview count, run history; toasts on errors; tests pass.
- **Reqs**: RETAIN-15, 16

### T9: Docs
- **Where**: `CHANGELOG.md` `[Unreleased]`, `README.md` + 3 translations (feature row + MCP tool count), `.agents/skills/orbit-usage/references/mcp-tools.md`, spec traceability statuses
- **Reqs**: all
