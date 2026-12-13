package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeeplabs/zeep-orbit/internal/db"
)

// TableRetention is one table's row-retention config (table-row-retention
// spec): delete rows whose Column is older than Days and that match Clauses
// (literal-only policy clauses). LastRunAt/LastDeleted/LastOutcome summarize
// the latest runner pass over this table.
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
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

// RetentionRun is one run-log entry. It never carries row values, keys or
// condition literals — only counts, timing and a fixed error category
// (RETAIN-12).
type RetentionRun struct {
	ID          string    `json:"id"`
	TableName   string    `json:"table_name"`
	StartedAt   time.Time `json:"started_at"`
	FinishedAt  time.Time `json:"finished_at"`
	RowsDeleted int64     `json:"rows_deleted"`
	Status      string    `json:"status"`
	ErrorCode   string    `json:"error_code,omitempty"`
}

// Run outcomes and error categories stored in table_retention.last_outcome,
// table_retention_runs.status and table_retention_runs.error_code.
const (
	RetentionStatusOK      = "ok"
	RetentionStatusPartial = "partial"
	RetentionStatusError   = "error"

	RetentionErrInvalidConfig = "invalid_config"
	RetentionErrFKViolation   = "fk_violation"
	RetentionErrTimeout       = "timeout"
	RetentionErrInternal      = "internal"
)

const tableRetentionColumns = `app_id, table_name, column_name, days, clauses, enabled,
	last_run_at, last_deleted, last_outcome, created_at, updated_at`

func scanTableRetention(row pgx.Row) (*TableRetention, error) {
	var (
		r       TableRetention
		clauses []byte
	)
	if err := row.Scan(&r.AppID, &r.TableName, &r.Column, &r.Days, &clauses, &r.Enabled,
		&r.LastRunAt, &r.LastDeleted, &r.LastOutcome, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(clauses, &r.Clauses); err != nil {
		return nil, fmt.Errorf("dashboard: decode retention clauses: %w", err)
	}
	if r.Clauses == nil {
		r.Clauses = []PolicyClause{}
	}
	return &r, nil
}

// GetTableRetention returns the table's retention config, or (nil, nil) when
// the table has none.
func GetTableRetention(ctx context.Context, q db.Querier, appID, tableName string) (*TableRetention, error) {
	r, err := scanTableRetention(q.QueryRow(ctx,
		`SELECT `+tableRetentionColumns+` FROM zeep_system.table_retention
		 WHERE app_id = $1 AND table_name = $2`, appID, tableName))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("dashboard: get table retention: %w", err)
	}
	return r, nil
}

// UpsertTableRetention creates or fully replaces the table's retention
// config. The run summary (last_*) is kept across updates.
func UpsertTableRetention(ctx context.Context, q db.Querier, appID, tableName, column string, days int, clauses []PolicyClause, enabled bool, userID string) (*TableRetention, error) {
	if clauses == nil {
		clauses = []PolicyClause{}
	}
	clausesJSON, err := json.Marshal(clauses)
	if err != nil {
		return nil, fmt.Errorf("dashboard: encode retention clauses: %w", err)
	}
	r, err := scanTableRetention(q.QueryRow(ctx,
		`INSERT INTO zeep_system.table_retention
		   (app_id, table_name, column_name, days, clauses, enabled, created_by, updated_by)
		 VALUES ($1, $2, $3, $4, $5::jsonb, $6, NULLIF($7, '')::uuid, NULLIF($7, '')::uuid)
		 ON CONFLICT (app_id, table_name) DO UPDATE SET
		   column_name = EXCLUDED.column_name,
		   days        = EXCLUDED.days,
		   clauses     = EXCLUDED.clauses,
		   enabled     = EXCLUDED.enabled,
		   updated_by  = EXCLUDED.updated_by,
		   updated_at  = now()
		 RETURNING `+tableRetentionColumns,
		appID, tableName, column, days, string(clausesJSON), enabled, userID))
	if err != nil {
		return nil, fmt.Errorf("dashboard: upsert table retention: %w", err)
	}
	return r, nil
}

