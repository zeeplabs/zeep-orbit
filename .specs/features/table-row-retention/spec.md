# Table Row Retention Specification

Source: GitHub issue #79 ("Retenção de linhas por tabela (expiração automática por coluna de data)").

## Problem Statement

An Orbit app has no way to delete rows automatically once they pass a deadline. This shows up in retention requirements (LGPD: delete personal data once its purpose ends), in cleanup of expired tokens/invites, and in log tables. Today every app needs an external job — which means a database credential living outside Orbit — or does the cleanup client-side, which only runs when someone opens the right screen.

## Goals

- [ ] An app admin can configure, per table, "delete rows whose `<timestamptz column>` is older than N days (and that match an optional condition)" from the Dashboard or the MCP server, without any external job or credential.
- [ ] Expired rows matching the condition are deleted by the Orbit server on its own, in small batches, with no duplicate or conflicting work across replicas.
- [ ] Every run is recorded (table, rows deleted, outcome) with no row content, so an admin can prove the policy is running.
- [ ] Tables without retention behave exactly as before.

## Out of Scope

| Feature | Reason |
|---|---|
| Soft delete / archive-before-delete / export of expired rows | Different feature. Retention here is a hard `DELETE`; an app that needs an archive keeps it in another table or system. |
| Free SQL conditions | Same governance reason the issue rejects `pg_cron`: conditions use the structured clause format only. |
| Claim-based conditions (`ValueSource = "claim"`) | The job runs with no end-user JWT, so claims have no value. Literal-only. |
| Reference columns of type `timestamp` (without time zone) or `date` | Issue scopes to `timestamptz`; other types carry time-zone ambiguity. Can be added later. |
| Per-table schedule / cron expression | One server-wide cadence is enough for "older than N days"; per-table schedules add a scheduler for no clear gain. |
| Retention on Orbit's own system tables (`zeep_system.*`) | Only app tables. System log retention is a separate concern. |
| Pre-save preview of "how many rows would be deleted now" | Desirable (P3 below) but not required to ship the MVP. |

---

## Assumptions & Open Questions

| Assumption / decision | Chosen default | Rationale | Confirmed? |
|---|---|---|---|
| Duration unit | Whole days, `1 ≤ days ≤ 36500` | Issue example is "90 dias"; a day floor avoids a typo (e.g. minutes) wiping a table in one tick. | y |
| Job cadence | Fixed server-wide interval (every 15 min), not configurable in v1 | No new env var to document; "older than N days" tolerates 15 min of lag. | y |
| Batch size | Fixed 500 rows per `DELETE`, loop until a batch returns fewer than 500 or a per-table time budget (~30 s) is hit; remainder continues next tick | Short transactions, bounded lock time, no long-running job blocking shutdown. | y |
| Who can configure | App admin only (`role.CanManage()`, same gate as table policies; RLS mode uses the looser `CanWrite()`, admin+editor) | Retention is as destructive as a policy change; reuse the stricter existing gate. | y |
| Interaction with soft delete (`deleted_at`, global `PurgeExpiredSoftDeletes`) | Retention always hard-deletes (`DELETE`), regardless of the app's soft-delete setting; already soft-deleted rows are deleted too if they match | The issue asks for removal (LGPD); soft-deleting would keep the personal data for another `retention_days`. Config field named `days`, not `retention_days`, to avoid confusion with the existing system setting. | y |
| Enable/disable | Config has an `enabled` flag; disabling keeps the config but stops deletions | Lets an admin pause without losing the setup. | y |
| Reference column dropped/renamed or retyped after config | The run for that table fails validation, is logged as `error` with a fixed message, and deletes nothing; config stays until fixed or removed | Never guess a different column; fail closed. | y |
| Condition column dropped later | Same as above: fail closed, log `error`, delete nothing | Dropping a condition column must never widen what gets deleted. | y |
| Run-log retention | Keep run-log entries for 90 days, pruned by the same job | Avoid the log itself growing forever; enough history for audits. | y |
| Runs with 0 rows deleted | Not logged individually; the table config shows `last_run_at` / `last_deleted` instead | Prevents a log row per table every 15 min with nothing in it. | y |
| Config changes | Recorded in the existing audit log (who, when, table, old/new config) | Destructive setting; must be traceable. | y |

**Open questions:** none — defaults above confirmed by Julio on 2026-12-10.

---

## User Stories

### P1: Admin configures retention for a table ⭐ MVP

**User Story**: As an app admin, I want to set a reference column, a number of days and an optional condition on a table, so that old rows are removed without me running anything.

**Why P1**: Without configuration there is nothing to run.

**Acceptance Criteria**:

