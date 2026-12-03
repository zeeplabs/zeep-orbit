package githubsync

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

// ---- fakes ----

type fakeCommit struct {
	sha     string
	parent  string
	message string
	files   map[string]string // path -> content, the whole tree of the commit
	// placeholder marks the "Initialize repository" commit of an empty repository.
	placeholder bool
}

// fakeRemote is an in-memory GitHub: branches point at commits and every
// push is recorded in order.
type fakeRemote struct {
	branches map[string]string
	commits  map[string]*fakeCommit
	n        int

	pushes       []string // "<branch>:<sha>" for every commit created
	incremental  int
	commitTrees  int
	refCreations int
	repoMissing  bool

	// emptyRepo makes a first CommitTree create the placeholder commit first, like
	// the real writer does on an empty repository; dieAfterPlaceholder then makes
	// that call fail right after it (the placeholder stays on main).
	emptyRepo           bool
	dieAfterPlaceholder bool
}

func newFakeRemote() *fakeRemote {
	return &fakeRemote{branches: map[string]string{}, commits: map[string]*fakeCommit{}}
}

func (r *fakeRemote) newSHA() string {
	r.n++
	return fmt.Sprintf("remote%03d", r.n)
}

func (r *fakeRemote) BranchHead(_ context.Context, _, _, branch string) (RemoteCommit, error) {
	sha, ok := r.branches[branch]
	if !ok {
		return RemoteCommit{}, nil
	}
	c := r.commits[sha]
	return RemoteCommit{Exists: true, SHA: sha, Message: c.message, Placeholder: c.placeholder}, nil
}

func (r *fakeRemote) RepoExists(context.Context, string, string) (bool, error) {
	return !r.repoMissing, nil
}

func (r *fakeRemote) CommitIncremental(_ context.Context, _, _, branch string, changes github.ChangeSet, message, localSHA, expectedHead string) (string, error) {
	if r.branches[branch] != expectedHead {
		return "", github.ErrRemoteMoved
	}
	base := r.commits[expectedHead]
	files := map[string]string{}
	for p, c := range base.files {
		files[p] = c
	}
	for _, f := range changes.Upserts {
		files[f.Path] = string(f.Content)
	}
	for _, p := range changes.Deleted {
		delete(files, p)
	}
	r.incremental++
	sha := r.newSHA()
	r.commits[sha] = &fakeCommit{sha: sha, parent: expectedHead, message: withTrailer(message, localSHA), files: files}
	r.branches[branch] = sha
	r.pushes = append(r.pushes, branch+":"+sha)
	return sha, nil
}

func (r *fakeRemote) CommitTree(_ context.Context, _, _, branch string, files []github.TreeFile, message, expectedParent string) (string, error) {
	head, exists := r.branches[branch]
	if exists != (expectedParent != "") || (exists && head != expectedParent) {
		return "", github.ErrRemoteMoved
	}
	if !exists && r.emptyRepo {
		// The real writer: the empty repository refuses blobs, so it first makes
		// the placeholder commit and builds the real one on top of it.
		ph := r.newSHA()
		r.commits[ph] = &fakeCommit{sha: ph, message: "Initialize repository", files: map[string]string{".orbit-init": "initialized\n"}, placeholder: true}
		r.branches[branch] = ph
		r.pushes = append(r.pushes, branch+":"+ph)
		if r.dieAfterPlaceholder {
			r.dieAfterPlaceholder = false
			return "", errors.New("github: unexpected response status 502")
		}
		expectedParent = ph
	}
	tree := map[string]string{}
	for _, f := range files {
		tree[f.Path] = string(f.Content)
	}
	r.commitTrees++
	sha := r.newSHA()
	r.commits[sha] = &fakeCommit{sha: sha, parent: expectedParent, message: message, files: tree}
	r.branches[branch] = sha
	r.pushes = append(r.pushes, branch+":"+sha)
	return sha, nil
}

func (r *fakeRemote) FastForwardRef(_ context.Context, _, _, branch, sha, expectedCurrent string) error {
	if _, exists := r.branches[branch]; exists || expectedCurrent != "" {
		return github.ErrRemoteMoved
	}
	r.refCreations++
	r.branches[branch] = sha
	return nil
}

