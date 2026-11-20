package githubsync

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

const secretText = "SECRET-GITHUB-BODY-owner/private-repo token=ghs_abc"

var t0 = time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)

// flakyRemote wraps the fake remote and injects errors.
type flakyRemote struct {
	*fakeRemote
	branchErr    error
	incErr       func(call int) error // by CommitIncremental call number (1-based)
	incCalls     int
	branchCalls  int
	commitErr    error
	cancelOnCall context.CancelFunc
}

func (f *flakyRemote) BranchHead(ctx context.Context, o, r, b string) (RemoteCommit, error) {
	f.branchCalls++
	if f.cancelOnCall != nil {
		f.cancelOnCall()
	}
	if f.branchErr != nil {
		return RemoteCommit{}, f.branchErr
	}
	return f.fakeRemote.BranchHead(ctx, o, r, b)
}

func (f *flakyRemote) CommitTree(ctx context.Context, o, r, b string, files []github.TreeFile, m, p string) (string, error) {
	if f.commitErr != nil {
		return "", f.commitErr
	}
	return f.fakeRemote.CommitTree(ctx, o, r, b, files, m, p)
}

func (f *flakyRemote) CommitIncremental(ctx context.Context, o, r, b string, cs github.ChangeSet, m, l, e string) (string, error) {
	f.incCalls++
	if f.incErr != nil {
		if err := f.incErr(f.incCalls); err != nil {
			return "", err
		}
	}
	return f.fakeRemote.CommitIncremental(ctx, o, r, b, cs, m, l, e)
}

type syncEnv struct {
	st    *fakeStore
	gh    *flakyRemote
	eng   *Engine
	clock *time.Time
	logs  []string
}

// newSyncEnv: two turns, session already bootstrapped through turn 0 unless
// fresh is true (then BranchHead is the first remote call).
func newSyncEnv(t *testing.T, turns *fakeTurns) *syncEnv {
	t.Helper()
	e := &syncEnv{st: freshStore(), gh: &flakyRemote{fakeRemote: newFakeRemote()}, clock: new(time.Time)}
	*e.clock = t0
	e.eng = NewEngine(e.st, turns, turns, e.gh).
		WithClock(func() time.Time { return *e.clock }).
		WithLogf(func(f string, a ...any) { e.logs = append(e.logs, fmt.Sprintf(f, a...)) })
	return e
}

func twoTurns() *fakeTurns {
	return history(fileSet{"a.txt": "1"}, fileSet{"a.txt": "2"})
}

func mustSync(t *testing.T, e *syncEnv) SyncResult {
	t.Helper()
	res, err := e.eng.Sync(context.Background(), "s1")
	if err != nil {
		t.Fatalf("Sync: %v", err)
	}
	return res
}

// noRawText asserts the stored reason is a fixed code and neither it nor the
// returned error carries the secret.
func (e *syncEnv) noRawText(t *testing.T, res SyncResult, err error) {
	t.Helper()
	if !validReason(e.st.repo.Reason) || strings.Contains(e.st.repo.Reason, "SECRET") || strings.Contains(res.Reason, "SECRET") {
		t.Errorf("reason %q / %q is not a fixed code", e.st.repo.Reason, res.Reason)
	}
	if err != nil && strings.Contains(err.Error(), "SECRET") {
		t.Errorf("returned error leaks text: %v", err)
	}
}

// ---- design 3.6 failure table, one test per row ----