// DeleteTableRetention removes the table's retention config. Returns
// ErrNotFound when there was none. The run log is kept (it ages out).
func DeleteTableRetention(ctx context.Context, q db.Querier, appID, tableName string) error {
	tag, err := q.Exec(ctx,
		`DELETE FROM zeep_system.table_retention WHERE app_id = $1 AND table_name = $2`,
		appID, tableName)
	if err != nil {
		return fmt.Errorf("dashboard: delete table retention: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// deleteTableRetentionForTable drops the config and run log of a table that
// is being deleted, so no orphan config outlives it (RETAIN-17).
func deleteTableRetentionForTable(ctx context.Context, q db.Querier, appID, tableName string) error {
	if _, err := q.Exec(ctx,
		`DELETE FROM zeep_system.table_retention WHERE app_id = $1 AND table_name = $2`,
		appID, tableName); err != nil {
		return fmt.Errorf("dashboard: delete table retention for %s: %w", tableName, err)
	}
	if _, err := q.Exec(ctx,
		`DELETE FROM zeep_system.table_retention_runs WHERE app_id = $1 AND table_name = $2`,
		appID, tableName); err != nil {
		return fmt.Errorf("dashboard: delete table retention runs for %s: %w", tableName, err)
	}
	return nil
}

// ListRetentionRuns returns the table's run log, newest first.
func ListRetentionRuns(ctx context.Context, q db.Querier, appID, tableName string, limit, offset int) ([]RetentionRun, error) {
	rows, err := q.Query(ctx,
		`SELECT id, table_name, started_at, finished_at, rows_deleted, status, COALESCE(error_code, '')
		 FROM zeep_system.table_retention_runs
		 WHERE app_id = $1 AND table_name = $2
		 ORDER BY started_at DESC
		 LIMIT $3 OFFSET $4`,
		appID, tableName, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("dashboard: list retention runs: %w", err)
	}
	defer rows.Close()
	out := make([]RetentionRun, 0)
	for rows.Next() {
		var r RetentionRun
		if err := rows.Scan(&r.ID, &r.TableName, &r.StartedAt, &r.FinishedAt, &r.RowsDeleted, &r.Status, &r.ErrorCode); err != nil {
			return nil, fmt.Errorf("dashboard: scan retention run: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// recordRetentionRun updates the config's last-run summary and, when the run
// deleted something or did not end ok, appends a run-log row. A 0-row ok run
// only updates the summary (spec: no log row per table every tick).
func recordRetentionRun(ctx context.Context, q db.Querier, appID, tableName string, started, finished time.Time, deleted int64, status, errorCode string) error {
	if _, err := q.Exec(ctx,
		`UPDATE zeep_system.table_retention
		 SET last_run_at = $3, last_deleted = $4, last_outcome = $5
		 WHERE app_id = $1 AND table_name = $2`,
		appID, tableName, finished, deleted, status); err != nil {
		return fmt.Errorf("dashboard: update retention summary: %w", err)
	}
	if deleted == 0 && status == RetentionStatusOK {
		return nil
	}
	if _, err := q.Exec(ctx,
		`INSERT INTO zeep_system.table_retention_runs
		   (app_id, table_name, started_at, finished_at, rows_deleted, status, error_code)
		 VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''))`,
		appID, tableName, started, finished, deleted, status, errorCode); err != nil {
		return fmt.Errorf("dashboard: insert retention run: %w", err)
	}
	return nil
}

// PurgeExpiredRetentionRuns deletes run-log rows older than days.
func PurgeExpiredRetentionRuns(ctx context.Context, q db.Querier, days int) (int64, error) {
	tag, err := q.Exec(ctx,
		`DELETE FROM zeep_system.table_retention_runs WHERE started_at < now() - make_interval(days => $1)`,
		days)
	if err != nil {
		return 0, fmt.Errorf("dashboard: purge retention runs: %w", err)
	}
	return tag.RowsAffected(), nil
}