type fakeStore struct {
	repo       Repo
	records    []CommitRecord
	advances   []string
	archived   bool
	failRecord int // number of RecordCommit calls to fail before succeeding

	global *time.Time // installation-wide backoff; share the pointer between stores to share it
}

func (s *fakeStore) SessionArchived(context.Context, string) (bool, error) { return s.archived, nil }

func (s *fakeStore) GetRepo(context.Context, string) (Repo, error) { return s.repo, nil }

func (s *fakeStore) RecordCommit(_ context.Context, _ string, seq int, local, remote string) error {
	if s.failRecord > 0 {
		s.failRecord--
		return errors.New("db down")
	}
	s.records = append(s.records, CommitRecord{TurnSeq: seq, LocalSHA: local, RemoteSHA: remote})
	s.repo.SyncedSHA, s.repo.RemoteSHA = local, remote
	return nil
}

func (s *fakeStore) AdvanceSynced(_ context.Context, _ string, local string) error {
	s.advances = append(s.advances, local)
	s.repo.SyncedSHA = local
	return nil
}

func (s *fakeStore) SetState(_ context.Context, _ string, state, reason string) error {
	if !validState(state) || !validReason(reason) {
		return ErrInvalidArgument
	}
	s.repo.State, s.repo.Reason = state, reason
	return nil
}

func (s *fakeStore) SetStateIfActive(ctx context.Context, id, state, reason string) error {
	if s.repo.State != StatePending && s.repo.State != StateSynced {
		return ErrStateChanged
	}
	return s.SetState(ctx, id, state, reason)
}

func (s *fakeStore) BumpAttempt(_ context.Context, _ string, reason string, next time.Time) (int, error) {
	if !validReason(reason) {
		return 0, ErrInvalidArgument
	}
	if s.repo.State != StatePending && s.repo.State != StateSynced {
		return 0, ErrStateChanged
	}
	s.repo.State, s.repo.Reason = StatePending, reason
	s.repo.Attempts++
	s.repo.NextAttemptAt = next
	return s.repo.Attempts, nil
}

func (s *fakeStore) Defer(_ context.Context, _ string, reason string, next time.Time) error {
	if !validReason(reason) {
		return ErrInvalidArgument
	}
	if s.repo.State != StatePending && s.repo.State != StateSynced {
		return ErrStateChanged
	}
	s.repo.State, s.repo.Reason, s.repo.NextAttemptAt = StatePending, reason, next
	return nil
}

func (s *fakeStore) ResetAttempts(context.Context, string) error {
	s.repo.Attempts = 0
	return nil
}

func (s *fakeStore) SetGlobalBackoff(_ context.Context, until time.Time) error {
	if s.global == nil {
		s.global = new(time.Time)
	}
	if until.After(*s.global) {
		*s.global = until
	}
	return nil
}

func (s *fakeStore) GlobalBackoffUntil(context.Context) (time.Time, error) {
	if s.global == nil {
		return time.Time{}, nil
	}
	return *s.global, nil
}

type fakeTurns struct {
	tips  []Tip
	trees map[string][]github.TreeFile
}

func (f *fakeTurns) TurnTips(context.Context, string) ([]Tip, error) { return f.tips, nil }

func (f *fakeTurns) ReadTree(_ context.Context, _, sha string) ([]github.TreeFile, error) {
	t, ok := f.trees[sha]
	if !ok {
		return nil, fmt.Errorf("no tree for %s", sha)
	}
	return t, nil
}

// ---- helpers ----

type fileSet map[string]string

func tree(fs fileSet) []github.TreeFile {
	var out []github.TreeFile
	for p, c := range fs {
		out = append(out, github.TreeFile{Path: p, Content: []byte(c)})
	}
	return out
}

// history builds turns whose trees are given in order; turn i has sha "local<i>".
func history(trees ...fileSet) *fakeTurns {
	f := &fakeTurns{trees: map[string][]github.TreeFile{}}
	for i, fs := range trees {
		sha := fmt.Sprintf("local%d", i)
		kind := "chat"
		if i == 0 {
			kind = ""
		}
		f.tips = append(f.tips, Tip{Seq: i, SHA: sha, Kind: kind})
		f.trees[sha] = tree(fs)
	}
	return f
}