1. WHEN an app admin saves a retention config with a `timestamptz` column of the table and `days` within range THEN the system SHALL persist it as enabled and return it.
2. IF the reference column does not exist on the table or is not `timestamptz` THEN the system SHALL reject the save with `400` and an English error naming the problem.
3. IF `days` is missing, not an integer, or outside `1..36500` THEN the system SHALL reject the save with `400`.
4. WHEN the config includes condition clauses THEN the system SHALL validate them with the same column/operator/logic rules as policy clauses, SHALL accept only `literal` value sources (or unary operators), and SHALL reject any `claim` source with `400`.
5. WHEN an admin removes the retention config THEN the system SHALL stop deleting rows from that table from the next run on.
6. WHEN an admin disables retention THEN the system SHALL keep the config but SHALL NOT delete rows until it is enabled again.
7. IF the caller lacks the permission that manages table policies for that app THEN the system SHALL reject with `403` and change nothing.
8. WHEN a config is created, changed or removed THEN the system SHALL write an audit-log entry (actor, app, table, before/after config). Conditions are recorded by column, operator and logic only, never by their literal values (they are typed by an admin and can be personal data).

**Independent Test**: `PUT` a config for a table with a `timestamptz` column and `days = 30`; `GET` returns it. `PUT` with a `text` column returns `400`.

---

### P1: Server deletes expired rows on its own ⭐ MVP

**User Story**: As an app admin, I want rows older than the configured deadline (and matching the condition) to disappear without any client action, so that retention holds even if nobody opens the app.

**Why P1**: This is the actual outcome the issue asks for.

**Acceptance Criteria**:

1. WHEN the job runs for an enabled config THEN the system SHALL delete exactly the rows where `<column> < now() - <days> days` AND the condition (if any) holds.
2. The system SHALL NOT delete a row whose reference column is `NULL`.
3. The system SHALL NOT delete rows that fail the condition, or whose reference column is within the deadline.
4. The delete SHALL run with the system role, outside end-user RLS, and SHALL behave like a normal `DELETE` with respect to foreign keys (`ON DELETE CASCADE` cascades; `RESTRICT`/`NO ACTION` makes that batch fail and be logged as `error`).
5. The system SHALL delete in batches of at most 500 rows per transaction, selecting candidates with `FOR UPDATE SKIP LOCKED`.
6. WHEN two or more replicas run the job at the same time THEN each table's retention SHALL be processed by at most one replica per tick, and no row SHALL be counted as deleted twice.
7. WHEN the job is interrupted (shutdown, crash) mid-table THEN the next run SHALL continue from what is left, with no extra side effects (idempotent).
8. WHEN a table has no retention config THEN the system SHALL NOT read from or write to it.

**Independent Test**: Table with rows at `now()-40d`, `now()-10d`, and `NULL`; config `days = 30`. After one run only the `-40d` row is gone.

---

### P1: Admin sees that retention ran ⭐ MVP

**User Story**: As an app admin, I want a per-table run history with counts, so that I can show an auditor the policy is enforced.

**Why P1**: Issue acceptance criterion "log de execução sem dado das linhas"; also the only way an admin notices a broken config.

**Acceptance Criteria**:

1. WHEN a run deletes ≥1 row or ends in `error` THEN the system SHALL record an entry with app, table, start/end time, rows deleted, and outcome (`ok` / `partial` (time budget hit) / `error`).
2. A run-log entry SHALL NOT contain row values, primary keys or condition literals — only counts, timestamps, outcome, and a fixed error category.
3. The table's retention config SHALL expose `last_run_at`, `last_deleted` and `last_outcome`.
4. The Dashboard SHALL list the most recent run-log entries for a table, newest first, paginated.
5. Run-log entries older than 90 days SHALL be pruned automatically.

**Independent Test**: After the run in the previous story, `GET` the run log for the table shows one `ok` entry with `deleted = 1` and no row data.

---

### P1: MCP parity ⭐ MVP

**User Story**: As an agent operating an Orbit app through MCP, I want `orbit_set_table_retention` and `orbit_get_table_retention`, so that retention can be set up without the Dashboard.

**Acceptance Criteria**:

1. `orbit_set_table_retention` SHALL accept app, table, column, days, enabled and clauses (required: `[]` for no condition, because the call is a full replace and an omitted key would silently drop the stored condition), run the same validation and permission checks as the REST endpoint, and write the same audit entry.
2. `orbit_set_table_retention` SHALL support removing the config (explicit `remove: true`), not by omitting fields.
3. `orbit_get_table_retention` SHALL return the config (or "none") plus `last_run_at`, `last_deleted`, `last_outcome`.
4. Tool errors SHALL be in English, same as REST.

**Independent Test**: Call `orbit_set_table_retention` then `orbit_get_table_retention`; values match. Call with a `claim` clause → error.

---

### P2: Dashboard UI to configure retention

**User Story**: As an app admin, I want a "Retention" section on the table settings screen, so that I can configure and pause retention without the API.

**Why P2**: REST + MCP already make the feature usable; the UI is the expected surface for most admins and ships in the same release unless split.

**Acceptance Criteria**:

