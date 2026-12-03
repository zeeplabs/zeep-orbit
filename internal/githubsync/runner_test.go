package githubsync_test

// runner_test.go — the scheduler against a real Postgres, with a fake GitHub
// and a fake tree reader. The runner scans the whole database, so every
// assertion is scoped to the sessions the test created.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/github"
	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// ---- fakes ----

type rCommit struct {
	message string
	files   map[string]string
}

// rRemote is an in-memory GitHub shared by every runner of a test; safe for
// concurrent use.
type rRemote struct {
	mu       sync.Mutex
	branches map[string]string
	commits  map[string]*rCommit
	n        int
	pushes   []string // "<branch>:<message first line>", in order
	delay    time.Duration
}

func newRRemote() *rRemote {
	return &rRemote{branches: map[string]string{}, commits: map[string]*rCommit{}}
}

func (r *rRemote) sleep() {
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
}

func (r *rRemote) BranchHead(_ context.Context, _, _, branch string) (githubsync.RemoteCommit, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sha, ok := r.branches[branch]
	if !ok {
		return githubsync.RemoteCommit{}, nil
	}
	return githubsync.RemoteCommit{Exists: true, SHA: sha, Message: r.commits[sha].message}, nil
}

func (r *rRemote) RepoExists(context.Context, string, string) (bool, error) { return true, nil }

func (r *rRemote) add(branch, message string, files map[string]string) string {
	r.n++
	sha := fmt.Sprintf("remote%03d", r.n)
	r.commits[sha] = &rCommit{message: message, files: files}
	r.branches[branch] = sha
	r.pushes = append(r.pushes, branch+":"+strings.SplitN(message, "\n", 2)[0])
	return sha
}

func (r *rRemote) CommitIncremental(_ context.Context, _, _, branch string, cs github.ChangeSet, message, localSHA, expectedHead string) (string, error) {
	r.sleep()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.branches[branch] != expectedHead {
		return "", github.ErrRemoteMoved
	}
	files := map[string]string{}
	for p, c := range r.commits[expectedHead].files {
		files[p] = c
	}
	for _, f := range cs.Upserts {
		files[f.Path] = string(f.Content)
	}
	for _, p := range cs.Deleted {
		delete(files, p)
	}
	return r.add(branch, message+"\n\nOrbit-Commit: "+localSHA, files), nil
}

func (r *rRemote) CommitTree(_ context.Context, _, _, branch string, files []github.TreeFile, message, expectedParent string) (string, error) {
	r.sleep()
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.branches[branch]; exists || expectedParent != "" {
		return "", github.ErrRemoteMoved
	}
	tree := map[string]string{}
	for _, f := range files {
		tree[f.Path] = string(f.Content)
	}
	return r.add(branch, message, tree), nil
}

func (r *rRemote) FastForwardRef(_ context.Context, _, _, branch, sha, expectedCurrent string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.branches[branch]; exists || expectedCurrent != "" {
		return github.ErrRemoteMoved
	}
	r.branches[branch] = sha
	return nil
}

func (r *rRemote) workPushes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, p := range r.pushes {
		if strings.HasPrefix(p, githubsync.BranchWork+":") {
			out = append(out, strings.TrimPrefix(p, githubsync.BranchWork+":"))
		}
	}
	return out
}

func (r *rRemote) pushCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.pushes)
}

// rTrees answers every local sha with a one-file tree whose content is the sha.
type rTrees struct{}

func (rTrees) ReadTree(_ context.Context, _, sha string) ([]github.TreeFile, error) {
	return []github.TreeFile{{Path: "src/App.tsx", Content: []byte(sha)}}, nil
}

// ---- helpers ----

// runnerSetting sets builder_settings.github_sync for the test and restores
// the previous value afterwards.
func (e *env) runnerSetting(t *testing.T, mode string) {
	t.Helper()
	ctx := context.Background()
	prev, err := e.st.SyncSetting(ctx)
	if err != nil {
		t.Fatal(err)
	}
	set := func(m string) {
		if _, err := e.pool.Exec(context.Background(), `
			INSERT INTO zeep_system.builder_settings (id, github_sync) VALUES (1, $1)
			ON CONFLICT (id) DO UPDATE SET github_sync = $1`, m); err != nil {
			t.Fatalf("set github_sync: %v", err)
		}
	}
	set(mode)
	t.Cleanup(func() { set(prev) })
}

