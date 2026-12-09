package githubsync

// sync.go — the failure model of ai-builder-github-sync design 3.6 on top of
// Engine.MirrorSession. Sync runs one pass and turns its outcome into state:
//
//	network, 5xx, timeout, anything unclassified -> pending + github_unavailable,
//	                                               attempts++ and exponential backoff
//	secondary limit / 429                        -> global backoff + pending
//	                                               + rate_limited, attempts NOT counted
//	github.ErrPermission                         -> failed + permission
//	github.ErrRepoNotFound                       -> failed + repo_not_found
//	*TreeLimitError                              -> failed + tree_too_large
//	ErrUnknownTip, ErrNotFound, ErrUnsafeArchivePath -> failed + internal_error
//	ErrLocalRead (the builder's tree could not be read) -> like a network failure
//	                                               but with the reason internal_error
//	github.ErrRemoteMoved                        -> diverged + remote_moved (never retried)
//	8th consecutive transient failure            -> failed + github_unavailable
//
// A failure never touches the turn (its lease, budget or snapshot): the engine
// only writes builder_repos. Stored reasons are fixed codes. Errors returned
// from here carry no GitHub text; the underlying error goes to the logger only
// (GHS-14). The caller holds the session lock for the whole call, as for
// MirrorSession.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

// ReasonInternal is the fixed reason for failures that retrying cannot fix and
// that are not GitHub's: the synced sha is not a turn tip of the session, or
// the repository row vanished mid-pass.
const ReasonInternal = "internal_error"

// Backoff for transient failures (design 3.6): 15 s doubling up to 15 min.
const (
	BackoffBase = 15 * time.Second
	BackoffCap  = 15 * time.Minute

	// MaxTransientAttempts consecutive transient failures turn the state to failed.
	MaxTransientAttempts = 8

	// rateLimitFallback is used when GitHub gave no usable reset time, and
	// rateLimitMax bounds a reset time far in the future (a bad header must not
	// park every session for hours).
	rateLimitFallback = 60 * time.Second
	rateLimitMax      = time.Hour
)

var (
	// ErrRetryDiverged: manual retry refused, the remote moved. The user must
	// resolve the divergence; the engine never pushes over it.
	ErrRetryDiverged = errors.New("githubsync: repository diverged, manual retry is not allowed")
	// ErrRetryNotFailed: manual retry only applies to a failed repository.
	ErrRetryNotFailed = errors.New("githubsync: repository is not in the failed state")
	// ErrRetryNotDiverged: RetryDiverged only applies to a diverged repository.
	ErrRetryNotDiverged = errors.New("githubsync: repository is not in the diverged state")
)

// Outcome is what one Sync pass ended in.
type Outcome string

const (
	OutcomeSynced    Outcome = "synced"  // every turn mirrored, synced_sha == head
	OutcomePending   Outcome = "pending" // pass ok but turns arrived meanwhile
	OutcomeRetry     Outcome = "retry"   // transient failure, backoff scheduled
	OutcomeRateLimit Outcome = "rate_limited"
	OutcomeFailed    Outcome = "failed"
	OutcomeDiverged  Outcome = "diverged"
	OutcomeSkipped   Outcome = "skipped" // state is failed/diverged/off, or session archived: nothing done
)

// SyncResult reports a Sync pass. Reason is the fixed code now stored (empty on
// success and when skipped). NextAttemptAt is set for Retry and RateLimit.
type SyncResult struct {
	Outcome       Outcome
	Reason        string
	Mirror        MirrorResult
	NextAttemptAt time.Time
	// Attempt is the consecutive-failure counter after the pass (0 after a
	// success), for the per-attempt log line.
	Attempt int
}

// WithClock replaces the clock (tests). Call before the engine is shared.
func (e *Engine) WithClock(now func() time.Time) *Engine {
	if now != nil {
		e.now = now
	}
	return e
}

// WithBackoff replaces the transient backoff: attempt is the 1-based number of
// the consecutive failure that just happened. Call before the engine is shared.
func (e *Engine) WithBackoff(fn func(attempt int) time.Duration) *Engine {
	if fn != nil {
		e.backoff = fn
	}
	return e
}

// WithLogf replaces the logger (default log.Printf). It receives the raw error
// of each failure; nothing else in the package does.
func (e *Engine) WithLogf(fn func(format string, args ...any)) *Engine {
	if fn != nil {
		e.logf = fn
	}
	return e
}