func TestFailureRowTransientBacksOffExponentially(t *testing.T) {
	timeout := &net.DNSError{Err: "i/o timeout", IsTimeout: true}
	causes := map[string]error{
		"network":  fmt.Errorf("dial: %w", timeout),
		"5xx":      errors.New("github: unexpected response status 502"),
		"timeout":  context.DeadlineExceeded,
		"fallback": errors.New(secretText), // unclassified is treated as transient
	}
	for name, cause := range causes {
		t.Run(name, func(t *testing.T) {
			e := newSyncEnv(t, twoTurns())
			e.gh.branchErr = cause
			want := []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 15 * time.Minute}
			for i, d := range want {
				res, err := e.eng.Sync(context.Background(), "s1")
				if err != nil {
					t.Fatalf("attempt %d: %v", i+1, err)
				}
				if res.Outcome != OutcomeRetry || res.Reason != ReasonGitHubUnavailable {
					t.Fatalf("attempt %d: %+v", i+1, res)
				}
				r := e.st.repo
				if r.State != StatePending || r.Reason != ReasonGitHubUnavailable || r.Attempts != i+1 {
					t.Fatalf("attempt %d: state %s/%s attempts %d", i+1, r.State, r.Reason, r.Attempts)
				}
				if got := r.NextAttemptAt.Sub(t0); got != d {
					t.Fatalf("attempt %d: backoff %v, want %v", i+1, got, d)
				}
				e.noRawText(t, res, err)
			}
		})
	}
}

func TestFailureRowRateLimitSetsGlobalBackoffWithoutCountingAttempt(t *testing.T) {
	reset := t0.Add(7 * time.Minute)
	e := newSyncEnv(t, twoTurns())
	e.st.repo.Attempts = 2
	e.gh.branchErr = fmt.Errorf("read: %w", &github.RateLimitError{ResetAt: reset})
	res := mustSync(t, e)
	if res.Outcome != OutcomeRateLimit || res.Reason != ReasonRateLimited || !res.NextAttemptAt.Equal(reset) {
		t.Fatalf("result %+v", res)
	}
	r := e.st.repo
	if r.State != StatePending || r.Reason != ReasonRateLimited || r.Attempts != 2 || !r.NextAttemptAt.Equal(reset) {
		t.Fatalf("repo %+v", r)
	}
	if g, _ := e.st.GlobalBackoffUntil(context.Background()); !g.Equal(reset) {
		t.Fatalf("global backoff %v, want %v", g, reset)
	}
}

func TestRateLimitResetTimeIsSanitized(t *testing.T) {
	cases := map[string]struct {
		reset time.Time
		want  time.Time
	}{
		"missing": {time.Time{}, t0.Add(rateLimitFallback)},
		"past":    {t0.Add(-time.Hour), t0.Add(rateLimitFallback)},
		"far":     {t0.Add(48 * time.Hour), t0.Add(rateLimitMax)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := newSyncEnv(t, twoTurns())
			e.gh.branchErr = &github.RateLimitError{ResetAt: tc.reset}
			res := mustSync(t, e)
			if !res.NextAttemptAt.Equal(tc.want) {
				t.Fatalf("until %v, want %v", res.NextAttemptAt, tc.want)
			}
		})
	}
}

func TestFailureRowPermissionFails(t *testing.T) {
	e := newSyncEnv(t, twoTurns())
	e.gh.branchErr = fmt.Errorf("wrapped: %w: %s", github.ErrPermission, secretText)
	res, err := e.eng.Sync(context.Background(), "s1")
	if err != nil || res.Outcome != OutcomeFailed {
		t.Fatalf("res %+v err %v", res, err)
	}
	if r := e.st.repo; r.State != StateFailed || r.Reason != ReasonPermission || r.Attempts != 0 {
		t.Fatalf("repo %+v", r)
	}
	e.noRawText(t, res, err)
}

func TestFailureRowRepoNotFoundFails(t *testing.T) {
	e := newSyncEnv(t, twoTurns())
	e.gh.branchErr = fmt.Errorf("%w: org/proj", github.ErrRepoNotFound)
	res, err := e.eng.Sync(context.Background(), "s1")
	if err != nil || res.Outcome != OutcomeFailed {
		t.Fatalf("res %+v err %v", res, err)
	}
	if r := e.st.repo; r.State != StateFailed || r.Reason != ReasonRepoNotFound {
		t.Fatalf("repo %+v", r)
	}
}

