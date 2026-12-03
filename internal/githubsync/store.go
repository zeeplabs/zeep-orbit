package githubsync

// store.go — Postgres state of the GitHub sync (ai-github-sync design section 4):
// one builder_repos row per session that has a repository, and one
// builder_repo_commits row per mirrored turn. A session without a builder_repos
// row (legacy project, GHS-20) never shows up in any query here that scans.
//
// Nothing is held in process memory (AGENTS.md section 4): which sessions are
// behind, when to retry and the global rate-limit backoff all live in Postgres,
// so any replica can pick the work up after a restart.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/zeeplabs/zeep-orbit/internal/db"
)

// Sync states (builder_repos.state, enforced by a CHECK in the DDL).
const (
	StatePending  = "pending"
	StateSynced   = "synced"
	StateFailed   = "failed"
	StateDiverged = "diverged"
	StateOff      = "off"
)

// Reason codes (builder_repos.reason). Fixed codes, never a raw upstream error
// (GHS-14): the UI localizes them and the text of a GitHub failure goes to the
// server log only. The engine may add codes; the store only requires the shape
// (see validReason) so a raw error text cannot be stored by mistake.
const (
	ReasonGitHubUnavailable = "github_unavailable"
	ReasonRateLimited       = "rate_limited"
	ReasonPermission        = "permission"
	ReasonRepoNotFound      = "repo_not_found"
	ReasonTreeTooLarge      = "tree_too_large"
	ReasonRemoteMoved       = "remote_moved"
)

// repoLockPrefix is the advisory lock key prefix, shared with publish so sync,
// backfill and publish of one project exclude each other (GHS-15).
const repoLockPrefix = "builder-repo:"

var (
	// ErrNotFound: no builder_repos row for the session.
	ErrNotFound = errors.New("githubsync: repository row not found")
	// ErrLocked: another caller holds the session's lock.
	ErrLocked = errors.New("githubsync: session is locked")
	// ErrInvalidArgument: a state or reason that is not allowed.
	ErrInvalidArgument = errors.New("githubsync: invalid argument")
	// ErrStateChanged: the row is no longer pending or synced (another replica
	// parked it off, or the user acted on it) while a pass was running, so the
	// pass's outcome is not written over it.
	ErrStateChanged = errors.New("githubsync: repository state changed during the pass")
)

var reasonRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func validReason(r string) bool { return r == "" || reasonRe.MatchString(r) }

func validState(s string) bool {
	switch s {
	case StatePending, StateSynced, StateFailed, StateDiverged, StateOff:
		return true
	}
	return false
}

// Repo is a builder_repos row.
type Repo struct {
	SessionID     string
	Owner         string
	Name          string
	HTMLURL       string
	State         string
	Reason        string
	SyncedSHA     string
	RemoteSHA     string
	SyncedAt      *time.Time
	Attempts      int
	NextAttemptAt time.Time
}

// DueRepo is a repository the engine should mirror now: its session head is
// ahead of synced_sha.
type DueRepo struct {
	Repo
	HeadSHA string
}

// CommitRecord is a builder_repo_commits row: a mirrored turn.
type CommitRecord struct {
	TurnSeq   int
	LocalSHA  string
	RemoteSHA string
	PushedAt  time.Time
}

// PGStore reads and writes the sync state in zeep_system.
type PGStore struct {
	pool *db.Pool
}

// NewPGStore returns a store over pool.
func NewPGStore(pool *db.Pool) *PGStore { return &PGStore{pool: pool} }

const repoColumns = `r.session_id::text, r.owner, r.name, r.html_url, r.state, r.reason,
	r.synced_sha, r.remote_sha, r.synced_at, r.attempts, r.next_attempt_at`

func scanRepo(row pgx.Row, extra ...any) (Repo, error) {
	var r Repo
	dest := append([]any{&r.SessionID, &r.Owner, &r.Name, &r.HTMLURL, &r.State, &r.Reason,
		&r.SyncedSHA, &r.RemoteSHA, &r.SyncedAt, &r.Attempts, &r.NextAttemptAt}, extra...)
	err := row.Scan(dest...)
	return r, err
}

