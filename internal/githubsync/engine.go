package githubsync

// engine.go — mirrors one builder session to its GitHub repository (ai-builder-
// github-sync design sections 3.2, 3.4 and 3.5): one commit per turn tip, in
// order, on the branch orbit/work. The first tip (turn 0, the template) becomes
// the initial commit of main and orbit/work starts at it.
//
// The engine holds no state and takes no lock: the caller owns the session's
// advisory lock (PGStore.TryLock) for the whole call, and everything the engine
// needs to resume lives in builder_repos (synced_sha, remote_sha) and on the
// remote (the Orbit-Commit trailer). It depends on four small interfaces so the
// tests run on fakes.
//
// MirrorSession returns errors from the store, the tree reader and the writer
// wrapped with %w and otherwise untouched; Sync (sync.go) classifies them
// (backoff, failed, diverged) and applies the failure model.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

// Branches of the mirror. orbit/work receives every mirrored turn; main only
// moves on publish (fast-forward) and holds the template as its first commit.
const (
	BranchMain = "main"
	BranchWork = "orbit/work"
)

// commitTrailer is the trailer key CommitIncremental appends to a commit
// message. The engine writes and reads it too (turn 0 goes through CommitTree,
// which adds nothing), so a crash between GitHub and Postgres is recoverable.
const commitTrailer = "Orbit-Commit"

// ErrLocalRead: the engine could not read a turn's tree from the builder (the
// sandbox archive failed or could not be read). Not GitHub's fault: Sync keeps
// the transient backoff but stores internal_error as the reason.
var ErrLocalRead = errors.New("githubsync: could not read the turn tree from the builder")

// ErrUnsafeArchivePath: a turn's archive holds a path that could leave the
// tree. Retrying cannot fix it: Sync fails the repository with internal_error.
var ErrUnsafeArchivePath = errors.New("githubsync: unsafe path in the archive")

// ErrUnknownTip: builder_repos.synced_sha is not one of the session's turn tips,
// so the engine cannot tell which turns are left to mirror. It never guesses.
var ErrUnknownTip = errors.New("githubsync: synced sha is not a turn tip of the session")

// Turn kinds the engine words differently in the commit message. They are the
// builder_turns.kind values.
const kindRevert = "revert"

// Tip is the resulting commit of one turn, local sha. Seq 0 is the initial
// template tree (it has no builder_turns row).
type Tip struct {
	Seq  int
	SHA  string
	Kind string // builder_turns.kind ("chat", "revert"); empty for turn 0
}

// Store is the sync state the engine reads and writes. PGStore implements it.
type Store interface {
	GetRepo(ctx context.Context, sessionID string) (Repo, error)
	RecordCommit(ctx context.Context, sessionID string, turnSeq int, localSHA, remoteSHA string) error
	AdvanceSynced(ctx context.Context, sessionID, localSHA string) error
	// SessionArchived: an archived session is never mirrored (Sync skips it).
	SessionArchived(ctx context.Context, sessionID string) (bool, error)

	// Failure model (sync.go). Reasons are fixed codes; see store.go.
	SetState(ctx context.Context, sessionID, state, reason string) error
	// SetStateIfActive, BumpAttempt and Defer write a pass's outcome only while
	// the row is still pending or synced (ErrStateChanged otherwise); Sync treats
	// that as "someone else decided" and leaves the row as it is.
	SetStateIfActive(ctx context.Context, sessionID, state, reason string) error
	BumpAttempt(ctx context.Context, sessionID, reason string, nextAttemptAt time.Time) (int, error)
	Defer(ctx context.Context, sessionID, reason string, nextAttemptAt time.Time) error
	ResetAttempts(ctx context.Context, sessionID string) error
	SetGlobalBackoff(ctx context.Context, until time.Time) error
	GlobalBackoffUntil(ctx context.Context) (time.Time, error)
}

var _ Store = (*PGStore)(nil)

// TurnSource lists the turn tips of a session in turn order. It returns ALL
// tips, oldest first, with consecutive duplicates allowed (the engine drops
// them): the engine finds where synced_sha sits and mirrors what follows.
type TurnSource interface {
	TurnTips(ctx context.Context, sessionID string) ([]Tip, error)
}