// DefaultBackoff is 15 s * 2^(attempt-1), capped at 15 min, no jitter.
func DefaultBackoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 16 { // 15 s << 15 is far past the cap; avoids shift overflow
		return BackoffCap
	}
	d := BackoffBase << (attempt - 1)
	if d > BackoffCap {
		return BackoffCap
	}
	return d
}

// Sync mirrors the session and applies the failure model. The returned error is
// non-nil only when the pass could not be accounted for: the row is missing,
// the store failed while recording the outcome, or ctx was cancelled (state is
// left untouched then, so a shutdown is not counted as a failure). A GitHub
// failure is a normal outcome, reported in the result and in builder_repos.
func (e *Engine) Sync(ctx context.Context, sessionID string) (SyncResult, error) {
	repo, err := e.store.GetRepo(ctx, sessionID)
	if err != nil {
		return SyncResult{}, err
	}
	switch repo.State {
	case StatePending, StateSynced:
	default:
		return SyncResult{Outcome: OutcomeSkipped}, nil
	}
	// An archived session is frozen: no GitHub call, no state change.
	archived, err := e.store.SessionArchived(ctx, sessionID)
	if err != nil {
		return SyncResult{}, err
	}
	if archived {
		return SyncResult{Outcome: OutcomeSkipped}, nil
	}

	now := e.now()
	until, err := e.store.GlobalBackoffUntil(ctx)
	if err != nil {
		return SyncResult{}, fmt.Errorf("githubsync: read global backoff: %w", err)
	}
	if until.After(now) {
		if err := e.store.Defer(ctx, sessionID, ReasonRateLimited, until); err != nil {
			if errors.Is(err, ErrStateChanged) {
				return SyncResult{Outcome: OutcomeSkipped}, nil
			}
			return SyncResult{}, fmt.Errorf("githubsync: defer: %w", err)
		}
		return SyncResult{Outcome: OutcomeRateLimit, Reason: ReasonRateLimited, NextAttemptAt: until}, nil
	}

	res, err := e.MirrorSession(ctx, sessionID)
	if err == nil {
		return e.onSuccess(ctx, sessionID, repo, res)
	}
	if ctx.Err() != nil {
		return SyncResult{Mirror: res}, ctx.Err()
	}
	// The cause goes to the log (T9). Most errors of internal/github carry no
	// response body; the unexpected-status ones carry at most 200 bytes of it,
	// redacted for tokens, keys and long opaque strings (redact.go), and
	// metrics_test.go checks a token in a 500 body does not reach the log.
	e.logf("githubsync: session %s: mirror failed: %v", sessionID, err)
	return e.onFailure(ctx, sessionID, repo, res, err)
}

func (e *Engine) onSuccess(ctx context.Context, sessionID string, before Repo, res MirrorResult) (SyncResult, error) {
	if before.Attempts > 0 {
		if err := e.store.ResetAttempts(ctx, sessionID); err != nil {
			return SyncResult{}, fmt.Errorf("githubsync: reset attempts: %w", err)
		}
	}
	after, err := e.store.GetRepo(ctx, sessionID)
	if err != nil {
		return SyncResult{}, err
	}
	tips, err := e.tips.TurnTips(ctx, sessionID)
	if err != nil {
		return SyncResult{}, fmt.Errorf("githubsync: list turn tips: %w", err)
	}
	tips = dedupTips(tips)
	state, outcome := StatePending, OutcomePending
	if n := len(tips); n > 0 && after.SyncedSHA == tips[n-1].SHA {
		state, outcome = StateSynced, OutcomeSynced
	}
	if err := e.store.SetStateIfActive(ctx, sessionID, state, ""); err != nil {
		if errors.Is(err, ErrStateChanged) {
			return SyncResult{Outcome: OutcomeSkipped, Mirror: res}, nil
		}
		return SyncResult{}, fmt.Errorf("githubsync: set state: %w", err)
	}
	return SyncResult{Outcome: outcome, Mirror: res}, nil
}