func newEngine(turns *fakeTurns, st *fakeStore, gh *fakeRemote) *Engine {
	return NewEngine(st, turns, turns, gh)
}

func freshStore() *fakeStore {
	return &fakeStore{repo: Repo{SessionID: "s1", Owner: "org", Name: "proj", State: StatePending}}
}

func mustMirror(t *testing.T, e *Engine) MirrorResult {
	t.Helper()
	res, err := e.MirrorSession(context.Background(), "s1")
	if err != nil {
		t.Fatalf("MirrorSession: %v", err)
	}
	return res
}

func recordedSeqs(st *fakeStore) []int {
	var out []int
	for _, r := range st.records {
		out = append(out, r.TurnSeq)
	}
	return out
}

// ---- tests ----

func TestMirrorThreeTurnsInOrderAndNoOpTurn(t *testing.T) {
	turns := history(
		fileSet{"a.txt": "1"},
		fileSet{"a.txt": "1", "b.txt": "x"},
		fileSet{"a.txt": "1", "b.txt": "x", "node_modules/p/i.js": "dep"}, // only an excluded path: no-op
		fileSet{"a.txt": "2", "b.txt": "x"},
		fileSet{"a.txt": "2"},
	)
	st, gh := freshStore(), newFakeRemote()
	e := newEngine(turns, st, gh)

	// Mirror turn 0 first, so what follows is a plain run of turns.
	first := newEngine(&fakeTurns{tips: turns.tips[:1], trees: turns.trees}, st, gh)
	mustMirror(t, first)
	before := gh.incremental

	res := mustMirror(t, e)
	if res.Pushed != 3 || res.Advanced != 1 {
		t.Fatalf("result = %+v, want 3 pushed and 1 advanced", res)
	}
	if got := gh.incremental - before; got != 3 {
		t.Fatalf("incremental commits = %d, want 3", got)
	}
	if got, want := recordedSeqs(st), []int{0, 1, 3, 4}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("recorded turns = %v, want %v", got, want)
	}
	if len(st.advances) != 1 || st.advances[0] != "local2" {
		t.Fatalf("advances = %v, want [local2]", st.advances)
	}
	// Chain: each commit's parent is the previous one, and the final tree is the last turn's.
	head := gh.commits[gh.branches[BranchWork]]
	if len(head.files) != 1 || head.files["a.txt"] != "2" {
		t.Fatalf("final remote tree = %v", head.files)
	}
	if head.parent != st.records[2].RemoteSHA || gh.commits[head.parent].parent != st.records[1].RemoteSHA {
		t.Fatalf("commits are not chained in turn order")
	}
	if st.repo.SyncedSHA != "local4" || st.repo.RemoteSHA != head.sha {
		t.Fatalf("pointers = %q/%q", st.repo.SyncedSHA, st.repo.RemoteSHA)
	}
	if _, ok := head.files["node_modules/p/i.js"]; ok {
		t.Fatal("an excluded path reached the remote")
	}
}

func TestMirrorBackfillsTwelveHistoricalTurns(t *testing.T) {
	var trees []fileSet
	for i := 0; i < 12; i++ {
		fs := fileSet{}
		for j := 0; j <= i; j++ {
			fs[fmt.Sprintf("f%d.txt", j)] = "c"
		}
		trees = append(trees, fs)
	}
	turns := history(trees...)
	st, gh := freshStore(), newFakeRemote()

	res := mustMirror(t, newEngine(turns, st, gh))
	if res.Pushed != 12 || len(st.records) != 12 {
		t.Fatalf("pushed %d, recorded %d, want 12", res.Pushed, len(st.records))
	}
	for i, r := range st.records {
		if r.TurnSeq != i || r.LocalSHA != fmt.Sprintf("local%d", i) {
			t.Fatalf("record %d = %+v, out of order", i, r)
		}
	}
	// 1 initial commit through CommitTree + 11 incremental on top of it.
	if gh.commitTrees != 1 || gh.incremental != 11 {
		t.Fatalf("commitTrees=%d incremental=%d, want 1 and 11", gh.commitTrees, gh.incremental)
	}
	// Walking back from orbit/work visits 12 commits.
	n := 0
	for sha := gh.branches[BranchWork]; sha != ""; sha = gh.commits[sha].parent {
		n++
	}
	if n != 12 {
		t.Fatalf("history length = %d, want 12", n)
	}
}