func TestFailureRowRemoteMovedDiverges(t *testing.T) {
	e := newSyncEnv(t, twoTurns())
	mustSync(t, e) // mirrors both turns
	// Someone wrote to orbit/work: the next turn finds a moved head.
	turns := history(fileSet{"a.txt": "1"}, fileSet{"a.txt": "2"}, fileSet{"a.txt": "3"})
	e.eng = NewEngine(e.st, turns, turns, e.gh).WithClock(func() time.Time { return *e.clock })
	e.gh.branches[BranchWork] = "someone-elses-commit"
	e.gh.commits["someone-elses-commit"] = &fakeCommit{sha: "someone-elses-commit", message: "manual"}
	res := mustSync(t, e)
	if res.Outcome != OutcomeDiverged || res.Reason != ReasonRemoteMoved {
		t.Fatalf("res %+v", res)
	}
	if r := e.st.repo; r.State != StateDiverged || r.Reason != ReasonRemoteMoved {
		t.Fatalf("repo %+v", r)
	}
}

func TestFailureRowTreeTooLargeFails(t *testing.T) {
	big := string(make([]byte, MaxTreeFileBytes+1))
	e := newSyncEnv(t, history(fileSet{"a.txt": "1"}, fileSet{"a.txt": "1", "big.bin": big}))
	mustSync(t, e) // fresh: turn 0 ok then turn 1 is over the limit
	if r := e.st.repo; r.State != StateFailed || r.Reason != ReasonTreeTooLarge {
		t.Fatalf("repo %+v", r)
	}
	if e.st.repo.SyncedSHA != "local0" {
		t.Errorf("turn 0 stays mirrored, synced_sha = %q", e.st.repo.SyncedSHA)
	}
}

func TestFailureRowEightConsecutiveTransientFailuresFail(t *testing.T) {
	e := newSyncEnv(t, twoTurns())
	e.gh.branchErr = errors.New("github: unexpected response status 503")
	for i := 1; i < MaxTransientAttempts; i++ {
		if res := mustSync(t, e); res.Outcome != OutcomeRetry {
			t.Fatalf("attempt %d: %+v", i, res)
		}
	}
	res := mustSync(t, e)
	if res.Outcome != OutcomeFailed || res.Reason != ReasonGitHubUnavailable {
		t.Fatalf("8th: %+v", res)
	}
	if r := e.st.repo; r.State != StateFailed || r.Reason != ReasonGitHubUnavailable || r.Attempts != MaxTransientAttempts {
		t.Fatalf("repo %+v", r)
	}
	// failed is terminal for the engine: no more GitHub calls.
	calls := e.gh.branchCalls
	if res := mustSync(t, e); res.Outcome != OutcomeSkipped || e.gh.branchCalls != calls {
		t.Fatalf("failed repo was retried: %+v", res)
	}
}

// ---- beyond the table ----

func TestUnknownTipFailsInternal(t *testing.T) {
	e := newSyncEnv(t, twoTurns())
	e.st.repo.SyncedSHA = "not-a-tip"
	res := mustSync(t, e)
	if res.Outcome != OutcomeFailed || e.st.repo.State != StateFailed || e.st.repo.Reason != ReasonInternal {
		t.Fatalf("res %+v repo %+v", res, e.st.repo)
	}
}

func TestStoredReasonAndErrorsNeverCarryRawText(t *testing.T) {
	causes := []error{
		errors.New(secretText),
		fmt.Errorf("%w: %s", github.ErrPermission, secretText),
		fmt.Errorf("%w: %s", github.ErrRepoNotFound, secretText),
		fmt.Errorf("%w: %s", github.ErrRemoteMoved, secretText),
		fmt.Errorf("%w: %s", github.ErrRateLimited, secretText),
		fmt.Errorf("%w: %s", ErrUnknownTip, secretText),
	}
	for i, cause := range causes {
		e := newSyncEnv(t, twoTurns())
		e.gh.branchErr = cause
		res, err := e.eng.Sync(context.Background(), "s1")
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		e.noRawText(t, res, err)
		if r := e.st.repo.Reason; r == "" || r != res.Reason {
			t.Errorf("%d: stored reason %q, result %q", i, r, res.Reason)
		}
	}
	// The cause goes to the log, where it belongs.
	e := newSyncEnv(t, twoTurns())
	e.gh.branchErr = errors.New(secretText)
	mustSync(t, e)
	if len(e.logs) != 1 || !strings.Contains(e.logs[0], "SECRET") {
		t.Errorf("logs = %v", e.logs)
	}
}