func (e *Engine) onFailure(ctx context.Context, sessionID string, before Repo, res MirrorResult, cause error) (SyncResult, error) {
	out := SyncResult{Mirror: res, Attempt: before.Attempts}
	fail := func(state, reason string) (SyncResult, error) {
		if err := e.store.SetStateIfActive(ctx, sessionID, state, reason); err != nil {
			if errors.Is(err, ErrStateChanged) {
				return SyncResult{Outcome: OutcomeSkipped, Mirror: res}, nil
			}
			return SyncResult{}, fmt.Errorf("githubsync: set state: %w", err)
		}
		out.Reason = reason
		if state == StateDiverged {
			out.Outcome = OutcomeDiverged
		} else {
			out.Outcome = OutcomeFailed
		}
		return out, nil
	}

	var tl *TreeLimitError
	var rl *github.RateLimitError
	switch {
	case errors.Is(cause, github.ErrRemoteMoved):
		return fail(StateDiverged, ReasonRemoteMoved)
	case errors.Is(cause, github.ErrRepoNotFound):
		return fail(StateFailed, ReasonRepoNotFound)
	case errors.Is(cause, github.ErrPermission):
		return fail(StateFailed, ReasonPermission)
	case errors.As(cause, &tl):
		return fail(StateFailed, ReasonTreeTooLarge)
	case errors.Is(cause, ErrUnknownTip), errors.Is(cause, ErrNotFound), errors.Is(cause, ErrUnsafeArchivePath):
		return fail(StateFailed, ReasonInternal)
	case errors.Is(cause, github.ErrRateLimited):
		var resetAt time.Time
		if errors.As(cause, &rl) {
			resetAt = rl.ResetAt
		}
		return e.onRateLimit(ctx, sessionID, resetAt, out)
	}

	// Transient: network, 5xx, timeout, or anything not recognized. Progress
	// made in this pass means the failures are not consecutive any more.
	if res.Pushed+res.Recovered+res.Advanced > 0 && before.Attempts > 0 {
		if err := e.store.ResetAttempts(ctx, sessionID); err != nil {
			return SyncResult{}, fmt.Errorf("githubsync: reset attempts: %w", err)
		}
		before.Attempts = 0
	}
	n := before.Attempts + 1
	next := e.now().Add(e.backoff(n))
	// Not every transient failure is GitHub's: a turn tree the builder could
	// not read is ours, and must not read as "GitHub unavailable" in the UI.
	reason := ReasonGitHubUnavailable
	if errors.Is(cause, ErrLocalRead) {
		reason = ReasonInternal
	}
	attempts, err := e.store.BumpAttempt(ctx, sessionID, reason, next)
	if errors.Is(err, ErrStateChanged) {
		return SyncResult{Outcome: OutcomeSkipped, Mirror: res}, nil
	}
	if err != nil {
		return SyncResult{}, fmt.Errorf("githubsync: bump attempt: %w", err)
	}
	out.Attempt = attempts
	if attempts >= MaxTransientAttempts {
		return fail(StateFailed, reason)
	}
	out.Outcome, out.Reason, out.NextAttemptAt = OutcomeRetry, reason, next
	return out, nil
}

// onRateLimit stores the installation-wide backoff (shared by every replica and
// session) and defers this session to it, without counting an attempt.
func (e *Engine) onRateLimit(ctx context.Context, sessionID string, resetAt time.Time, out SyncResult) (SyncResult, error) {
	now := e.now()
	until := resetAt
	if until.IsZero() || !until.After(now) {
		until = now.Add(rateLimitFallback)
	}
	if max := now.Add(rateLimitMax); until.After(max) {
		until = max
	}
	if err := e.store.SetGlobalBackoff(ctx, until); err != nil {
		return SyncResult{}, fmt.Errorf("githubsync: set global backoff: %w", err)
	}
	if err := e.store.Defer(ctx, sessionID, ReasonRateLimited, until); err != nil {
		if errors.Is(err, ErrStateChanged) {
			return SyncResult{Outcome: OutcomeSkipped, Mirror: out.Mirror}, nil
		}
		return SyncResult{}, fmt.Errorf("githubsync: defer: %w", err)
	}
	out.Outcome, out.Reason, out.NextAttemptAt = OutcomeRateLimit, ReasonRateLimited, until
	return out, nil
}

// RetryManual is the Retry button: it resets the attempts and moves a FAILED
// repository back to pending, due now. A diverged repository is refused with
// ErrRetryDiverged (the remote must be reconciled first) and any other state
// with ErrRetryNotFailed. The caller holds the session lock.
func (e *Engine) RetryManual(ctx context.Context, sessionID string) error {
	return RetryManual(ctx, e.store, sessionID)
}