// built creates a session with a repository and the given turn tips: tips[0] is
// the turn 0 snapshot, the rest are succeeded turns 1..n. head is the last tip.
func (e *env) built(t *testing.T, tips ...string) string {
	t.Helper()
	id := e.session(t, tips[len(tips)-1], true)
	e.addTips(t, id, 0, tips...)
	return id
}

// addTips stores tips starting at seq first (0 is the snapshot) and moves the
// session head to the last one.
func (e *env) addTips(t *testing.T, id string, first int, tips ...string) {
	t.Helper()
	ctx := context.Background()
	for i, sha := range tips {
		seq := first + i
		if seq == 0 {
			if _, err := e.pool.Exec(ctx, `
				INSERT INTO zeep_system.builder_snapshots (session_id, turn_seq, part, commit_sha, bundle, size_bytes)
				VALUES ($1, 0, 0, $2, '\x00', 1)`, id, sha); err != nil {
				t.Fatalf("insert snapshot: %v", err)
			}
			continue
		}
		if _, err := e.pool.Exec(ctx, `
			INSERT INTO zeep_system.builder_turns (session_id, seq, status, commit_sha) VALUES ($1, $2, 'succeeded', $3)`,
			id, seq, sha); err != nil {
			t.Fatalf("insert turn: %v", err)
		}
	}
	if _, err := e.pool.Exec(ctx, `UPDATE zeep_system.builder_sessions SET head_sha = $2 WHERE id = $1`,
		id, tips[len(tips)-1]); err != nil {
		t.Fatalf("move head: %v", err)
	}
}

