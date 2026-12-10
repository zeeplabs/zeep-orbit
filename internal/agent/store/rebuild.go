package store

// rebuild.go — rebuild-preview turns (builder-preview-rehydrate T1).
//
// The preview is derived data (dist/ copied to .orbit/preview in the builder
// workspace); only the git history is snapshotted. When the workspace is lost
// the code can be restored but nothing rebuilds the preview. A rebuild turn
// makes no model call and no commit: the worker restores the workspace if
// needed, installs and builds, and the build events reload the iframe.

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// KindRebuildPreview is the kind of a turn that rebuilds the preview.
const KindRebuildPreview = "rebuild_preview"

// ErrNothingToRebuild: the session holds no snapshot to restore the code from,
// so there is nothing a rebuild could build. Callers map it to 409.
var ErrNothingToRebuild = errors.New("no snapshot to rebuild the preview from")

// CreateRebuildTurn queues a rebuild-preview turn for the owner's session.
//
// Errors: ErrNotFound (not the owner's session), ErrSessionArchived,
// ErrNothingToRebuild (no snapshot) and ErrTurnActive (the session already has
// a non-terminal turn, a rebuild included, which makes the call idempotent).
func (s *Store) CreateRebuildTurn(ctx context.Context, ownerUserID, sessionID string) (*Turn, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("builder store: create rebuild turn: begin: %w", err)
	}
	defer tx.Rollback(ctx)

	var status string
	err = tx.QueryRow(ctx,
		`SELECT status FROM zeep_system.builder_sessions WHERE id = $1 AND owner_user_id = $2 FOR UPDATE`,
		sessionID, ownerUserID,
	).Scan(&status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("builder store: create rebuild turn: lock session: %w", err)
	}
	if status == SessionArchived {
		return nil, ErrSessionArchived
	}

	var hasSnapshot bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM zeep_system.builder_snapshots WHERE session_id = $1)`,
		sessionID,
	).Scan(&hasSnapshot); err != nil {
		return nil, fmt.Errorf("builder store: create rebuild turn: find snapshot: %w", err)
	}
	if !hasSnapshot {
		return nil, ErrNothingToRebuild
	}

	turn, err := scanTurn(tx.QueryRow(ctx,
		`INSERT INTO zeep_system.builder_turns (session_id, seq, kind)
		 VALUES ($1, (SELECT COALESCE(MAX(seq), 0) + 1 FROM zeep_system.builder_turns WHERE session_id = $1), $2)
		 RETURNING `+turnColumns,
		sessionID, KindRebuildPreview,
	))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation && pgErr.ConstraintName == oneActiveTurnIndex {
			return nil, ErrTurnActive
		}
		return nil, fmt.Errorf("builder store: create rebuild turn: insert: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("builder store: create rebuild turn: commit: %w", err)
	}
	return turn, nil
}
