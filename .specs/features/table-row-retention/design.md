# Table Row Retention Design

**Spec**: `.specs/features/table-row-retention/spec.md`
**Status**: Approved (spec defaults confirmed 2026-12-10)

---

## Architecture Overview

```mermaid
graph TD
    UI[Dashboard: TableCard → Retention tab] -->|REST| H[dashboard.Handler retention handlers]
    MCP[mcpserver: orbit_set/get_table_retention] --> F[*ForUser functions]
    H --> F
    F -->|validate| B[provisioner.BuildRetentionWhere]
    F --> S[(zeep_system.table_retention)]
    F --> A[(zeep_system.audit_log)]
    R[RetentionRunner, 15 min ticker] -->|session advisory lock 'zeep-orbit-retention'| S
    R -->|BuildRetentionWhere on current columns| B
    R -->|batched DELETE ... SKIP LOCKED| T[(app schema tables)]
    R --> RL[(zeep_system.table_retention_runs)]
```

One server-wide runner. Each tick, the replica that wins a non-blocking session advisory lock processes every enabled config; the others no-op (same pattern as `PurgeExpiredSoftDeletes`, `internal/dashboard/purge.go`). Inside the run, each table is drained in short transactions of ≤500 rows using `FOR UPDATE SKIP LOCKED`, so end-user writes holding row locks are skipped rather than waited on.

---

## Code Reuse Analysis

| Component | Location | How to use |
|---|---|---|
| Clause validation/fold | `internal/provisioner/policy.go` `foldClauses`/`translateClause`/`quoteLiteral` | New exported `BuildRetentionWhere` reuses them; adds a literal-only pre-check. |
| Advisory-lock run pattern | `internal/dashboard/purge.go` | Same acquire-conn / `pg_try_advisory_lock` / unlock-with-`WithoutCancel` structure; all statements on the held connection (`DB_MAX_CONNS=1` safe). |
| Runner lifecycle | `internal/dashboard/builder_runtime.go` `Start`/`Stop`, `cmd/zeep/main.go` `srv.OnShutdown` | `RetentionRunner.Start(ctx)` / `Stop()` with cancel + done channel. |
| Authz + table lookup | `GetApp`, `role.CanManage()`, `findAppTableByName`, `ErrTableNotFound` (`handler.go`) | Same as table policies. |
| Clause JSON type | `dashboard.PolicyClause`, `toProvisionerClauses` (`table_policies_store.go`) | Stored in `clauses JSONB`. |
| Audit | `h.audit(...)` (`handler.go:2525`) | Actions `app.table_retention.set`, `app.table_retention.delete`; system run errors go to run log only. |
| Run-log list/purge | `webhook_deliveries_store.go` `ListDeliveries`/`PurgeExpiredDeliveries` | Mirror for `ListRetentionRuns`, prune 90 days inside the runner. |
| Table-drop cleanup | `DeleteAppTable` → `deleteTablePoliciesForTable` (`apps_store.go:777`) | Add `deleteTableRetentionForTable`. App delete is covered by `ON DELETE CASCADE`. |
| MCP tool shape | `orbit_set_table_rls_mode` / `orbit_list_table_policies` (`internal/mcpserver/tools.go`) | Same input struct + `*ForUser` + `mapWriteError`/`mapReadError`. |
| UI | `TableCard.tsx` tabs, `TablePolicies.tsx` clause editor, `api.ts` hooks, `useWebhookDeliveries` | New `TableRetentionTab.tsx`, hooks `useTableRetention`, `useSetTableRetention`, `useDeleteTableRetention`, `useTableRetentionRuns`, `usePreviewTableRetention`. |

### Reference/condition columns

App tables always carry system columns `created_at`, `updated_at` (`TIMESTAMPTZ NOT NULL`) and `deleted_at` (`TIMESTAMPTZ`) that are **not** in `AppTableRow.Columns` (`provisioner/table.go:168-170`). `created_at` is the most common retention reference, so the allowed reference set is: user columns with `type = "timestamptz"` ∪ {`created_at`, `updated_at`, `deleted_at`}. The same three (plus `owner_id` when the table has it — reuse is not needed; only add the timestamp system columns) are addable to the condition column map.

---

## Components

### `provisioner.BuildRetentionWhere`