// TreeReader reads the full tree of a local commit (the builder archive). The
// engine applies TreeExcluded and the size limits itself, through Diff.
type TreeReader interface {
	ReadTree(ctx context.Context, sessionID, sha string) ([]github.TreeFile, error)
}

// RemoteCommit is what the engine needs to know about the head of a branch.
type RemoteCommit struct {
	Exists  bool
	SHA     string
	Message string
	// Placeholder: the commit is the "Initialize repository" commit the writer
	// makes on an empty repository (no parent, one file, .orbit-init). Only the
	// real writer sets it, and only when the message matches; a first push that
	// died between that commit and the real one is resumed on top of it.
	Placeholder bool
}

// Writer is the part of the GitHub client the engine uses. BranchHead is not in
// internal/github yet: it reads a ref and the message of the commit it points
// to (see the T8 report). The rest are the existing writer methods.
type Writer interface {
	BranchHead(ctx context.Context, owner, repo, branch string) (RemoteCommit, error)
	RepoExists(ctx context.Context, owner, repo string) (bool, error)
	CommitIncremental(ctx context.Context, owner, repo, branch string, changes github.ChangeSet, message, localSHA, expectedHead string) (string, error)
	CommitTree(ctx context.Context, owner, repo, branch string, files []github.TreeFile, message, expectedParent string) (string, error)
	FastForwardRef(ctx context.Context, owner, repo, branch, sha, expectedCurrent string) error
}

// MirrorResult counts what one pass did.
type MirrorResult struct {
	Pushed    int // commits created on GitHub
	Recovered int // turns already on GitHub (trailer found), only recorded
	Advanced  int // turns with an empty change set, only synced_sha moved

	// TurnSeq is the turn the pass was working on when it ended: the last one
	// mirrored after a success, the one that failed after an error. HasTurn is
	// false when the pass reached no turn (nothing to do, or an earlier error),
	// so TurnSeq 0 (the template) is not confused with "none".
	TurnSeq int
	HasTurn bool
}

// Engine mirrors sessions. It is safe for concurrent use: it has no state.
type Engine struct {
	store Store
	tips  TurnSource
	trees TreeReader
	gh    Writer

	now     func() time.Time
	backoff func(attempt int) time.Duration
	logf    func(format string, args ...any)
}

// NewEngine returns an engine over its four dependencies.
func NewEngine(store Store, tips TurnSource, trees TreeReader, gh Writer) *Engine {
	return &Engine{store: store, tips: tips, trees: trees, gh: gh,
		now: time.Now, backoff: DefaultBackoff, logf: defaultLogf}
}

// MirrorSession mirrors every turn tip after repo.synced_sha, in order, and
// stops at the first error. Whatever was recorded before the error stays
// recorded, so the next pass resumes from there. The caller holds the session
// lock. A session without a builder_repos row yields ErrNotFound.
func (e *Engine) MirrorSession(ctx context.Context, sessionID string) (MirrorResult, error) {
	var res MirrorResult
	repo, err := e.store.GetRepo(ctx, sessionID)
	if err != nil {
		return res, err
	}
	tips, err := e.tips.TurnTips(ctx, sessionID)
	if err != nil {
		return res, fmt.Errorf("githubsync: list turn tips: %w", err)
	}
	tips = dedupTips(tips)

	// start is the first tip still to mirror. With nothing synced that is turn
	// 0 (bootstrap); otherwise the tip right after synced_sha, whose tree is
	// the diff base.
	start := 0
	var prev []github.TreeFile
	if repo.SyncedSHA != "" {
		idx := tipIndex(tips, repo.SyncedSHA)
		if idx < 0 {
			return res, fmt.Errorf("%w: %s", ErrUnknownTip, repo.SyncedSHA)
		}
		start = idx + 1
		if start < len(tips) {
			prev, err = e.trees.ReadTree(ctx, sessionID, repo.SyncedSHA)
			if err != nil {
				return res, readTreeError(repo.SyncedSHA, err)
			}
		}
	}

	remote := repo.RemoteSHA
	for i := start; i < len(tips); i++ {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		t := tips[i]
		res.TurnSeq, res.HasTurn = t.Seq, true
		next, err := e.trees.ReadTree(ctx, sessionID, t.SHA)
		if err != nil {
			return res, readTreeError(t.SHA, err)
		}
		if i == 0 {
			remote, err = e.bootstrap(ctx, repo, t, next, &res)
		} else {
			remote, err = e.mirrorTurn(ctx, repo, t, prev, next, remote, &res)
		}
		if err != nil {
			return res, err
		}
		prev = next
	}
	return res, nil
}

