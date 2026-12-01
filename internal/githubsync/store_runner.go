package githubsync

// store_runner.go — the queries the runner (runner.go) adds on top of the
// store: the operator setting, parking and resuming repositories when it
// changes, waking the ones that fell behind, and the turn tips of a session.

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Values of builder_settings.github_sync (the dashboard package keeps its own
// copies for the settings API).
const (
	SettingAuto = "auto"
	SettingOff  = "off"
)

// SyncSetting returns builder_settings.github_sync. No settings row means the
// column default, "off": nothing is mirrored until a superadmin turns it on.
func (s *PGStore) SyncSetting(ctx context.Context) (string, error) {
	var mode string
	err := s.pool.QueryRow(ctx, `SELECT github_sync FROM zeep_system.builder_settings WHERE id = 1`).Scan(&mode)
	if errors.Is(err, pgx.ErrNoRows) {
		return SettingOff, nil
	}
	if err != nil {
		return "", fmt.Errorf("githubsync: read github_sync setting: %w", err)
	}
	return mode, nil
}

// ParkOff moves every repository that is receiving turns (pending or synced) to
// state off and returns how many moved. Failed and diverged rows keep their
// state: they stay what the user has to act on, and they receive nothing
// either way. Nothing is deleted, on GitHub or here (GHS-17).
func (s *PGStore) ParkOff(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE zeep_system.builder_repos
		SET state = 'off', reason = '', updated_at = now()
		WHERE state IN ('pending', 'synced')`)
	if err != nil {
		return 0, fmt.Errorf("githubsync: park repositories: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ResumeFromOff moves every off repository back into the flow and returns how
// many moved: pending when it is behind its session (or was never mirrored),
// synced otherwise, due now with the attempts reset, so it catches up from the
// last synced turn (GHS-17).
func (s *PGStore) ResumeFromOff(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE zeep_system.builder_repos r
		SET state = CASE
		        WHEN r.synced_sha = '' OR (s.head_sha <> '' AND s.head_sha <> r.synced_sha) THEN 'pending'
		        ELSE 'synced' END,
		    reason = '', attempts = 0, next_attempt_at = now(), updated_at = now()
		FROM zeep_system.builder_sessions s
		WHERE s.id = r.session_id AND r.state = 'off'`)
	if err != nil {
		return 0, fmt.Errorf("githubsync: resume repositories: %w", err)
	}
	return tag.RowsAffected(), nil
}

// MarkBehindPending moves synced repositories whose session head moved past
// synced_sha back to pending, so the due scan (which only looks at pending
// rows) picks them up. Archived sessions are left alone. It returns how many
// moved. Idempotent, so every replica may run it.
func (s *PGStore) MarkBehindPending(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE zeep_system.builder_repos r
		SET state = 'pending', updated_at = now()
		FROM zeep_system.builder_sessions s
		WHERE s.id = r.session_id AND r.state = 'synced'
		  AND s.status <> 'archived'
		  AND s.head_sha <> '' AND s.head_sha <> r.synced_sha`)
	if err != nil {
		return 0, fmt.Errorf("githubsync: wake behind repositories: %w", err)
	}
	return tag.RowsAffected(), nil
}

// PGTurnSource is the TurnSource over the builder tables: turn 0 is the last
// part of the turn_seq 0 snapshot (the template tree, no builder_turns row),
// followed by every turn that produced a commit, in seq order. A revert is a
// turn with kind 'revert'.
type PGTurnSource struct{ store *PGStore }

// NewPGTurnSource returns the turn source of store's pool.
func NewPGTurnSource(store *PGStore) *PGTurnSource { return &PGTurnSource{store: store} }

var _ TurnSource = (*PGTurnSource)(nil)

// TurnTips implements TurnSource.
func (p *PGTurnSource) TurnTips(ctx context.Context, sessionID string) ([]Tip, error) {
	var tips []Tip

	var sha string
	err := p.store.pool.QueryRow(ctx, `
		SELECT commit_sha FROM zeep_system.builder_snapshots
		WHERE session_id = $1 AND turn_seq = 0
		ORDER BY part DESC LIMIT 1`, sessionID).Scan(&sha)
	switch {
	case err == nil && sha != "":
		tips = append(tips, Tip{Seq: 0, SHA: sha})
	case err == nil, errors.Is(err, pgx.ErrNoRows):
	default:
		return nil, fmt.Errorf("githubsync: read initial snapshot: %w", err)
	}

	rows, err := p.store.pool.Query(ctx, `
		SELECT seq, commit_sha, kind FROM zeep_system.builder_turns
		WHERE session_id = $1 AND commit_sha <> ''
		ORDER BY seq`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("githubsync: read turn tips: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var t Tip
		if err := rows.Scan(&t.Seq, &t.SHA, &t.Kind); err != nil {
			return nil, fmt.Errorf("githubsync: read turn tips: %w", err)
		}
		tips = append(tips, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("githubsync: read turn tips: %w", err)
	}
	return tips, nil
}

// BehindRepos returns the session ids of the repositories that are pending and
// behind their session (the ones the gauge counts), up to limit, and the total
// number of such repositories. An archived session is frozen and never counts.
func (s *PGStore) BehindRepos(ctx context.Context, limit int) (ids []string, total int, err error) {
	if limit <= 0 {
		return nil, 0, fmt.Errorf("%w: limit must be positive", ErrInvalidArgument)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT r.session_id::text, count(*) OVER ()
		FROM zeep_system.builder_repos r
		JOIN zeep_system.builder_sessions s ON s.id = r.session_id
		WHERE r.state = 'pending'
		  AND s.status <> 'archived'
		  AND s.head_sha <> '' AND s.head_sha <> r.synced_sha
		ORDER BY r.session_id
		LIMIT $1`, limit)
	if err != nil {
		return nil, 0, fmt.Errorf("githubsync: count behind repos: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id, &total); err != nil {
			return nil, 0, fmt.Errorf("githubsync: scan behind repo: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, total, rows.Err()
}
