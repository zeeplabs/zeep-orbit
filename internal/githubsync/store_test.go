package githubsync_test

// store_test.go — integration tests of the sync state store against a real
// Postgres (TEST_DATABASE_URL, no DB mocking). External test package: dashboard
// (for ProvisionZeepSystem) will import githubsync, so an in-package test
// importing dashboard would be an import cycle.
//
// Other suites share this database, so every assertion is scoped to the
// sessions this test created.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/dashboard"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

type env struct {
	pool *db.Pool
	st   *githubsync.PGStore
	user string
	app  string
	seq  int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to test DB: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := dashboard.ProvisionZeepSystem(ctx, pool); err != nil {
		t.Fatalf("provision zeep_system: %v", err)
	}

	suffix := time.Now().UnixNano()
	u, err := dashboard.CreateUser(ctx, pool, fmt.Sprintf("ghsync-store-%d@example.com", suffix), "u", "hash", "member")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	e := &env{pool: pool, st: githubsync.NewPGStore(pool), user: u.ID}
	if err := pool.QueryRow(ctx,
		`INSERT INTO zeep_system.apps (name, owner_id) VALUES ($1, $2) RETURNING id`,
		fmt.Sprintf("ghsync-store-%d", suffix), e.user).Scan(&e.app); err != nil {
		t.Fatalf("create app: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		// Sessions, repos, commits and turns cascade from the app and the user.
		_, _ = pool.Exec(bg, `DELETE FROM zeep_system.builder_sessions WHERE backend_app_id = $1`, e.app)
		_, _ = pool.Exec(bg, `DELETE FROM zeep_system.apps WHERE id = $1`, e.app)
		_, _ = pool.Exec(bg, `DELETE FROM zeep_system.dashboard_users WHERE id = $1`, e.user)
		_, _ = pool.Exec(bg, `UPDATE zeep_system.builder_settings SET github_sync_backoff_until = NULL WHERE id = 1`)
	})
	return e
}

// session inserts a builder session at head. A repo row is added when withRepo.
func (e *env) session(t *testing.T, head string, withRepo bool) string {
	t.Helper()
	ctx := context.Background()
	var id string
	if err := e.pool.QueryRow(ctx, `
		INSERT INTO zeep_system.builder_sessions
		  (owner_user_id, backend_app_id, template_kind, template_version, head_sha)
		VALUES ($1, $2, 'default', 'v0', $3) RETURNING id::text`, e.user, e.app, head).Scan(&id); err != nil {
		t.Fatalf("create session: %v", err)
	}
	if withRepo {
		e.seq++
		created, err := e.st.CreateRepo(ctx, id, "org", fmt.Sprintf("repo-%d", e.seq), "https://github.com/org/x")
		if err != nil || !created {
			t.Fatalf("CreateRepo: created=%v err=%v", created, err)
		}
	}
	return id
}

func (e *env) turn(t *testing.T, session string, seq int, status string) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), `
		INSERT INTO zeep_system.builder_turns (session_id, seq, status) VALUES ($1, $2, $3)`,
		session, seq, status); err != nil {
		t.Fatalf("create turn: %v", err)
	}
}