// readTreeError wraps an error of the tree reader. A typed limit or unsafe path
// error keeps its own meaning; anything else is a local read failure.
func readTreeError(sha string, err error) error {
	var tl *TreeLimitError
	if errors.As(err, &tl) || errors.Is(err, ErrUnsafeArchivePath) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("githubsync: read tree %s: %w", sha, err)
	}
	return fmt.Errorf("githubsync: read tree %s: %w: %w", sha, ErrLocalRead, err)
}

// bootstrap mirrors turn 0: the template tree becomes the initial commit of
// main (CommitTree handles the empty repository), and orbit/work is created at
// the same commit. Every step is re-entrant: a rerun after a crash finds main
// with this tip's trailer and only finishes what is missing.
func (e *Engine) bootstrap(ctx context.Context, repo Repo, t Tip, tree []github.TreeFile, res *MirrorResult) (string, error) {
	if _, err := Diff(nil, tree); err != nil { // enforces the size limits
		return "", fmt.Errorf("githubsync: turn %d: %w", t.Seq, err)
	}
	files := mirrored(tree)

	mainHead, err := e.gh.BranchHead(ctx, repo.Owner, repo.Name, BranchMain)
	if err != nil {
		return "", fmt.Errorf("githubsync: read %s: %w", BranchMain, err)
	}
	var sha string
	recovered := false
	switch {
	case !mainHead.Exists:
		sha, err = e.gh.CommitTree(ctx, repo.Owner, repo.Name, BranchMain, files,
			withTrailer(commitMessage(t), t.SHA), "")
		if err != nil {
			return "", fmt.Errorf("githubsync: initial commit of %s: %w", BranchMain, err)
		}
	case trailerOf(mainHead.Message) == t.SHA:
		sha, recovered = mainHead.SHA, true
	case mainHead.Placeholder:
		// A first push that died after the placeholder commit and before the
		// real one: build the template commit on top of the placeholder. The
		// writer checks the head is the expected parent and never forces.
		sha, err = e.gh.CommitTree(ctx, repo.Owner, repo.Name, BranchMain, files,
			withTrailer(commitMessage(t), t.SHA), mainHead.SHA)
		if err != nil {
			return "", fmt.Errorf("githubsync: initial commit of %s over the placeholder: %w", BranchMain, err)
		}
	default:
		return "", fmt.Errorf("githubsync: %s already has commits: %w", BranchMain, github.ErrRemoteMoved)
	}

	work, err := e.gh.BranchHead(ctx, repo.Owner, repo.Name, BranchWork)
	if err != nil {
		return "", fmt.Errorf("githubsync: read %s: %w", BranchWork, err)
	}
	switch {
	case !work.Exists:
		if err := e.gh.FastForwardRef(ctx, repo.Owner, repo.Name, BranchWork, sha, ""); err != nil {
			return "", fmt.Errorf("githubsync: create %s: %w", BranchWork, err)
		}
	case !strings.EqualFold(work.SHA, sha):
		return "", fmt.Errorf("githubsync: %s is not at the initial commit: %w", BranchWork, github.ErrRemoteMoved)
	}

	if err := e.store.RecordCommit(ctx, repo.SessionID, t.Seq, t.SHA, sha); err != nil {
		return "", err
	}
	if recovered {
		res.Recovered++
	} else {
		res.Pushed++
	}
	return sha, nil
}