// RetryManual is Engine.RetryManual over a bare Store, for callers that only
// reset state (the retry route) and have no engine.
func RetryManual(ctx context.Context, st Store, sessionID string) error {
	repo, err := st.GetRepo(ctx, sessionID)
	if err != nil {
		return err
	}
	switch repo.State {
	case StateFailed:
	case StateDiverged:
		return ErrRetryDiverged
	default:
		return ErrRetryNotFailed
	}
	// Attempts first: a crash in between leaves a failed row that can be
	// retried again, never a pending one with its old counter.
	if err := st.ResetAttempts(ctx, sessionID); err != nil {
		return fmt.Errorf("githubsync: reset attempts: %w", err)
	}
	if err := st.SetState(ctx, sessionID, StatePending, ""); err != nil {
		return fmt.Errorf("githubsync: set state: %w", err)
	}
	return nil
}

// HeadReader reads the head of a remote branch: the part of Writer that
// RetryDiverged needs.
type HeadReader interface {
	BranchHead(ctx context.Context, owner, repo, branch string) (RemoteCommit, error)
	// RepoExists tells a deleted branch from a deleted repository: a missing
	// ref answers the same for both.
	RepoExists(ctx context.Context, owner, repo string) (bool, error)
}

// RetryDiverged is the way out of the diverged state. The engine marked the
// repository diverged because orbit/work was not where Orbit left it
// (builder_repos.remote_sha). If the user put it back there, the mirror can
// continue: the state goes back to pending, due now, with the attempts reset.
// If orbit/work is anywhere else (or gone), or Orbit never recorded a head for
// it (the divergence happened on the very first push, so there is nothing to
// compare with), ErrRetryDiverged and nothing is written. It only reads: it
// never writes to GitHub, so it cannot overwrite what was pushed outside Orbit.
// A repository that no longer exists is github.ErrRepoNotFound (wrapped), not a
// divergence; the row becomes failed with reason repo_not_found, which the create
// route can replace. A GitHub read failure is returned wrapped, with the state untouched. The
// caller holds the session lock.
func RetryDiverged(ctx context.Context, st Store, gh HeadReader, sessionID string) error {
	repo, err := st.GetRepo(ctx, sessionID)
	if err != nil {
		return err
	}
	if repo.State != StateDiverged {
		return ErrRetryNotDiverged
	}
	if repo.RemoteSHA == "" {
		return ErrRetryDiverged
	}
	head, err := gh.BranchHead(ctx, repo.Owner, repo.Name, BranchWork)
	if err != nil {
		return fmt.Errorf("githubsync: read %s: %w", BranchWork, err)
	}
	if !head.Exists {
		// The same missing ref for a deleted branch and a deleted repository:
		// only the first is a divergence the user can reconcile.
		found, err := gh.RepoExists(ctx, repo.Owner, repo.Name)
		if err != nil {
			return fmt.Errorf("githubsync: check repository: %w", err)
		}
		if !found {
			// Nothing is left to reconcile: record it as a failed repository (reason
			// repo_not_found) so the project can be given a new one. A failure to
			// record is only logged; the caller still answers repo_not_found.
			if err := st.SetState(ctx, sessionID, StateFailed, ReasonRepoNotFound); err != nil {
				log.Printf("githubsync: record repo_not_found for %s: %v", sessionID, err)
			}
			return fmt.Errorf("githubsync: %s/%s: %w", repo.Owner, repo.Name, github.ErrRepoNotFound)
		}
		return ErrRetryDiverged
	}
	if !strings.EqualFold(head.SHA, repo.RemoteSHA) {
		return ErrRetryDiverged
	}
	// Attempts first, as in RetryManual: a crash in between leaves a diverged
	// row that can be retried again.
	if err := st.ResetAttempts(ctx, sessionID); err != nil {
		return fmt.Errorf("githubsync: reset attempts: %w", err)
	}
	if err := st.SetState(ctx, sessionID, StatePending, ""); err != nil {
		return fmt.Errorf("githubsync: set state: %w", err)
	}
	return nil
}

func defaultLogf(format string, args ...any) { log.Printf(format, args...) }