func (e *env) setNext(t *testing.T, session string, d time.Duration) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE zeep_system.builder_repos SET next_attempt_at = now() + $2::interval WHERE session_id = $1`,
		session, fmt.Sprintf("%d milliseconds", d.Milliseconds())); err != nil {
		t.Fatalf("set next_attempt_at: %v", err)
	}
}

// dueSet returns which of ids the scan reports.
func (e *env) dueSet(t *testing.T, ids ...string) map[string]githubsync.DueRepo {
	t.Helper()
	due, err := e.st.Due(context.Background(), 10000)
	if err != nil {
		t.Fatalf("Due: %v", err)
	}
	mine := map[string]bool{}
	for _, id := range ids {
		mine[id] = true
	}
	out := map[string]githubsync.DueRepo{}
	for _, d := range due {
		if mine[d.SessionID] {
			out[d.SessionID] = d
		}
	}
	return out
}

func TestDue_OnlyBehindPendingIdleAndDue(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	behind := e.session(t, "h1", true)

	synced := e.session(t, "h1", true) // head == synced_sha
	if err := e.st.AdvanceSynced(ctx, synced, "h1"); err != nil {
		t.Fatal(err)
	}

	emptyHead := e.session(t, "", true) // no turn finished yet

	busy := e.session(t, "h1", true)
	e.turn(t, busy, 1, "running")

	finishedTurn := e.session(t, "h1", true)
	e.turn(t, finishedTurn, 1, "succeeded")

	future := e.session(t, "h1", true)
	e.setNext(t, future, time.Hour)

	var nonPending []string
	for _, st := range []string{githubsync.StateFailed, githubsync.StateDiverged, githubsync.StateOff, githubsync.StateSynced} {
		id := e.session(t, "h1", true)
		if err := e.st.SetState(ctx, id, st, ""); err != nil {
			t.Fatal(err)
		}
		nonPending = append(nonPending, id)
	}

	all := append([]string{behind, synced, emptyHead, busy, finishedTurn, future}, nonPending...)
	got := e.dueSet(t, all...)

	for _, want := range []string{behind, finishedTurn} {
		if _, ok := got[want]; !ok {
			t.Errorf("session %s should be due", want)
		}
	}
	if len(got) != 2 {
		t.Errorf("due = %d sessions, want exactly the behind+idle ones; got %v", len(got), keys(got))
	}
	if d := got[behind]; d.HeadSHA != "h1" || d.SyncedSHA != "" || d.Owner != "org" || d.State != githubsync.StatePending {
		t.Errorf("due row = %+v", d)
	}

	// Becomes due once its time arrives.
	e.setNext(t, future, -time.Second)
	if _, ok := e.dueSet(t, future)[future]; !ok {
		t.Error("session should be due after next_attempt_at passes")
	}
}

func TestDue_SessionWithoutRowIsInvisible(t *testing.T) {
	e := newEnv(t)
	legacy := e.session(t, "h1", false)
	if _, ok := e.dueSet(t, legacy)[legacy]; ok {
		t.Fatal("a session without a builder_repos row must not be scanned (GHS-20)")
	}
	if _, err := e.st.GetRepo(context.Background(), legacy); !errors.Is(err, githubsync.ErrNotFound) {
		t.Fatalf("GetRepo err = %v, want ErrNotFound", err)
	}
	if err := e.st.SetState(context.Background(), legacy, githubsync.StatePending, ""); !errors.Is(err, githubsync.ErrNotFound) {
		t.Fatalf("SetState err = %v, want ErrNotFound", err)
	}
}

func TestDue_GlobalBackoff(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.session(t, "h1", true)

	if got, err := e.st.GlobalBackoffUntil(ctx); err != nil || !got.IsZero() {
		t.Fatalf("initial backoff = %v, %v; want zero", got, err)
	}
	until := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	if err := e.st.SetGlobalBackoff(ctx, until); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.dueSet(t, id)[id]; ok {
		t.Fatal("no session is due during the global backoff")
	}
	// A shorter backoff never shortens the one in force.
	if err := e.st.SetGlobalBackoff(ctx, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ := e.st.GlobalBackoffUntil(ctx)
	if got.Sub(until).Abs() > time.Second {
		t.Fatalf("backoff = %v, want %v kept", got, until)
	}
	// Elapsed backoff does not block.
	if err := e.st.SetGlobalBackoff(ctx, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE zeep_system.builder_settings SET github_sync_backoff_until = now() - interval '1 second' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.dueSet(t, id)[id]; !ok {
		t.Fatal("session should be due once the backoff has passed")
	}
}

func TestLock_TwoCallersOnlyOneTakesSession(t *testing.T) {
	e := newEnv(t)
	id := e.session(t, "h1", true)
	ctx := context.Background()

	const callers = 8
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		holders []*githubsync.RepoLock
		locked  int
	)
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			l, err := e.st.TryLock(ctx, id)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				holders = append(holders, l)
			case errors.Is(err, githubsync.ErrLocked):
				locked++
			default:
				t.Errorf("TryLock: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if len(holders) != 1 || locked != callers-1 {
		t.Fatalf("holders=%d locked=%d, want 1 and %d", len(holders), locked, callers-1)
	}

	// Another session is independent.
	other := e.session(t, "h1", true)
	l2, err := e.st.TryLock(ctx, other)
	if err != nil {
		t.Fatalf("lock of another session: %v", err)
	}
	l2.Release()

	// Same key as publish's mechanism: a raw try-lock on the key sees it held.
	var got bool
	if err := e.pool.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, "builder-repo:"+id).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got {
		_, _ = e.pool.Exec(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, "builder-repo:"+id)
		// pool may hand a different conn for unlock; not asserting further.
		t.Fatal("key builder-repo:<session> should be held by the first caller")
	}

	// Released lock can be taken again; Release is idempotent.
	holders[0].Release()
	holders[0].Release()
	l3, err := e.st.TryLock(ctx, id)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	l3.Release()
}

func TestRecordCommit_AdvancesPointersAtomically(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.session(t, "h2", true)

	if err := e.st.RecordCommit(ctx, id, 1, "h1", "r1"); err != nil {
		t.Fatalf("RecordCommit: %v", err)
	}
	if err := e.st.RecordCommit(ctx, id, 2, "h2", "r2"); err != nil {
		t.Fatalf("RecordCommit 2: %v", err)
	}
	r, err := e.st.GetRepo(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if r.SyncedSHA != "h2" || r.RemoteSHA != "r2" || r.SyncedAt == nil {
		t.Fatalf("repo = %+v", r)
	}
	cs, err := e.st.ListCommits(ctx, id)
	if err != nil || len(cs) != 2 || cs[0].LocalSHA != "h1" || cs[1].RemoteSHA != "r2" || cs[1].TurnSeq != 2 {
		t.Fatalf("commits = %+v err=%v", cs, err)
	}
	// Caught up: no longer due.
	if _, ok := e.dueSet(t, id)[id]; ok {
		t.Fatal("a repository at head must not be due")
	}

	// Replaying a record (crash between GitHub and Postgres) is idempotent.
	if err := e.st.RecordCommit(ctx, id, 2, "h2", "r2"); err != nil {
		t.Fatalf("replay: %v", err)
	}
	if cs, _ := e.st.ListCommits(ctx, id); len(cs) != 2 {
		t.Fatalf("replay duplicated the commit row: %d", len(cs))
	}
}

// The commit row is written before the pointer update, so a session with no
// builder_repos row makes the second statement fail after the first succeeded:
// the transaction must leave neither behind.
func TestRecordCommit_FailureMovesNothing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	legacy := e.session(t, "h1", false)

	err := e.st.RecordCommit(ctx, legacy, 1, "h1", "r1")
	if !errors.Is(err, githubsync.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	var n int
	if err := e.pool.QueryRow(ctx,
		`SELECT count(*) FROM zeep_system.builder_repo_commits WHERE session_id = $1`, legacy).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("commit row survived a failed record: %d", n)
	}

	// With a row, a failing statement (turn_seq is fine; force a NOT NULL-safe
	// failure through a cancelled context) leaves the pointers where they were.
	id := e.session(t, "h1", true)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := e.st.RecordCommit(cctx, id, 1, "h1", "r1"); err == nil {
		t.Fatal("expected an error on a cancelled context")
	}
	r, _ := e.st.GetRepo(ctx, id)
	cs, _ := e.st.ListCommits(ctx, id)
	if r.SyncedSHA != "" || r.RemoteSHA != "" || len(cs) != 0 {
		t.Fatalf("state moved after failure: %+v commits=%d", r, len(cs))
	}
}

func TestStateAttemptsAndValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.session(t, "h1", true)

	next := time.Now().Add(15 * time.Second).Truncate(time.Millisecond)
	n, err := e.st.BumpAttempt(ctx, id, githubsync.ReasonGitHubUnavailable, next)
	if err != nil || n != 1 {
		t.Fatalf("BumpAttempt = %d, %v", n, err)
	}
	if n, _ = e.st.BumpAttempt(ctx, id, githubsync.ReasonGitHubUnavailable, next); n != 2 {
		t.Fatalf("attempts = %d, want 2", n)
	}
	r, _ := e.st.GetRepo(ctx, id)
	if r.State != githubsync.StatePending || r.Reason != githubsync.ReasonGitHubUnavailable || r.Attempts != 2 ||
		r.NextAttemptAt.Sub(next).Abs() > time.Second {
		t.Fatalf("repo = %+v", r)
	}
	if _, ok := e.dueSet(t, id)[id]; ok {
		t.Fatal("not due before next_attempt_at")
	}

	// Defer does not count an attempt.
	if err := e.st.Defer(ctx, id, githubsync.ReasonRateLimited, next); err != nil {
		t.Fatal(err)
	}
	if r, _ = e.st.GetRepo(ctx, id); r.Attempts != 2 || r.Reason != githubsync.ReasonRateLimited {
		t.Fatalf("after Defer: %+v", r)
	}

	if err := e.st.ResetAttempts(ctx, id); err != nil {
		t.Fatal(err)
	}
	if r, _ = e.st.GetRepo(ctx, id); r.Attempts != 0 || r.NextAttemptAt.After(time.Now().Add(time.Second)) {
		t.Fatalf("after reset: %+v", r)
	}
	if _, ok := e.dueSet(t, id)[id]; !ok {
		t.Fatal("due again after reset")
	}

	if err := e.st.SetState(ctx, id, githubsync.StateFailed, githubsync.ReasonPermission); err != nil {
		t.Fatal(err)
	}
	if r, _ = e.st.GetRepo(ctx, id); r.State != githubsync.StateFailed || r.Reason != githubsync.ReasonPermission {
		t.Fatalf("after SetState: %+v", r)
	}

	// Only fixed codes: raw upstream text and unknown states are rejected.
	raw := "POST https://api.github.com/repos/o/r: 403 Resource not accessible"
	if err := e.st.SetState(ctx, id, githubsync.StateFailed, raw); !errors.Is(err, githubsync.ErrInvalidArgument) {
		t.Errorf("raw reason accepted: %v", err)
	}
	if _, err := e.st.BumpAttempt(ctx, id, strings.Repeat("x", 100), next); !errors.Is(err, githubsync.ErrInvalidArgument) {
		t.Errorf("long reason accepted: %v", err)
	}
	if err := e.st.SetState(ctx, id, "bogus", ""); !errors.Is(err, githubsync.ErrInvalidArgument) {
		t.Errorf("bogus state accepted: %v", err)
	}
}

func TestCreateRepo_IsIdempotent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.session(t, "h1", true)
	before, _ := e.st.GetRepo(ctx, id)

	created, err := e.st.CreateRepo(ctx, id, "other", "other-name", "https://github.com/other/other-name")
	if err != nil || created {
		t.Fatalf("second CreateRepo created=%v err=%v", created, err)
	}
	after, _ := e.st.GetRepo(ctx, id)
	if after.Owner != before.Owner || after.Name != before.Name || after.State != githubsync.StatePending {
		t.Fatalf("existing row rewritten: %+v -> %+v", before, after)
	}
	if _, err := e.st.CreateRepo(ctx, id, "", "n", "u"); !errors.Is(err, githubsync.ErrInvalidArgument) {
		t.Errorf("empty owner accepted: %v", err)
	}
}

func TestDue_ArchivedSessionIsSkipped(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	live := e.session(t, "h1", true)
	archived := e.session(t, "h1", true)
	if _, err := e.pool.Exec(ctx,
		`UPDATE zeep_system.builder_sessions SET status = 'archived' WHERE id = $1`, archived); err != nil {
		t.Fatalf("archive session: %v", err)
	}
	got := e.dueSet(t, live, archived)
	if _, ok := got[live]; !ok {
		t.Errorf("live session missing from Due: %v", keys(got))
	}
	if _, ok := got[archived]; ok {
		t.Errorf("archived behind+pending session returned by Due")
	}
	if a, err := e.st.SessionArchived(ctx, archived); err != nil || !a {
		t.Errorf("SessionArchived(archived) = %v, %v", a, err)
	}
	if a, err := e.st.SessionArchived(ctx, live); err != nil || a {
		t.Errorf("SessionArchived(live) = %v, %v", a, err)
	}
	if _, err := e.st.SessionArchived(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, githubsync.ErrNotFound) {
		t.Errorf("unknown session err = %v, want ErrNotFound", err)
	}
}

func TestCreateRepoWithState(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.session(t, "h1", false)

	created, err := e.st.CreateRepoWithState(ctx, id, "org", "failed-repo", "", githubsync.StateFailed, githubsync.ReasonPermission)
	if err != nil || !created {
		t.Fatalf("CreateRepoWithState created=%v err=%v", created, err)
	}
	r, err := e.st.GetRepo(ctx, id)
	if err != nil || r.State != githubsync.StateFailed || r.Reason != githubsync.ReasonPermission || r.HTMLURL != "" {
		t.Fatalf("row = %+v err=%v", r, err)
	}
	if got := e.dueSet(t, id); len(got) != 0 {
		t.Errorf("failed row returned by Due")
	}

	// Idempotent: second call leaves the row untouched.
	created, err = e.st.CreateRepoWithState(ctx, id, "o2", "n2", "u", githubsync.StatePending, "")
	if err != nil || created {
		t.Fatalf("second call created=%v err=%v", created, err)
	}
	if r2, _ := e.st.GetRepo(ctx, id); r2.State != githubsync.StateFailed || r2.Name != "failed-repo" {
		t.Errorf("row rewritten: %+v", r2)
	}

	// Validation, on a session without a row.
	id2 := e.session(t, "h1", false)
	if _, err := e.st.CreateRepoWithState(ctx, id2, "org", "n", "", "bogus", ""); !errors.Is(err, githubsync.ErrInvalidArgument) {
		t.Errorf("bogus state accepted: %v", err)
	}
	if _, err := e.st.CreateRepoWithState(ctx, id2, "org", "n", "", githubsync.StateFailed, "Raw upstream error: boom"); !errors.Is(err, githubsync.ErrInvalidArgument) {
		t.Errorf("raw reason accepted: %v", err)
	}
	if _, err := e.st.CreateRepoWithState(ctx, id2, "", "n", "", githubsync.StateFailed, ""); !errors.Is(err, githubsync.ErrInvalidArgument) {
		t.Errorf("empty owner accepted: %v", err)
	}
	if _, err := e.st.GetRepo(ctx, id2); !errors.Is(err, githubsync.ErrNotFound) {
		t.Errorf("rejected call left a row: %v", err)
	}
}

func keys(m map[string]githubsync.DueRepo) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