- **Location**: `internal/provisioner/retention.go`
- **Interface**: `BuildRetentionWhere(refColumn string, days int, clauses []PolicyClause, tableColumns []config.ColumnConfig) (string, error)` — returns a boolean SQL expression, e.g. `"created_at" IS NOT NULL AND "created_at" < now() - make_interval(days => 30) AND ((...clauses...))`. Errors are `*ValidationError`.
- Validates: `identRe` on ref column, ref column ∈ allowed timestamptz set, `1 ≤ days ≤ 36500`, every clause `ValueSource ∈ {"literal", ""}` (empty only for unary), then `foldClauses` with the column map + system timestamp columns.
- `days` is an `int` formatted with `%d` — never a string.

### Store (`internal/dashboard/table_retention_store.go`)

```go
type TableRetention struct {
    AppID       string         `json:"app_id"`
    TableName   string         `json:"table_name"`
    Column      string         `json:"column"`
    Days        int            `json:"days"`
    Clauses     []PolicyClause `json:"clauses"`
    Enabled     bool           `json:"enabled"`
    LastRunAt   *time.Time     `json:"last_run_at"`
    LastDeleted *int64         `json:"last_deleted"`
    LastOutcome *string        `json:"last_outcome"`
    UpdatedAt   time.Time      `json:"updated_at"`
}
type RetentionRun struct {
    ID, TableName string; StartedAt, FinishedAt time.Time
    RowsDeleted int64; Status string /* ok|partial|error */; ErrorCode string /* invalid_config|fk_violation|timeout|internal */
}
```

Functions: `GetTableRetention`, `UpsertTableRetention`, `DeleteTableRetention`, `deleteTableRetentionForTable`, `ListRetentionRuns(limit, offset)`, `ListEnabledRetentions`, `recordRetentionRun`, `PurgeExpiredRetentionRuns(days)`.

### Shared operations (`internal/dashboard/table_retention.go`)

- `(h) GetTableRetentionForUser(ctx, user, appID, table) (*TableRetention, error)` — `CanManage`; returns `nil, nil` when unset.
- `(h) SetTableRetentionForUser(ctx, user, appID, table, in RetentionInput, ip)` — `CanManage`, `findAppTableByName`, `BuildRetentionWhere` validation, upsert, audit with before/after.
- `(h) DeleteTableRetentionForUser(...)` — audit.
- `(h) ListRetentionRunsForUser(...)`.
- `(h) PreviewTableRetentionForUser(ctx, user, appID, table, in)` → `int64` count via `SELECT count(*) FROM schema.table WHERE <expr>` inside `pool.WithTimeout` (5 s). No row data returned.

`RetentionInput{Column string; Days int; Clauses []PolicyClause; Enabled *bool}` — `Enabled` nil means `true` on create, unchanged on update.

### REST (`internal/server/server.go`, all `RequireAuth`)

| Method | Path | Handler |
|---|---|---|
| GET | `/api/apps/{id}/tables/{table}/retention` | 200 config or `null` |
| PUT | `/api/apps/{id}/tables/{table}/retention` | upsert; 400 on `*provisioner.ValidationError` |
| DELETE | `/api/apps/{id}/tables/{table}/retention` | 204 |
| POST | `/api/apps/{id}/tables/{table}/retention/preview` | `{ "count": n }` |
| GET | `/api/apps/{id}/tables/{table}/retention/runs?limit&offset` | runs list |

### `RetentionRunner` (`internal/dashboard/retention_runner.go`)

- `NewRetentionRunner(pool *db.Pool, log *slog.Logger) *RetentionRunner`; `Start(ctx)`, `Stop(ctx) error`; `RunOnce(ctx) (RetentionSummary, error)` exported for tests.
- Interval 15 min; first run 1 min after boot (avoid boot storms when all replicas restart together).
- `RunOnce`: acquire conn → `pg_try_advisory_lock(hashtext('zeep-orbit-retention'))` → load enabled configs joined with `app_tables.columns` and `apps.name` → per config:
  1. `BuildRetentionWhere` with current columns. Fails → status `error`/`invalid_config`, no delete.
  2. Loop: `BEGIN; SET LOCAL statement_timeout = '10s'; DELETE FROM s.t WHERE ctid IN (SELECT ctid FROM s.t WHERE <expr> LIMIT 500 FOR UPDATE SKIP LOCKED); COMMIT` — stop when affected < 500 or 30 s table budget elapsed (`partial`).
  3. Errors: SQLSTATE `23503` → `fk_violation`; `57014` → `timeout`; else `internal` (real error to `slog`, never to the run log/API).
  4. Update `last_run_at/last_deleted/last_outcome`; insert run row only when `deleted > 0` or status ≠ `ok`.