func TestMirrorTurnZeroIsInitialCommitOfMainAndWorkStartsThere(t *testing.T) {
	turns := history(fileSet{"README.md": "hi", ".env": "SECRET=1"})
	st, gh := freshStore(), newFakeRemote()

	res := mustMirror(t, newEngine(turns, st, gh))
	if res.Pushed != 1 {
		t.Fatalf("result = %+v", res)
	}
	mainSHA, workSHA := gh.branches[BranchMain], gh.branches[BranchWork]
	if mainSHA == "" || mainSHA != workSHA {
		t.Fatalf("main=%q work=%q, want the same commit", mainSHA, workSHA)
	}
	c := gh.commits[mainSHA]
	if c.parent != "" || len(c.files) != 1 || c.files["README.md"] != "hi" {
		t.Fatalf("initial commit = %+v (an env file must not leave)", c)
	}
	if trailerOf(c.message) != "local0" {
		t.Fatalf("initial commit has no trailer: %q", c.message)
	}
	if len(st.records) != 1 || st.records[0].RemoteSHA != mainSHA || st.repo.RemoteSHA != mainSHA {
		t.Fatalf("records = %+v", st.records)
	}
}

func TestMirrorTurnZeroCrashBeforeRecordDoesNotCommitAgain(t *testing.T) {
	turns := history(fileSet{"a": "1"}, fileSet{"a": "2"})
	st, gh := freshStore(), newFakeRemote()
	st.failRecord = 1

	if _, err := newEngine(turns, st, gh).MirrorSession(context.Background(), "s1"); err == nil {
		t.Fatal("want the record error")
	}
	if gh.commitTrees != 1 || gh.branches[BranchWork] == "" {
		t.Fatalf("setup: commitTrees=%d work=%q", gh.commitTrees, gh.branches[BranchWork])
	}

	res := mustMirror(t, newEngine(turns, st, gh))
	if gh.commitTrees != 1 {
		t.Fatalf("turn 0 committed again (%d CommitTree calls)", gh.commitTrees)
	}
	if res.Recovered != 1 || res.Pushed != 1 {
		t.Fatalf("result = %+v, want turn 0 recovered and turn 1 pushed", res)
	}
	if got := recordedSeqs(st); fmt.Sprint(got) != "[0 1]" {
		t.Fatalf("recorded = %v", got)
	}
}

func TestMirrorCrashAfterGitHubCommitRecordsFromTrailer(t *testing.T) {
	turns := history(fileSet{"a": "1"}, fileSet{"a": "2"}, fileSet{"a": "3"})
	st, gh := freshStore(), newFakeRemote()
	mustMirror(t, newEngine(&fakeTurns{tips: turns.tips[:1], trees: turns.trees}, st, gh))

	// Turn 1 reaches GitHub, the record fails.
	st.failRecord = 1
	if _, err := newEngine(&fakeTurns{tips: turns.tips[:2], trees: turns.trees}, st, gh).MirrorSession(context.Background(), "s1"); err == nil {
		t.Fatal("want the record error")
	}
	pushedBefore := gh.incremental
	crashed := gh.branches[BranchWork]
	if st.repo.SyncedSHA != "local0" {
		t.Fatalf("synced moved despite the failed record: %q", st.repo.SyncedSHA)
	}

	// Next run: turn 1 is found by its trailer and recorded, only turn 2 is pushed.
	res := mustMirror(t, newEngine(turns, st, gh))
	if res.Recovered != 1 || res.Pushed != 1 {
		t.Fatalf("result = %+v", res)
	}
	if gh.incremental != pushedBefore+1 {
		t.Fatalf("incremental = %d, want %d (turn 1 must not be pushed twice)", gh.incremental, pushedBefore+1)
	}
	if st.records[1].TurnSeq != 1 || st.records[1].RemoteSHA != crashed {
		t.Fatalf("turn 1 record = %+v, want remote %s", st.records[1], crashed)
	}
	if gh.commits[gh.branches[BranchWork]].parent != crashed {
		t.Fatal("turn 2 is not on top of the recovered commit")
	}
}