func TestDivergenceIsNotRetriedAutomaticallyAndManualRetryOnlyResetsFailed(t *testing.T) {
	ctx := context.Background()

	// diverged: Sync skips it, RetryManual refuses it.
	e := newSyncEnv(t, twoTurns())
	e.st.repo.State, e.st.repo.Reason, e.st.repo.Attempts = StateDiverged, ReasonRemoteMoved, 3
	if res := mustSync(t, e); res.Outcome != OutcomeSkipped || e.gh.branchCalls != 0 || len(e.gh.pushes) != 0 {
		t.Fatalf("diverged was worked on: %+v calls=%d", res, e.gh.branchCalls)
	}
	if err := e.eng.RetryManual(ctx, "s1"); !errors.Is(err, ErrRetryDiverged) {
		t.Fatalf("RetryManual on diverged = %v", err)
	}
	if r := e.st.repo; r.State != StateDiverged || r.Attempts != 3 {
		t.Fatalf("diverged row changed: %+v", r)
	}

	// failed: attempts reset, back to pending, then Sync works again.
	e = newSyncEnv(t, twoTurns())
	e.st.repo.State, e.st.repo.Reason, e.st.repo.Attempts = StateFailed, ReasonPermission, 8
	if res := mustSync(t, e); res.Outcome != OutcomeSkipped {
		t.Fatalf("failed was worked on: %+v", res)
	}
	if err := e.eng.RetryManual(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if r := e.st.repo; r.State != StatePending || r.Reason != "" || r.Attempts != 0 {
		t.Fatalf("after retry: %+v", r)
	}
	if res := mustSync(t, e); res.Outcome != OutcomeSynced {
		t.Fatalf("after retry: %+v", res)
	}

	// pending / synced / off: not retryable.
	for _, st := range []string{StatePending, StateSynced, StateOff} {
		e = newSyncEnv(t, twoTurns())
		e.st.repo.State = st
		if err := e.eng.RetryManual(ctx, "s1"); !errors.Is(err, ErrRetryNotFailed) {
			t.Errorf("RetryManual on %s = %v", st, err)
		}
	}
}

func TestRateLimitAcrossTwoSessionsSharesOneGlobalBackoff(t *testing.T) {
	reset := t0.Add(5 * time.Minute)
	shared := new(time.Time)

	a := newSyncEnv(t, twoTurns())
	a.st.global = shared
	a.gh.branchErr = &github.RateLimitError{ResetAt: reset}
	mustSync(t, a)

	b := newSyncEnv(t, twoTurns())
	b.st.global = shared
	res := mustSync(t, b)
	if res.Outcome != OutcomeRateLimit || !res.NextAttemptAt.Equal(reset) {
		t.Fatalf("b: %+v", res)
	}
	if b.gh.branchCalls != 0 || len(b.gh.pushes) != 0 {
		t.Errorf("b talked to GitHub during the global backoff")
	}
	if r := b.st.repo; r.State != StatePending || r.Reason != ReasonRateLimited || r.Attempts != 0 || !r.NextAttemptAt.Equal(reset) {
		t.Fatalf("b repo %+v", r)
	}

	// After the reset the backoff no longer applies.
	*b.clock = reset.Add(time.Second)
	if res := mustSync(t, b); res.Outcome != OutcomeSynced {
		t.Fatalf("b after reset: %+v", res)
	}
}

func TestSuccessSyncedResetsAttemptsAndReason(t *testing.T) {
	e := newSyncEnv(t, twoTurns())
	e.st.repo.Attempts, e.st.repo.Reason = 4, ReasonGitHubUnavailable
	res := mustSync(t, e)
	if res.Outcome != OutcomeSynced || res.Mirror.Pushed != 2 {
		t.Fatalf("res %+v", res)
	}
	if r := e.st.repo; r.State != StateSynced || r.Reason != "" || r.Attempts != 0 || r.SyncedSHA != "local1" {
		t.Fatalf("repo %+v", r)
	}
}

// growing adds a tip after the first TurnTips call: a turn finished while the
// pass was running.
type growing struct {
	*fakeTurns
	calls int
}

func (g *growing) TurnTips(ctx context.Context, id string) ([]Tip, error) {
	g.calls++
	tips, _ := g.fakeTurns.TurnTips(ctx, id)
	if g.calls > 1 {
		tips = append(append([]Tip{}, tips...), Tip{Seq: 9, SHA: "local-new", Kind: "chat"})
	}
	return tips, nil
}

func TestSuccessLeavesPendingWhenANewTurnArrived(t *testing.T) {
	base := twoTurns()
	g := &growing{fakeTurns: base}
	e := newSyncEnv(t, base)
	e.eng = NewEngine(e.st, g, base, e.gh).WithClock(func() time.Time { return *e.clock })
	res := mustSync(t, e)
	if res.Outcome != OutcomePending || e.st.repo.State != StatePending || e.st.repo.Reason != "" {
		t.Fatalf("res %+v repo %+v", res, e.st.repo)
	}
}

func TestProgressBeforeATransientFailureRestartsTheConsecutiveCount(t *testing.T) {
	turns := history(fileSet{"a": "1"}, fileSet{"a": "2"}, fileSet{"a": "3"})
	e := newSyncEnv(t, turns)
	mustSync(t, e) // everything mirrored once
	turns2 := history(fileSet{"a": "1"}, fileSet{"a": "2"}, fileSet{"a": "3"}, fileSet{"a": "4"}, fileSet{"a": "5"})
	e.eng = NewEngine(e.st, turns2, turns2, e.gh).WithClock(func() time.Time { return *e.clock })
	e.st.repo.Attempts = 5
	e.gh.incCalls = 0
	e.gh.incErr = func(call int) error {
		if call == 2 {
			return errors.New("boom")
		}
		return nil
	}
	res := mustSync(t, e)
	if res.Outcome != OutcomeRetry || res.Mirror.Pushed != 1 || e.st.repo.Attempts != 1 {
		t.Fatalf("res %+v attempts %d", res, e.st.repo.Attempts)
	}
}

func TestCancelledContextIsNotAFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e := newSyncEnv(t, twoTurns())
	e.gh.cancelOnCall = cancel
	e.gh.branchErr = context.Canceled
	before := e.st.repo
	_, err := e.eng.Sync(ctx, "s1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if e.st.repo != before {
		t.Fatalf("state touched on shutdown: %+v", e.st.repo)
	}
}