- After all configs: `PurgeExpiredRetentionRuns(90)`.
- Per-app failure never aborts other configs.

### MCP (`internal/mcpserver/tools.go`)

- `orbit_get_table_retention{app_id, table_name}` → `{retention: TableRetention|null}`.
- `orbit_set_table_retention{app_id, table_name, column, days, clauses?, enabled?, remove?}` → `remove: true` calls delete; otherwise set. Update `instructions.go`, README tool count, `.agents/skills/orbit-usage/references/mcp-tools.md`.

---

## Data Models (zeep_system, appended to `ProvisionZeepSystem` stmts)

```sql
CREATE TABLE IF NOT EXISTS zeep_system.table_retention (
  app_id       UUID NOT NULL REFERENCES zeep_system.apps(id) ON DELETE CASCADE,
  table_name   TEXT NOT NULL,
  column_name  TEXT NOT NULL,
  days         INTEGER NOT NULL CHECK (days BETWEEN 1 AND 36500),
  clauses      JSONB NOT NULL DEFAULT '[]',
  enabled      BOOLEAN NOT NULL DEFAULT true,
  last_run_at  TIMESTAMPTZ,
  last_deleted BIGINT,
  last_outcome TEXT,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  created_by   UUID REFERENCES zeep_system.dashboard_users(id) ON DELETE SET NULL,
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_by   UUID REFERENCES zeep_system.dashboard_users(id) ON DELETE SET NULL,
  PRIMARY KEY (app_id, table_name)
);
CREATE TABLE IF NOT EXISTS zeep_system.table_retention_runs (
  id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  app_id       UUID NOT NULL REFERENCES zeep_system.apps(id) ON DELETE CASCADE,
  table_name   TEXT NOT NULL,
  started_at   TIMESTAMPTZ NOT NULL,
  finished_at  TIMESTAMPTZ NOT NULL,
  rows_deleted BIGINT NOT NULL,
  status       TEXT NOT NULL CHECK (status IN ('ok','partial','error')),
  error_code   TEXT
);
CREATE INDEX IF NOT EXISTS table_retention_runs_lookup_idx
  ON zeep_system.table_retention_runs (app_id, table_name, started_at DESC);
```

Additive only (`IF NOT EXISTS`); no change to existing tables.

---

## Error Handling Strategy

| Scenario | Handling | User impact |
|---|---|---|
| Invalid column/days/clause/claim source | `*provisioner.ValidationError` → 400 / MCP error, English | Fixable message |
| Not admin | `ErrForbidden` → 403 | — |
| Config invalid at run time | run `error/invalid_config`, nothing deleted | Visible in run log + `last_outcome` |
| FK restrict | `error/fk_violation`, batch rolled back, retried next tick | Visible |
| Statement timeout / lock contention | `error/timeout` | Retried next tick |
| Any other DB error | `slog` with real error; run log `internal` | No raw error leaks |
| Preview timeout | 504-equivalent → 400 `"preview timed out"` | Message |

---

## Tech Decisions

| Decision | Choice | Rationale |
|---|---|---|
| Replica coordination | One session advisory lock per run (not per table) | Proven in `purge.go`; avoids duplicate run-log rows; SKIP LOCKED still protects against end-user row locks. |
| Batch selection | `ctid IN (SELECT ctid ... LIMIT 500 FOR UPDATE SKIP LOCKED)` | Works for any table regardless of PK shape; within one tx ctid is stable. |
| Interval | `make_interval(days => N)` with int | No string interpolation of the duration. |
| DB time | `now()` in SQL | Spec edge case: DB clock, not server clock. |
| Hard delete | Always `DELETE` | Confirmed default; bypasses soft-delete purge. |
| Run separate from `runPurge` | Own 15-min runner | 6 h is too coarse; own lifecycle with shutdown. |