func TestMirrorRevertIsMirroredLikeAnyTurn(t *testing.T) {
	turns := history(
		fileSet{"a": "1"},
		fileSet{"a": "2", "b": "new"},
		fileSet{"a": "1"}, // revert to turn 0
	)
	turns.tips[2].Kind = "revert"
	st, gh := freshStore(), newFakeRemote()

	res := mustMirror(t, newEngine(turns, st, gh))
	if res.Pushed != 3 {
		t.Fatalf("result = %+v", res)
	}
	head := gh.commits[gh.branches[BranchWork]]
	if len(head.files) != 1 || head.files["a"] != "1" {
		t.Fatalf("remote tree after revert = %v", head.files)
	}
	if !strings.HasPrefix(head.message, "Orbit AI Builder: revert (turn 2)") || trailerOf(head.message) != "local2" {
		t.Fatalf("revert commit message = %q", head.message)
	}
}

func TestMirrorNothingToDo(t *testing.T) {
	turns := history(fileSet{"a": "1"})
	st, gh := freshStore(), newFakeRemote()
	mustMirror(t, newEngine(turns, st, gh))
	n := len(gh.pushes)

	res := mustMirror(t, newEngine(turns, st, gh))
	if res != (MirrorResult{}) || len(gh.pushes) != n {
		t.Fatalf("second pass did something: %+v", res)
	}
}

func TestMirrorRemoteMovedWritesNothing(t *testing.T) {
	turns := history(fileSet{"a": "1"}, fileSet{"a": "2"})
	st, gh := freshStore(), newFakeRemote()
	mustMirror(t, newEngine(&fakeTurns{tips: turns.tips[:1], trees: turns.trees}, st, gh))

	// Someone pushes to orbit/work.
	foreign := gh.newSHA()
	gh.commits[foreign] = &fakeCommit{sha: foreign, parent: gh.branches[BranchWork], message: "hand edit", files: map[string]string{"a": "x"}}
	gh.branches[BranchWork] = foreign
	before := len(gh.pushes)

	_, err := newEngine(turns, st, gh).MirrorSession(context.Background(), "s1")
	if !errors.Is(err, github.ErrRemoteMoved) {
		t.Fatalf("err = %v, want ErrRemoteMoved", err)
	}
	if len(gh.pushes) != before || len(st.records) != 1 {
		t.Fatal("something was pushed or recorded after the divergence")
	}
}

func TestMirrorBootstrapRefusesNonEmptyMain(t *testing.T) {
	turns := history(fileSet{"a": "1"})
	st, gh := freshStore(), newFakeRemote()
	gh.commits["x"] = &fakeCommit{sha: "x", message: "someone's commit"}
	gh.branches[BranchMain] = "x"

	_, err := newEngine(turns, st, gh).MirrorSession(context.Background(), "s1")
	if !errors.Is(err, github.ErrRemoteMoved) || gh.commitTrees != 0 {
		t.Fatalf("err = %v, commitTrees = %d", err, gh.commitTrees)
	}
}

// A first push on an empty repository dies after the placeholder commit and
// before the real one. The next pass must finish the job on top of the
// placeholder instead of reading main as someone else's work (diverged).
func TestMirrorBootstrapResumesOnTopOfThePlaceholder(t *testing.T) {
	turns := history(fileSet{"README.md": "hi"}, fileSet{"README.md": "hi", "b.txt": "x"})
	st, gh := freshStore(), newFakeRemote()
	gh.emptyRepo, gh.dieAfterPlaceholder = true, true
	e := newEngine(turns, st, gh)

	if _, err := e.MirrorSession(context.Background(), "s1"); err == nil || errors.Is(err, github.ErrRemoteMoved) {
		t.Fatalf("first pass err = %v, want a transient failure", err)
	}
	ph := gh.branches[BranchMain]
	if ph == "" || !gh.commits[ph].placeholder || len(st.records) != 0 {
		t.Fatalf("after the failure main=%q records=%+v", ph, st.records)
	}

	res, err := e.MirrorSession(context.Background(), "s1")
	if err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if res.Pushed != 2 {
		t.Fatalf("result = %+v", res)
	}
	mainSHA := gh.branches[BranchMain]
	c := gh.commits[mainSHA]
	if c.parent != ph || c.files["README.md"] != "hi" || trailerOf(c.message) != "local0" {
		t.Fatalf("initial commit = %+v, want the template on top of the placeholder %s", c, ph)
	}
	if gh.branches[BranchWork] == "" || len(st.records) != 2 {
		t.Fatalf("work=%q records=%+v", gh.branches[BranchWork], st.records)
	}
}