// CreateRepo records the repository of a session, state pending and due now.
// It reports whether a row was created: false means the session already has
// one (the existing row is left untouched, so a retry cannot rewrite where the
// repository lives). An unknown session is an error (foreign key).
func (s *PGStore) CreateRepo(ctx context.Context, sessionID, owner, name, htmlURL string) (bool, error) {
	return s.CreateRepoWithState(ctx, sessionID, owner, name, htmlURL, StatePending, "")
}

// CreateRepoWithState inserts the row directly in the given state and reason,
// in one statement, so a row that must not be picked up (a failed creation with
// no repository on GitHub) is never visible as pending. state and reason are
// validated like SetState: an allowed state and a fixed-code reason (or empty).
// Same conflict semantics as CreateRepo: false means a row already existed and
// was left untouched.
func (s *PGStore) CreateRepoWithState(ctx context.Context, sessionID, owner, name, htmlURL, state, reason string) (bool, error) {
	if owner == "" || name == "" {
		return false, fmt.Errorf("%w: owner and name are required", ErrInvalidArgument)
	}
	if !validState(state) || !validReason(reason) {
		return false, fmt.Errorf("%w: state or reason", ErrInvalidArgument)
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO zeep_system.builder_repos (session_id, owner, name, html_url, state, reason)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (session_id) DO NOTHING`, sessionID, owner, name, htmlURL, state, reason)
	if err != nil {
		return false, fmt.Errorf("githubsync: create repo row: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteUncreated removes the row of a session whose repository was never
// created on GitHub (state failed, empty html_url), so the create route can
// record a fresh attempt. It reports whether a row was removed. A row that
// points at a real repository is never touched.
func (s *PGStore) DeleteUncreated(ctx context.Context, sessionID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM zeep_system.builder_repos
		WHERE session_id = $1 AND state = $2 AND html_url = ''`, sessionID, StateFailed)
	if err != nil {
		return false, fmt.Errorf("githubsync: delete uncreated repo row: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteDivergedFirstPush removes the row of a session whose very first push was
// found diverged: the repository exists on GitHub but Orbit never recorded a
// remote head for it (remote_sha empty), nothing was mirrored and no turn commit
// is recorded, so there is nothing to compare orbit/work with and RetryDiverged
// can never accept it. It lets the create route record a new repository. Only the
// row goes: the repository on GitHub, with whatever was pushed there, is left
// exactly as it is. It reports whether a row was removed; a diverged row that has
// a recorded head (it can still be reconciled) is never touched.
func (s *PGStore) DeleteDivergedFirstPush(ctx context.Context, sessionID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM zeep_system.builder_repos r
		WHERE r.session_id = $1 AND r.state = $2 AND r.remote_sha = '' AND r.synced_sha = ''
		  AND NOT EXISTS (SELECT 1 FROM zeep_system.builder_repo_commits c WHERE c.session_id = r.session_id)`,
		sessionID, StateDiverged)
	if err != nil {
		return false, fmt.Errorf("githubsync: delete diverged first-push repo row: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteGoneRepo removes the row of a session whose repository no longer exists on
// GitHub (state failed, reason repo_not_found), together with its recorded turn
// commits: they point at commits of a repository that is gone, and a new repository
// must be filled from the project's own history. It lets the create route record a
// new repository. Only Orbit's rows go; nothing is written to GitHub. It reports
// whether a row was removed; any other row is never touched. The caller has checked
// that GitHub really answers "not found" and holds the session lock.
func (s *PGStore) DeleteGoneRepo(ctx context.Context, sessionID string) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("githubsync: delete gone repo row: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `
		DELETE FROM zeep_system.builder_repos
		WHERE session_id = $1 AND state = $2 AND reason = $3`, sessionID, StateFailed, ReasonRepoNotFound)
	if err != nil {
		return false, fmt.Errorf("githubsync: delete gone repo row: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM zeep_system.builder_repo_commits WHERE session_id = $1`, sessionID); err != nil {
		return false, fmt.Errorf("githubsync: delete gone repo commits: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("githubsync: delete gone repo row: %w", err)
	}
	return true, nil
}

// SessionArchived reports whether the builder session is archived
// (builder_sessions.status = 'archived'). ErrNotFound when the session does
// not exist.
func (s *PGStore) SessionArchived(ctx context.Context, sessionID string) (bool, error) {
	var status string
	err := s.pool.QueryRow(ctx,
		`SELECT status FROM zeep_system.builder_sessions WHERE id = $1`, sessionID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("githubsync: read session status: %w", err)
	}
	return status == "archived", nil
}

// GetRepo loads the row of a session. ErrNotFound when it has none.
func (s *PGStore) GetRepo(ctx context.Context, sessionID string) (Repo, error) {
	r, err := scanRepo(s.pool.QueryRow(ctx,
		`SELECT `+repoColumns+` FROM zeep_system.builder_repos r WHERE r.session_id = $1`, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Repo{}, ErrNotFound
	}
	if err != nil {
		return Repo{}, fmt.Errorf("githubsync: get repo row: %w", err)
	}
	return r, nil
}

// Due lists up to limit repositories that need a mirror pass, oldest due
// first: state pending, session not archived, head_sha set and different from synced_sha, no active
// turn (the worker is still writing the tree), next_attempt_at reached, and no
// global rate-limit backoff in force. A session without a builder_repos row is
// not visible here.
func (s *PGStore) Due(ctx context.Context, limit int) ([]DueRepo, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("%w: limit must be positive", ErrInvalidArgument)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+repoColumns+`, s.head_sha
		FROM zeep_system.builder_repos r
		JOIN zeep_system.builder_sessions s ON s.id = r.session_id
		WHERE r.state = 'pending'
		  AND s.status <> 'archived'
		  AND s.head_sha <> ''
		  AND s.head_sha <> r.synced_sha
		  AND r.next_attempt_at <= now()
		  AND NOT EXISTS (
		        SELECT 1 FROM zeep_system.builder_turns t
		        WHERE t.session_id = r.session_id
		          AND t.status IN ('pending','queued','running','awaiting_confirmation'))
		  AND NOT EXISTS (
		        SELECT 1 FROM zeep_system.builder_settings bs
		        WHERE bs.id = 1 AND bs.github_sync_backoff_until > now())
		ORDER BY r.next_attempt_at, r.session_id
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("githubsync: scan due repos: %w", err)
	}
	defer rows.Close()
	var out []DueRepo
	for rows.Next() {
		var d DueRepo
		d.Repo, err = scanRepo(rows, &d.HeadSHA)
		if err != nil {
			return nil, fmt.Errorf("githubsync: scan due repos: %w", err)
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("githubsync: scan due repos: %w", err)
	}
	return out, nil
}

// RecordCommit stores a pushed turn and advances synced_sha and remote_sha to
// it in ONE transaction: either the commit row and both pointers move, or none
// does (GHS-04). Recording the same local sha twice is a no-op for the commit
// row and still moves the pointers, so a retry after a crash between GitHub and
// Postgres converges. ErrNotFound (and nothing written) when the session has
// no builder_repos row.
func (s *PGStore) RecordCommit(ctx context.Context, sessionID string, turnSeq int, localSHA, remoteSHA string) error {
	if localSHA == "" || remoteSHA == "" {
		return fmt.Errorf("%w: local and remote sha are required", ErrInvalidArgument)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("githubsync: record commit: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if _, err := tx.Exec(ctx, `
		INSERT INTO zeep_system.builder_repo_commits (session_id, turn_seq, local_sha, remote_sha)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (session_id, local_sha) DO NOTHING`, sessionID, turnSeq, localSHA, remoteSHA); err != nil {
		return fmt.Errorf("githubsync: record commit: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		UPDATE zeep_system.builder_repos
		SET synced_sha = $2, remote_sha = $3, synced_at = now(), updated_at = now()
		WHERE session_id = $1`, sessionID, localSHA, remoteSHA)
	if err != nil {
		return fmt.Errorf("githubsync: record commit: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("githubsync: record commit: %w", err)
	}
	return nil
}

// AdvanceSynced moves synced_sha alone, for a turn whose change set is empty:
// nothing was pushed, so there is no commit row and remote_sha stays.
func (s *PGStore) AdvanceSynced(ctx context.Context, sessionID, localSHA string) error {
	if localSHA == "" {
		return fmt.Errorf("%w: local sha is required", ErrInvalidArgument)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE zeep_system.builder_repos
		SET synced_sha = $2, synced_at = now(), updated_at = now()
		WHERE session_id = $1`, sessionID, localSHA)
	if err != nil {
		return fmt.Errorf("githubsync: advance synced sha: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListCommits returns the mirrored turns of a session, oldest first.
func (s *PGStore) ListCommits(ctx context.Context, sessionID string) ([]CommitRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT turn_seq, local_sha, remote_sha, pushed_at
		FROM zeep_system.builder_repo_commits
		WHERE session_id = $1
		ORDER BY turn_seq, pushed_at`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("githubsync: list commits: %w", err)
	}
	defer rows.Close()
	var out []CommitRecord
	for rows.Next() {
		var c CommitRecord
		if err := rows.Scan(&c.TurnSeq, &c.LocalSHA, &c.RemoteSHA, &c.PushedAt); err != nil {
			return nil, fmt.Errorf("githubsync: list commits: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetState sets state and reason. reason is a fixed code (or empty); a value
// that is not code-shaped is rejected so raw upstream text cannot be stored.
// Going to StateSynced clears nothing else: attempts are reset separately.
func (s *PGStore) SetState(ctx context.Context, sessionID, state, reason string) error {
	if !validState(state) || !validReason(reason) {
		return fmt.Errorf("%w: state or reason", ErrInvalidArgument)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE zeep_system.builder_repos
		SET state = $2, reason = $3, updated_at = now()
		WHERE session_id = $1`, sessionID, state, reason)
	if err != nil {
		return fmt.Errorf("githubsync: set state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetStateIfActive is SetState for the outcome of a sync pass: it writes only
// while the row is still pending or synced. A pass that started before another
// replica parked the repository off (or before the user acted on it) must not
// write its outcome over that: ErrStateChanged then, ErrNotFound when the row
// is gone.
func (s *PGStore) SetStateIfActive(ctx context.Context, sessionID, state, reason string) error {
	if !validState(state) || !validReason(reason) {
		return fmt.Errorf("%w: state or reason", ErrInvalidArgument)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE zeep_system.builder_repos
		SET state = $2, reason = $3, updated_at = now()
		WHERE session_id = $1 AND state IN ('pending', 'synced')`, sessionID, state, reason)
	if err != nil {
		return fmt.Errorf("githubsync: set state: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return s.missingOrChanged(ctx, sessionID)
	}
	return nil
}

// missingOrChanged tells apart a vanished row (ErrNotFound) from a row whose
// state left pending/synced (ErrStateChanged) after a guarded update touched
// nothing.
func (s *PGStore) missingOrChanged(ctx context.Context, sessionID string) error {
	var one int
	err := s.pool.QueryRow(ctx, `SELECT 1 FROM zeep_system.builder_repos WHERE session_id = $1`, sessionID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("githubsync: read repository: %w", err)
	}
	return ErrStateChanged
}

// BumpAttempt records a transient failure: state pending, the reason code,
// attempts + 1 and the next attempt time. It returns the new attempts count so
// the caller can give up after its bound. Like SetStateIfActive it leaves a row
// that is no longer pending or synced alone (ErrStateChanged).
func (s *PGStore) BumpAttempt(ctx context.Context, sessionID, reason string, nextAttemptAt time.Time) (int, error) {
	if !validReason(reason) {
		return 0, fmt.Errorf("%w: reason", ErrInvalidArgument)
	}
	var attempts int
	err := s.pool.QueryRow(ctx, `
		UPDATE zeep_system.builder_repos
		SET state = 'pending', reason = $2, attempts = attempts + 1,
		    next_attempt_at = $3, updated_at = now()
		WHERE session_id = $1 AND state IN ('pending', 'synced')
		RETURNING attempts`, sessionID, reason, nextAttemptAt).Scan(&attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, s.missingOrChanged(ctx, sessionID)
	}
	if err != nil {
		return 0, fmt.Errorf("githubsync: bump attempt: %w", err)
	}
	return attempts, nil
}

// Defer postpones the next attempt without counting a failure (rate limited
// through the global backoff, or a session deferred by the engine).
func (s *PGStore) Defer(ctx context.Context, sessionID, reason string, nextAttemptAt time.Time) error {
	if !validReason(reason) {
		return fmt.Errorf("%w: reason", ErrInvalidArgument)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE zeep_system.builder_repos
		SET state = 'pending', reason = $2, next_attempt_at = $3, updated_at = now()
		WHERE session_id = $1 AND state IN ('pending', 'synced')`, sessionID, reason, nextAttemptAt)
	if err != nil {
		return fmt.Errorf("githubsync: defer: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return s.missingOrChanged(ctx, sessionID)
	}
	return nil
}

// ResetAttempts zeroes the attempts counter and makes the repository due now
// (manual retry, or a success after failures). It does not touch state or
// reason: the caller sets those with SetState.
func (s *PGStore) ResetAttempts(ctx context.Context, sessionID string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE zeep_system.builder_repos
		SET attempts = 0, next_attempt_at = now(), updated_at = now()
		WHERE session_id = $1`, sessionID)
	if err != nil {
		return fmt.Errorf("githubsync: reset attempts: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetGlobalBackoff stores the installation-wide rate-limit backoff in
// builder_settings (shared by every replica). It never shortens one already in
// force.
func (s *PGStore) SetGlobalBackoff(ctx context.Context, until time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO zeep_system.builder_settings (id, github_sync_backoff_until)
		VALUES (1, $1)
		ON CONFLICT (id) DO UPDATE
		SET github_sync_backoff_until = GREATEST(builder_settings.github_sync_backoff_until, EXCLUDED.github_sync_backoff_until)`, until)
	if err != nil {
		return fmt.Errorf("githubsync: set global backoff: %w", err)
	}
	return nil
}

// GlobalBackoffUntil returns the end of the global backoff, or the zero time
// when none is set.
func (s *PGStore) GlobalBackoffUntil(ctx context.Context) (time.Time, error) {
	var until *time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT github_sync_backoff_until FROM zeep_system.builder_settings WHERE id = 1`).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && until == nil) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("githubsync: read global backoff: %w", err)
	}
	return *until, nil
}

// RepoLock is the per-session advisory lock. It is transaction-scoped, so it is
// released when the transaction ends, including when the process dies. It holds
// one pool connection for its lifetime.
type RepoLock struct {
	tx pgx.Tx
}

// TryLock takes the lock of the session without waiting. ErrLocked when
// another caller (another replica, or publish) holds it. Key and mechanism are
// the ones publish uses (builder-publish became builder-repo): hashtextextended
// of "builder-repo:<session>".
func (s *PGStore) TryLock(ctx context.Context, sessionID string) (*RepoLock, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("githubsync: lock: %w", err)
	}
	var got bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`,
		repoLockPrefix+sessionID).Scan(&got); err != nil {
		_ = tx.Rollback(ctx)
		return nil, fmt.Errorf("githubsync: lock: %w", err)
	}
	if !got {
		_ = tx.Rollback(ctx)
		return nil, ErrLocked
	}
	return &RepoLock{tx: tx}, nil
}

// Release frees the lock. It is safe to call more than once and with a
// cancelled context.
func (l *RepoLock) Release() {
	if l == nil || l.tx == nil {
		return
	}
	_ = l.tx.Rollback(context.Background())
	l.tx = nil
}