1. The table screen SHALL show a Retention section with: column picker (only `timestamptz` columns), days input, condition builder (reusing the policy clause editor restricted to literal values), enabled toggle, save, remove.
2. WHEN the table has no `timestamptz` column THEN the section SHALL explain that and SHALL NOT allow saving.
3. Before saving or enabling, the UI SHALL show a confirmation stating that matching rows will be permanently deleted.
4. The section SHALL show last run time/count/outcome and the run history.
5. All strings SHALL be in `en.json` and `pt-BR.json`; mutation errors SHALL show a toast.

---

### P3: Preview of affected rows

**User Story**: As an app admin, I want to see how many rows a config would delete right now before enabling it, so that I don't wipe a table by mistake.

**Acceptance Criteria**:

1. WHEN an admin requests a preview for a (possibly unsaved) config THEN the system SHALL return the count of rows that the next run would delete, without deleting anything and without returning row content.

---

## Edge Cases

- WHEN the table is dropped THEN its retention config and run log SHALL be removed with it (no orphan job).
- WHEN the app is deleted THEN all of its retention configs SHALL be removed.
- WHEN the reference column or a condition column no longer exists or changed type THEN the run SHALL delete nothing and log `error` (category `invalid_config`).
- WHEN a batch fails on a FK `RESTRICT` THEN the run SHALL stop for that table, log `error` (category `fk_violation`), and retry on the next tick; other tables SHALL still be processed.
- WHEN the database of one app is unreachable THEN other apps' retention SHALL still run.
- WHEN a table has millions of expired rows THEN the run SHALL stop at the time budget, log `partial`, and continue next tick.
- WHEN the server clock and DB clock differ THEN `now()` SHALL be the database's, not the server's.
- WHEN `IN` / `NOT IN` literal lists or unary operators (`IS NULL`, …) are used THEN they SHALL behave as in policies.

---

## Requirement Traceability

| Requirement ID | Story | Phase | Status |
|---|---|---|---|
| RETAIN-01 | P1 config AC1: save valid config | Tasks | Verified (table_retention_test.go SetGetDeleteAndAudit) |
| RETAIN-02 | P1 config AC2: reject bad column/type | Tasks | Verified (provisioner retention_test.go + handler Validation) |
| RETAIN-03 | P1 config AC3: reject bad days | Tasks | Verified (same) |
| RETAIN-04 | P1 config AC4: literal-only structured clauses | Tasks | Verified (same + MCP RejectsClaimAndBadDays) |
| RETAIN-05 | P1 config AC5/AC6: remove / disable | Tasks | Verified (SetGetDeleteAndAudit, DisabledAndUnconfiguredUntouched) |
| RETAIN-06 | P1 config AC7: permission check | Tasks | Verified (EditorForbidden REST + MCP) |
| RETAIN-07 | P1 config AC8: audit-log entry | Tasks | Verified (audit count in SetGetDeleteAndAudit) |
| RETAIN-08 | P1 job AC1–AC3: exact delete set, NULL never deleted | Tasks | Verified (Runner DeletesOnlyExpiredMatchingNonNull) |
| RETAIN-09 | P1 job AC4: system role, FK semantics | Tasks | Verified (FKRestrictLoggedAndOthersContinue) |
| RETAIN-10 | P1 job AC5–AC7: batches, SKIP LOCKED, multi-replica, idempotent | Tasks | Verified (BatchesAndSkipsLockedRows, TimeBudgetPartial, ConcurrentReplicasDeleteOnce) |
| RETAIN-11 | P1 job AC8: tables without config untouched | Tasks | Verified (DisabledAndUnconfiguredUntouched) |
| RETAIN-12 | P1 log AC1–AC3: run log without row data, last-run fields | Tasks | Verified (runner tests assert run log + last_*) |
| RETAIN-13 | P1 log AC4–AC5: list + 90-day prune | Tasks | Verified (PrunesOldRunLog; list via handler) |
| RETAIN-14 | P1 MCP AC1–AC4 | Tasks | Verified (tools_table_retention_test.go) |
| RETAIN-15 | P2 Dashboard UI | Tasks | Verified (TableRetentionTab.test.tsx; manual UAT pending) |
| RETAIN-16 | P3 preview count | Tasks | Verified (PreviewTableRetention test + UI test) |
| RETAIN-17 | Edge cases: drop table/app, invalid config, FK error, unreachable DB | Tasks | Verified (DeleteAppTable_RemovesRetention, InvalidConfigDeletesNothing, FK test); unreachable-DB case not tested (single DB per deployment) |

**Coverage:** 17 total, 17 mapped to tasks (T1–T9).

---

## Success Criteria

- [ ] Integration test proves only expired, condition-matching, non-NULL rows are deleted.
- [ ] Integration test with two concurrent job instances deletes each row once and reports a total equal to the rows removed.
- [ ] No row values appear in run-log rows, server logs, or API responses of the run log.
- [ ] Existing test suite passes unchanged (tables without retention unaffected).