// Only the writer's placeholder is resumed over: any other commit on main stays
// a divergence, even one with the same message.
func TestMirrorBootstrapDoesNotTreatAForeignCommitAsThePlaceholder(t *testing.T) {
	turns := history(fileSet{"a": "1"})
	st, gh := freshStore(), newFakeRemote()
	gh.commits["x"] = &fakeCommit{sha: "x", message: "Initialize repository", files: map[string]string{"README.md": "mine"}}
	gh.branches[BranchMain] = "x"

	_, err := newEngine(turns, st, gh).MirrorSession(context.Background(), "s1")
	if !errors.Is(err, github.ErrRemoteMoved) || gh.commitTrees != 0 {
		t.Fatalf("err = %v, commitTrees = %d", err, gh.commitTrees)
	}
}

func TestMirrorRepositoryGone(t *testing.T) {
	turns := history(fileSet{"a": "1"}, fileSet{"a": "2"})
	st, gh := freshStore(), newFakeRemote()
	mustMirror(t, newEngine(&fakeTurns{tips: turns.tips[:1], trees: turns.trees}, st, gh))
	delete(gh.branches, BranchWork)
	gh.repoMissing = true

	_, err := newEngine(turns, st, gh).MirrorSession(context.Background(), "s1")
	if !errors.Is(err, github.ErrRepoNotFound) {
		t.Fatalf("err = %v, want ErrRepoNotFound", err)
	}
}

func TestMirrorTreeOverLimitKeepsTypedError(t *testing.T) {
	big := make([]github.TreeFile, 0, 1)
	big = append(big, github.TreeFile{Path: "big.bin", Content: make([]byte, MaxTreeFileBytes+1)})
	turns := &fakeTurns{
		tips:  []Tip{{Seq: 0, SHA: "local0"}},
		trees: map[string][]github.TreeFile{"local0": big},
	}
	st, gh := freshStore(), newFakeRemote()

	_, err := newEngine(turns, st, gh).MirrorSession(context.Background(), "s1")
	var tl *TreeLimitError
	if !errors.As(err, &tl) {
		t.Fatalf("err = %v, want *TreeLimitError", err)
	}
	if len(gh.pushes) != 0 {
		t.Fatal("pushed an over-limit tree")
	}
}

func TestMirrorUnknownSyncedSHA(t *testing.T) {
	turns := history(fileSet{"a": "1"})
	st, gh := freshStore(), newFakeRemote()
	st.repo.SyncedSHA, st.repo.RemoteSHA = "ghost", "remote999"

	_, err := newEngine(turns, st, gh).MirrorSession(context.Background(), "s1")
	if !errors.Is(err, ErrUnknownTip) {
		t.Fatalf("err = %v, want ErrUnknownTip", err)
	}
}

func TestDedupTipsAndTrailer(t *testing.T) {
	got := dedupTips([]Tip{{Seq: 0, SHA: "a"}, {Seq: 1, SHA: "a"}, {Seq: 2, SHA: ""}, {Seq: 3, SHA: "b"}})
	if len(got) != 2 || got[0].SHA != "a" || got[1].SHA != "b" {
		t.Fatalf("dedupTips = %+v", got)
	}
	if trailerOf("subject\n\nOrbit-Commit: abc\r\n") != "abc" || trailerOf("no trailer") != "" {
		t.Fatal("trailerOf misparses")
	}
}
