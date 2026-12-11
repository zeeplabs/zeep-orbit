package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
)

// retentionAdvisoryLockKey is a distinct hashtext() key from the provision
// ("zeep-orbit-provision") and purge ("zeep-orbit-purge") locks.
const retentionAdvisoryLockKey = "zeep-orbit-retention"

// Runner defaults (table-row-retention spec, confirmed defaults).
const (
	retentionInterval     = 15 * time.Minute
	retentionFirstDelay   = time.Minute
	retentionBatchSize    = 500
	retentionTableBudget  = 30 * time.Second
	retentionBatchTimeout = 10 * time.Second
	retentionRunLogDays   = 90
)

// RetentionSummary reports what one RunOnce pass did.
type RetentionSummary struct {
	// Skipped is true when another replica held the retention lock, so this
	// pass did nothing.
	Skipped     bool
	Tables      int
	RowsDeleted int64
}

// RetentionRunner periodically deletes expired rows from every table with an
// enabled retention config. One replica at a time does the work (session
// advisory lock, same pattern as PurgeExpiredSoftDeletes); inside a pass each
// table is drained in short transactions of at most batchSize rows, selected
// with FOR UPDATE SKIP LOCKED so rows an end-user transaction holds are
// skipped rather than waited on, and picked up by a later pass.
//
// All statements of a pass run on the one connection holding the lock, so
// the runner never needs a second pooled connection (DB_MAX_CONNS=1 safe).
type RetentionRunner struct {
	pool *db.Pool
	log  *slog.Logger

	interval     time.Duration
	firstDelay   time.Duration
	batchSize    int
	tableBudget  time.Duration
	batchTimeout time.Duration
	runLogDays   int

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewRetentionRunner returns a runner with the spec's defaults.
func NewRetentionRunner(pool *db.Pool, log *slog.Logger) *RetentionRunner {
	if log == nil {
		log = slog.Default()
	}
	return &RetentionRunner{
		pool:         pool,
		log:          log,
		interval:     retentionInterval,
		firstDelay:   retentionFirstDelay,
		batchSize:    retentionBatchSize,
		tableBudget:  retentionTableBudget,
		batchTimeout: retentionBatchTimeout,
		runLogDays:   retentionRunLogDays,
	}
}

// Start runs passes in a goroutine — the first after firstDelay (so replicas
// restarted together don't all hit the database at boot), then every
// interval — until ctx is cancelled or Stop is called. A second call is a
// no-op.
func (r *RetentionRunner) Start(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done != nil {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	r.done = make(chan struct{})
	done := r.done
	go func() {
		defer close(done)
		timer := time.NewTimer(r.firstDelay)
		defer timer.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-timer.C:
			}
			sum, err := r.RunOnce(runCtx)
			if err != nil && runCtx.Err() == nil {
				r.log.Error("retention run failed", "err", err)
			} else if !sum.Skipped && sum.RowsDeleted > 0 {
				r.log.Info("retention run", "tables", sum.Tables, "rows_deleted", sum.RowsDeleted)
			}
			timer.Reset(r.interval)
		}
	}()
}