func TestSyncNeverTouchesTurnState(t *testing.T) {
	// The engine only has the Store interface; this pins that a failure writes
	// nothing but builder_repos columns (state, reason, attempts, next_attempt).
	e := newSyncEnv(t, twoTurns())
	e.gh.branchErr = errors.New("boom")
	mustSync(t, e)
	if len(e.st.records) != 0 || len(e.st.advances) != 0 {
		t.Fatalf("failure recorded commits: %v %v", e.st.records, e.st.advances)
	}
}

func TestDefaultBackoff(t *testing.T) {
	cases := map[int]time.Duration{0: 15 * time.Second, 1: 15 * time.Second, 2: 30 * time.Second, 7: 15 * time.Minute, 8: 15 * time.Minute, 100: 15 * time.Minute}
	for n, want := range cases {
		if got := DefaultBackoff(n); got != want {
			t.Errorf("DefaultBackoff(%d) = %v, want %v", n, got, want)
		}
	}
}

func TestSyncSkipsArchivedSessionWithoutGitHubCallOrStateChange(t *testing.T) {
	e := newSyncEnv(t, twoTurns())
	e.st.archived = true
	before := e.st.repo

	res := mustSync(t, e)
	if res.Outcome != OutcomeSkipped {
		t.Fatalf("outcome = %q, want skipped", res.Outcome)
	}
	if e.st.repo != before {
		t.Errorf("state changed: %+v -> %+v", before, e.st.repo)
	}
	if len(e.st.records) != 0 || len(e.st.advances) != 0 {
		t.Errorf("store written: records=%v advances=%v", e.st.records, e.st.advances)
	}
	if e.gh.refCreations != 0 || len(e.gh.branches) != 0 {
		t.Errorf("GitHub touched: refCreations=%d branches=%v", e.gh.refCreations, e.gh.branches)
	}
}
