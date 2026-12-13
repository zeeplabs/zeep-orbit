## v1.15.0

Partial unique indexes, per-table row retention and a **security fix for index names**. **If more people than the operators can write to your apps (the `editor` role counts), upgrade soon.** Adds two system tables, created automatically on start (`CREATE TABLE IF NOT EXISTS`, safe during a rolling update); no data migration.

### Security

- **Index names are quoted as SQL identifiers, and validated.** Creating an index wrapped its name with Go's `%q`, which escapes a double quote as `\"`. Postgres does not read that as an escaped quote, so a name containing a double quote ended the identifier early and the rest ran as SQL, with Orbit's own database role, for anyone who could add an index to an app (REST table update, `orbit_create_table`, `orbit_add_table_index`; the `editor` role is enough). The name is now quoted with the driver's identifier quoting, a name longer than 63 bytes or not valid text is refused, and a new name must be a plain identifier. **Present since at least 1.11.1** (older versions were not checked). Self-hosted installs whose editors are all trusted staff are less exposed.
- **AI builder: an agent-written `.npmrc` is no longer reachable.** npm honors keys in a project-level `.npmrc` (a scoped registry, `script-shell`, `node-options`) that the executor cannot override, so it could redirect a package to another host. `.npmrc` is now a protected name like `.git` and `node_modules`, at any depth. A project template archive that contains one is refused when a session starts; none of the shipped templates has one, a custom template that does must drop it.

### What it adds

- **Partial unique indexes.** An index takes an optional `where` condition in the same structured clause format as row policies (column, operator from the allowlist, literal value, `AND`/`OR`): at most one `open` order per email, or unique among rows where `deleted_at IS NULL`. In the dashboard's index form and in `orbit_add_table_index`. A violation answers `409`. The condition may use `id`, `owner_id`, `created_at`, `updated_at` and `deleted_at`. (#78)
- **Per-table row retention.** An app admin sets a `timestamptz` reference column, a number of days (1-36500) and an optional literal-only condition. Every 15 minutes one replica **permanently deletes** the expired rows that match, in batches of 500, as a normal `DELETE` (foreign keys and `ON DELETE CASCADE` apply; soft delete is bypassed). A `NULL` reference never matches. Each table has a last-run summary and a run log (counts, outcome, error category, never row values), pruned after 90 days. A dropped or retyped column fails closed and deletes nothing. Configure it in the table's **Retention** tab, via `GET/PUT/DELETE /dashboard/api/apps/{id}/tables/{table}/retention` (plus `/preview` and `/runs`) or the MCP tools `orbit_get_table_retention` / `orbit_set_table_retention`. Changes are audit-logged by column and operator, never by literal value. **Tables without a retention config are untouched.** (#79)

### Read before upgrading

- **A new index name must be a plain identifier**: lowercase letters, digits and underscore, starting with a letter, up to 63 bytes (the rule for tables and columns). Index names already stored keep working. A name that already exists with a different table, uniqueness, columns or condition is refused with `409` instead of silently keeping the old index.
- **The retention save is a full replace and requires `clauses`** (`[]` for no condition). An omitted `clauses` is refused with `400`, so a call that only meant to change `days` cannot drop a stored condition and widen what is deleted.
- **Retention deletes for real.** Use the `/preview` count on a table before enabling it. A row the database refuses to delete (a `RESTRICT` foreign key, a cascade that outruns the statement timeout) stays in place and is reported as `fk_violation` or `timeout` in the run log while the table's other expired rows are still deleted.

### Also fixed

- Indexes: a unique index over rows that already hold duplicates answers `409`, and a literal Postgres rejects for the column type answers `400`, instead of a generic `500`; the response never carries row values.
- Dashboard: the Retention tab no longer shows a blank editable form to people who are not app admins.
- AI builder: a canary whose name does not resolve no longer counts as blocked (a setup whose only canaries do not resolve now reports `unverified`), the isolation banner no longer lingers after a builder restart, and the rebuilding message no longer overlaps the empty state.
- Python SDK 0.1.2 (already on PyPI): `login()`, `register()`, `auth.me()` and `auth.update_me()` no longer crash; responses ignore unknown keys. CI now runs the SDK tests.

### Known limitations

- The retention job and the index changes are covered by tests against Postgres 16 (including the injection, the refused-row fallback and the multi-replica lock), but the job was not observed running on a long-lived production-size table.
- The retention job takes a Postgres session advisory lock. Behind PgBouncer in **transaction** pooling mode session locks do not hold; the existing purge job has the same property. Not verified here.
- Index names that already exist from before this release are not rewritten or revalidated.

The full history is in [CHANGELOG.md](https://github.com/zeeplabs/zeep-orbit/blob/main/CHANGELOG.md).