// Stop cancels the loop and waits for the in-flight pass (its batches are
// short transactions) or ctx, whichever ends first. Safe on a never-started
// runner.
func (r *RetentionRunner) Stop(ctx context.Context) error {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.mu.Unlock()
	if done == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type retentionTarget struct {
	appID, appName, tableName, column string
	days                              int
	clauses                           []byte
	columns                           []byte // NULL when the table no longer exists
}

// RunOnce runs one pass over every enabled retention config. It returns an
// error only for failures that stop the whole pass (connection, lock, config
// load); a failure on one table is recorded in that table's run log and the
// pass moves on.
func (r *RetentionRunner) RunOnce(ctx context.Context) (RetentionSummary, error) {
	var sum RetentionSummary

	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return sum, fmt.Errorf("retention: acquire connection: %w", err)
	}
	defer conn.Release()

	var gotLock bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, retentionAdvisoryLockKey).Scan(&gotLock); err != nil {
		return sum, fmt.Errorf("retention: acquire advisory lock: %w", err)
	}
	if !gotLock {
		sum.Skipped = true
		return sum, nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtext($1))`, retentionAdvisoryLockKey); err != nil {
			// Unknown connection state: close it rather than return a
			// possibly still-locked connection to the pool.
			_ = conn.Conn().Close(unlockCtx)
		}
	}()

	targets, err := loadRetentionTargets(ctx, conn)
	if err != nil {
		return sum, err
	}
	for _, t := range targets {
		if ctx.Err() != nil {
			break
		}
		sum.Tables++
		sum.RowsDeleted += r.runTable(ctx, conn, t)
	}

	if ctx.Err() == nil {
		if _, err := PurgeExpiredRetentionRuns(ctx, conn, r.runLogDays); err != nil {
			r.log.Error("retention run-log purge failed", "err", err)
		}
	}
	return sum, nil
}

func loadRetentionTargets(ctx context.Context, conn *pgxpool.Conn) ([]retentionTarget, error) {
	rows, err := conn.Query(ctx,
		`SELECT r.app_id, a.name, r.table_name, r.column_name, r.days, r.clauses, t.columns
		 FROM zeep_system.table_retention r
		 JOIN zeep_system.apps a ON a.id = r.app_id
		 LEFT JOIN zeep_system.app_tables t ON t.app_id = r.app_id AND t.name = r.table_name
		 WHERE r.enabled
		 ORDER BY a.name, r.table_name`)
	if err != nil {
		return nil, fmt.Errorf("retention: load configs: %w", err)
	}
	defer rows.Close()
	var out []retentionTarget
	for rows.Next() {
		var t retentionTarget
		if err := rows.Scan(&t.appID, &t.appName, &t.tableName, &t.column, &t.days, &t.clauses, &t.columns); err != nil {
			return nil, fmt.Errorf("retention: scan config: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("retention: load configs: %w", err)
	}
	return out, nil
}

// runTable drains one table and records the outcome. Returns rows deleted.
func (r *RetentionRunner) runTable(ctx context.Context, conn *pgxpool.Conn, t retentionTarget) int64 {
	started := time.Now()
	var (
		deleted   int64
		status    = RetentionStatusOK
		errorCode string
	)

	where, err := retentionWhereFor(t)
	if err != nil {
		status, errorCode = RetentionStatusError, RetentionErrInvalidConfig
	} else {
		ident := pgx.Identifier{schemaNameForDB(t.appName), t.tableName}.Sanitize()
		deadline := started.Add(r.tableBudget)
		for {
			n, err := r.deleteBatch(ctx, conn, ident, where)
			deleted += n
			if err != nil {
				if ctx.Err() != nil {
					status = RetentionStatusPartial
				} else {
					status, errorCode = RetentionStatusError, classifyRetentionError(err)
					r.logRetentionError(t, errorCode, err)
				}
				break
			}
			if n < int64(r.batchSize) {
				break
			}
			if !time.Now().Before(deadline) || ctx.Err() != nil {
				status = RetentionStatusPartial
				break
			}
		}
	}

	// Record even when ctx was cancelled mid-table, so the summary and run
	// log never under-report deletes that did commit.
	recCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := recordRetentionRun(recCtx, conn, t.appID, t.tableName, started, time.Now(), deleted, status, errorCode); err != nil {
		r.log.Error("retention: record run failed", "app", t.appName, "table", t.tableName, "err", err)
	}
	return deleted
}

// retentionWhereFor rebuilds the delete predicate from the table's current
// columns, so a dropped/retyped reference or condition column fails closed.
func retentionWhereFor(t retentionTarget) (string, error) {
	if t.columns == nil {
		return "", errors.New("retention: table no longer exists")
	}
	var cols []config.ColumnConfig
	if err := json.Unmarshal(t.columns, &cols); err != nil {
		return "", fmt.Errorf("retention: decode columns: %w", err)
	}
	var clauses []PolicyClause
	if err := json.Unmarshal(t.clauses, &clauses); err != nil {
		return "", fmt.Errorf("retention: decode clauses: %w", err)
	}
	return provisioner.BuildRetentionWhere(t.column, t.days, toProvisionerClauses(clauses), cols)
}

// deleteBatch deletes at most batchSize matching rows in one short
// transaction. ctid is stable inside the transaction because the selected
// rows are locked FOR UPDATE.
func (r *RetentionRunner) deleteBatch(ctx context.Context, conn *pgxpool.Conn, ident, where string) (int64, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	// Both values are trusted ints, not user input.
	if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL statement_timeout = %d`, r.batchTimeout.Milliseconds())); err != nil {
		return 0, err
	}
	tag, err := tx.Exec(ctx, fmt.Sprintf(
		`DELETE FROM %s WHERE ctid = ANY (ARRAY(SELECT ctid FROM %s WHERE %s LIMIT %d FOR UPDATE SKIP LOCKED))`,
		ident, ident, where, r.batchSize))
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func classifyRetentionError(err error) string {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return RetentionErrInternal
	}
	switch pgErr.Code {
	case "23503": // foreign_key_violation (RESTRICT / NO ACTION)
		return RetentionErrFKViolation
	case "57014", "55P03": // query_canceled (statement_timeout), lock_not_available
		return RetentionErrTimeout
	case "42703", "42P01", "42804", "22P02": // undefined column/table, type mismatch, bad literal
		return RetentionErrInvalidConfig
	default:
		return RetentionErrInternal
	}
}

// logRetentionError logs the failure without row content: Postgres puts key
// values in PgError.Detail (e.g. FK violations), so only the SQLSTATE and
// constraint/column names are logged for database errors.
func (r *RetentionRunner) logRetentionError(t retentionTarget, code string, err error) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		r.log.Error("retention: table run failed", "app", t.appName, "table", t.tableName,
			"category", code, "sqlstate", pgErr.Code, "constraint", pgErr.ConstraintName, "column", pgErr.ColumnName)
		return
	}
	r.log.Error("retention: table run failed", "app", t.appName, "table", t.tableName, "category", code, "err", err)
}