// mirrorTurn mirrors one turn after the first: diff, check the remote, push,
// record. remote is the last remote sha the store knows for orbit/work.
func (e *Engine) mirrorTurn(ctx context.Context, repo Repo, t Tip, prev, next []github.TreeFile, remote string, res *MirrorResult) (string, error) {
	cs, err := Diff(prev, next)
	if err != nil {
		return "", fmt.Errorf("githubsync: turn %d: %w", t.Seq, err)
	}
	if cs.Empty() {
		// The turn only touched excluded files: nothing to push, and the
		// remote is not consulted (GHS-04.2).
		if err := e.store.AdvanceSynced(ctx, repo.SessionID, t.SHA); err != nil {
			return "", err
		}
		res.Advanced++
		return remote, nil
	}

	head, err := e.gh.BranchHead(ctx, repo.Owner, repo.Name, BranchWork)
	if err != nil {
		return "", fmt.Errorf("githubsync: read %s: %w", BranchWork, err)
	}
	if !head.Exists {
		// A missing ref answers the same for a deleted branch and a deleted
		// repository: tell them apart, as the writer does.
		found, err := e.gh.RepoExists(ctx, repo.Owner, repo.Name)
		if err != nil {
			return "", fmt.Errorf("githubsync: check repository: %w", err)
		}
		if !found {
			return "", fmt.Errorf("githubsync: %s/%s: %w", repo.Owner, repo.Name, github.ErrRepoNotFound)
		}
		return "", fmt.Errorf("githubsync: %s is gone: %w", BranchWork, github.ErrRemoteMoved)
	}
	if !strings.EqualFold(head.SHA, remote) {
		// Not where Orbit left it. If the head is this very turn the push
		// happened and only the record was lost (GHS-04 crash window).
		if trailerOf(head.Message) == t.SHA {
			if err := e.store.RecordCommit(ctx, repo.SessionID, t.Seq, t.SHA, head.SHA); err != nil {
				return "", err
			}
			res.Recovered++
			return head.SHA, nil
		}
		return "", fmt.Errorf("githubsync: %s moved outside the builder: %w", BranchWork, github.ErrRemoteMoved)
	}

	sha, err := e.gh.CommitIncremental(ctx, repo.Owner, repo.Name, BranchWork,
		toChanges(cs, next), commitMessage(t), t.SHA, head.SHA)
	if err != nil {
		return "", fmt.Errorf("githubsync: push turn %d: %w", t.Seq, err)
	}
	if err := e.store.RecordCommit(ctx, repo.SessionID, t.Seq, t.SHA, sha); err != nil {
		return "", err
	}
	res.Pushed++
	return sha, nil
}

// commitMessage is the subject of the GitHub commit for a turn. It carries no
// user text: prompts and model output can hold personal data (GHS-14).
func commitMessage(t Tip) string {
	switch {
	case t.Seq == 0:
		return "Orbit AI Builder: initial template"
	case t.Kind == kindRevert:
		return fmt.Sprintf("Orbit AI Builder: revert (turn %d)", t.Seq)
	default:
		return fmt.Sprintf("Orbit AI Builder: turn %d", t.Seq)
	}
}

func withTrailer(message, localSHA string) string {
	return message + "\n\n" + commitTrailer + ": " + localSHA
}

// trailerOf returns the Orbit-Commit value of a commit message (the last one),
// or "" when there is none.
func trailerOf(message string) string {
	prefix := commitTrailer + ": "
	out := ""
	for _, line := range strings.Split(message, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), prefix); ok {
			out = strings.TrimSpace(v)
		}
	}
	return out
}

// toChanges turns a diff into the writer's change set, taking the content of
// added and modified files from next.
func toChanges(cs ChangeSet, next []github.TreeFile) github.ChangeSet {
	byPath := make(map[string]github.TreeFile, len(next))
	for _, f := range next {
		byPath[f.Path] = f
	}
	out := github.ChangeSet{Deleted: cs.Deleted}
	for _, group := range [][]string{cs.Added, cs.Modified} {
		for _, p := range group {
			out.Upserts = append(out.Upserts, byPath[p])
		}
	}
	return out
}

// mirrored drops the files that never leave the builder.
func mirrored(tree []github.TreeFile) []github.TreeFile {
	out := make([]github.TreeFile, 0, len(tree))
	for _, f := range tree {
		if !TreeExcluded(f.Path) {
			out = append(out, f)
		}
	}
	return out
}

// dedupTips drops tips that repeat the previous one (a turn that committed
// nothing new) and tips without a sha.
func dedupTips(tips []Tip) []Tip {
	out := make([]Tip, 0, len(tips))
	for _, t := range tips {
		if t.SHA == "" || (len(out) > 0 && out[len(out)-1].SHA == t.SHA) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func tipIndex(tips []Tip, sha string) int {
	for i, t := range tips {
		if t.SHA == sha {
			return i
		}
	}
	return -1
}