func (e *env) newRunner(t *testing.T, remote githubsync.Writer, concurrency int) *githubsync.Runner {
	t.Helper()
	r, err := githubsync.NewRunner(githubsync.RunnerConfig{
		Store: e.st,
		Engine: func(context.Context) (*githubsync.Engine, error) {
			return githubsync.NewEngine(e.st, githubsync.NewPGTurnSource(e.st), rTrees{}, remote).
				WithLogf(func(string, ...any) {}), nil
		},
		Concurrency:   concurrency,
		PollInterval:  20 * time.Millisecond,
		ShutdownGrace: 5 * time.Second,
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// start runs r until the returned stop function is called (it waits for Run).
func start(r *githubsync.Runner) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	return func() { cancel(); <-done }
}

func (e *env) eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (e *env) repo(t *testing.T, id string) githubsync.Repo {
	t.Helper()
	r, err := e.st.GetRepo(context.Background(), id)
	if err != nil {
		t.Fatalf("GetRepo: %v", err)
	}
	return r
}

// lockFree reports whether the session's advisory lock can be taken.
func (e *env) lockFree(t *testing.T, id string) bool {
	t.Helper()
	l, err := e.st.TryLock(context.Background(), id)
	if errors.Is(err, githubsync.ErrLocked) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
	return true
}

// ---- tests ----

func TestRunner_MirrorsTurnsInOrder(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1", "t2")
	remote := newRRemote()

	stop := start(e.newRunner(t, remote, 2))
	defer stop()
	e.eventually(t, "the session to sync", func() bool { return e.repo(t, id).State == githubsync.StateSynced })

	if got := remote.workPushes(); len(got) != 2 || got[0] != "Orbit AI Builder: turn 1" || got[1] != "Orbit AI Builder: turn 2" {
		t.Errorf("orbit/work pushes = %v, want turns 1 and 2 in order", got)
	}
	if r := e.repo(t, id); r.SyncedSHA != "t2" || r.Reason != "" {
		t.Errorf("repo = %+v", r)
	}
}

// Two runners (two replicas) on one database: each turn is pushed exactly once.
func TestRunner_TwoRunnersPushASessionOnce(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1", "t2", "t3")
	remote := newRRemote()
	remote.delay = 30 * time.Millisecond // keep the first sync running while the second runner polls

	stopA := start(e.newRunner(t, remote, 2))
	stopB := start(e.newRunner(t, remote, 2))
	defer stopA()
	defer stopB()
	e.eventually(t, "the session to sync", func() bool { return e.repo(t, id).State == githubsync.StateSynced })
	time.Sleep(300 * time.Millisecond) // a second pass must find nothing to do

	// main + orbit/work initial commit is one push; then one per turn.
	if got, want := remote.pushCount(), 1+3; got != want {
		t.Errorf("pushes = %d, want %d (every turn exactly once): %v", got, want, remote.pushes)
	}
	commits, err := e.st.ListCommits(context.Background(), id)
	if err != nil || len(commits) != 4 {
		t.Errorf("recorded commits = %d (err %v), want 4", len(commits), err)
	}
}

// A turn that finishes while a sync is running is picked up by the next poll,
// after the earlier ones.
func TestRunner_TurnFinishedDuringSyncIsPickedUpInOrder(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1")
	remote := newRRemote()
	remote.delay = 150 * time.Millisecond

	stop := start(e.newRunner(t, remote, 1))
	defer stop()
	e.eventually(t, "the first sync to start", func() bool { return remote.pushCount() >= 1 })
	e.addTips(t, id, 2, "t2") // the turn finishes while the runner is pushing

	e.eventually(t, "the late turn to be mirrored", func() bool {
		r := e.repo(t, id)
		return r.SyncedSHA == "t2" && r.State == githubsync.StateSynced
	})
	if got := remote.workPushes(); len(got) != 2 || got[0] != "Orbit AI Builder: turn 1" || got[1] != "Orbit AI Builder: turn 2" {
		t.Errorf("orbit/work pushes = %v, want turns 1 then 2", got)
	}

	// And a synced repository that falls behind again is woken up.
	e.addTips(t, id, 3, "t3")
	e.eventually(t, "the next turn to be mirrored", func() bool { return e.repo(t, id).SyncedSHA == "t3" })
}

// Stopping the runner in the middle of a sync leaves no advisory lock held.
func TestRunner_ShutdownReleasesTheLock(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1", "t2")
	remote := newRRemote()
	remote.delay = 200 * time.Millisecond

	stop := start(e.newRunner(t, remote, 1))
	e.eventually(t, "a sync to hold the lock", func() bool { return !e.lockFree(t, id) })
	stop() // waits for Run: the in-flight sync finishes inside the grace period

	if !e.lockFree(t, id) {
		t.Fatal("the session lock is still held after Run returned")
	}
}

// A shutdown past the grace period cancels the running sync, releases the lock
// and leaves the state untouched (not counted as a failure).
func TestRunner_ShutdownPastGraceCancelsWithoutCountingAFailure(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1")
	hang := &hangRemote{rRemote: newRRemote(), entered: make(chan struct{}, 1)}

	r, err := githubsync.NewRunner(githubsync.RunnerConfig{
		Store: e.st,
		Engine: func(context.Context) (*githubsync.Engine, error) {
			return githubsync.NewEngine(e.st, githubsync.NewPGTurnSource(e.st), rTrees{}, hang).
				WithLogf(func(string, ...any) {}), nil
		},
		PollInterval:  20 * time.Millisecond,
		ShutdownGrace: 100 * time.Millisecond,
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	stop := start(r)
	select {
	case <-hang.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the sync never reached GitHub")
	}
	stop()

	if !e.lockFree(t, id) {
		t.Error("the session lock is still held")
	}
	if got := e.repo(t, id); got.Attempts != 0 || got.State != githubsync.StatePending {
		t.Errorf("repo after a cancelled sync = %+v, want pending with no attempts", got)
	}
}

// hangRemote blocks CommitTree until its context is cancelled.
type hangRemote struct {
	*rRemote
	entered chan struct{}
}

func (h *hangRemote) CommitTree(ctx context.Context, _, _, _ string, _ []github.TreeFile, _, _ string) (string, error) {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return "", ctx.Err()
}

// Turning the setting off parks repositories (nothing is deleted) and stops
// mirroring; turning it back on catches up from the last synced turn.
func TestRunner_OffParksAndOnCatchesUp(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1")
	remote := newRRemote()

	stop := start(e.newRunner(t, remote, 2))
	defer stop()
	e.eventually(t, "the first sync", func() bool { return e.repo(t, id).State == githubsync.StateSynced })

	e.runnerSetting(t, githubsync.SettingOff)
	e.eventually(t, "the repository to be parked", func() bool { return e.repo(t, id).State == githubsync.StateOff })

	e.addTips(t, id, 2, "t2")
	time.Sleep(300 * time.Millisecond)
	if got := e.repo(t, id); got.State != githubsync.StateOff || got.SyncedSHA != "t1" {
		t.Fatalf("an off repository received a turn: %+v", got)
	}
	if n := len(remote.workPushes()); n != 1 {
		t.Fatalf("pushes while off = %d, want 1 (turn 1 only)", n)
	}
	if commits, _ := e.st.ListCommits(context.Background(), id); len(commits) != 2 {
		t.Fatalf("recorded commits = %d, want 2 (nothing deleted)", len(commits))
	}

	e.runnerSetting(t, githubsync.SettingAuto)
	e.eventually(t, "the repository to catch up", func() bool {
		r := e.repo(t, id)
		return r.State == githubsync.StateSynced && r.SyncedSHA == "t2"
	})
	if got := remote.workPushes(); len(got) != 2 || got[1] != "Orbit AI Builder: turn 2" {
		t.Errorf("pushes = %v, want turn 1 then turn 2", got)
	}
}

// Failed and diverged repositories keep their state when the setting goes off.
func TestRunner_OffKeepsFailedAndDivergedRows(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingOff)
	failed := e.built(t, "t0", "t1")
	diverged := e.built(t, "t0", "t1")
	ctx := context.Background()
	if err := e.st.SetState(ctx, failed, githubsync.StateFailed, githubsync.ReasonPermission); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetState(ctx, diverged, githubsync.StateDiverged, githubsync.ReasonRemoteMoved); err != nil {
		t.Fatal(err)
	}

	stop := start(e.newRunner(t, newRRemote(), 1))
	time.Sleep(200 * time.Millisecond)
	stop()

	if r := e.repo(t, failed); r.State != githubsync.StateFailed || r.Reason != githubsync.ReasonPermission {
		t.Errorf("failed row = %+v", r)
	}
	if r := e.repo(t, diverged); r.State != githubsync.StateDiverged {
		t.Errorf("diverged row = %+v", r)
	}
}

// Without a configured GitHub (no engine) the runner touches no repository.
func TestRunner_NoEngineSyncsNothing(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1")
	r, err := githubsync.NewRunner(githubsync.RunnerConfig{
		Store:        e.st,
		Engine:       func(context.Context) (*githubsync.Engine, error) { return nil, nil },
		PollInterval: 20 * time.Millisecond,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	stop := start(r)
	time.Sleep(200 * time.Millisecond)
	stop()
	if got := e.repo(t, id); got.State != githubsync.StatePending || got.SyncedSHA != "" {
		t.Errorf("repo = %+v, want untouched", got)
	}
}

func TestNewRunner_RequiresStoreAndEngine(t *testing.T) {
	if _, err := githubsync.NewRunner(githubsync.RunnerConfig{}); err == nil {
		t.Error("a runner without a store must be refused")
	}
	e := newEnv(t)
	if _, err := githubsync.NewRunner(githubsync.RunnerConfig{Store: e.st}); err == nil {
		t.Error("a runner without an engine function must be refused")
	}
}

// ---- store additions ----

func TestSyncSetting_DefaultsToOffWithoutARow(t *testing.T) {
	e := newEnv(t)
	got, err := e.st.SyncSetting(context.Background())
	if err != nil || (got != githubsync.SettingOff && got != githubsync.SettingAuto) {
		t.Fatalf("SyncSetting() = %q, %v", got, err)
	}
}

func TestPGTurnSource_TipsInOrder(t *testing.T) {
	e := newEnv(t)
	id := e.built(t, "t0", "t1", "t2")
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE zeep_system.builder_turns SET kind = 'revert' WHERE session_id = $1 AND seq = 2`, id); err != nil {
		t.Fatal(err)
	}
	// A turn that produced no commit is not a tip.
	e.turn(t, id, 3, "failed")

	tips, err := githubsync.NewPGTurnSource(e.st).TurnTips(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	want := []githubsync.Tip{{Seq: 0, SHA: "t0"}, {Seq: 1, SHA: "t1", Kind: "chat"}, {Seq: 2, SHA: "t2", Kind: "revert"}}
	if fmt.Sprint(tips) != fmt.Sprint(want) {
		t.Errorf("tips = %v, want %v", tips, want)
	}
}
