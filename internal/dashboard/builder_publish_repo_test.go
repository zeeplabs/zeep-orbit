package dashboard

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// Publish of a project with a repository record (ai-builder-github-sync T17 and
// T18). The fake GitHub models main and orbit/work; the builder returns the
// tree of each commit through bpubSandbox.bySHA.

// repoProject is a session made with the sync on: its repository exists on the
// (fake) GitHub and the row is pending, with turn 0 not mirrored yet.
type repoProject struct {
	e     *bpubEnv
	id    string
	repo  string // repository name under acme-org
	files map[string]string
	turn  int
}

func newRepoProject(t *testing.T) *repoProject {
	t.Helper()
	e := newBPubEnv(t, bpubGitHubSync())
	// With planning on (the default) a nameless project gets its repository when its
	// plan is approved (builder_repo_plan_test.go); this fixture needs it at creation.
	setPlanningMode(t, e.bhEnv, BuilderPlanningOff)
	s := e.session(t)
	row, ok := e.repoRow(t, s.ID)
	if !ok || row.state != githubsync.StatePending {
		t.Fatalf("a session made with the sync on must have a pending repository row: %+v ok=%v", row, ok)
	}
	e.sb.mu.Lock()
	e.sb.bySHA = map[string]map[string]string{}
	e.sb.mu.Unlock()
	p := &repoProject{e: e, id: s.ID, repo: row.name, files: copyFiles(e.fake.files[s.ID])}
	e.sb.mu.Lock()
	e.sb.bySHA[e.dbSession(t, s.ID).HeadSHA] = copyFiles(p.files)
	e.sb.mu.Unlock()
	return p
}

func copyFiles(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// addTurn records a finished turn that changes (or adds) the given files and
// makes it the session head, like a builder turn would.
func (p *repoProject) addTurn(t *testing.T, changes map[string]string) string {
	t.Helper()
	p.turn++
	for k, v := range changes {
		p.files[k] = v
	}
	sha := fmt.Sprintf("%040x", 9000+p.turn)
	p.e.sb.mu.Lock()
	p.e.sb.bySHA[sha] = copyFiles(p.files)
	p.e.sb.mu.Unlock()
	ctx := context.Background()
	if _, err := p.e.pool.Exec(ctx,
		`INSERT INTO zeep_system.builder_turns (session_id, seq, kind, status, commit_sha, finished_at)
		 VALUES ($1, $2, 'chat', 'completed', $3, now())`, p.id, p.turn, sha); err != nil {
		t.Fatal(err)
	}
	if _, err := p.e.pool.Exec(ctx,
		`UPDATE zeep_system.builder_sessions SET head_sha = $2, head_turn_seq = $3 WHERE id = $1`, p.id, sha, p.turn); err != nil {
		t.Fatal(err)
	}
	return sha
}

func (p *repoProject) heads(t *testing.T) (main, work string) {
	t.Helper()
	r := p.e.gh.repo(p.repo)
	if r == nil {
		t.Fatalf("no repo %q on the fake GitHub", p.repo)
	}
	p.e.gh.mu.Lock()
	defer p.e.gh.mu.Unlock()
	return r.branchHead("main"), r.branchHead("orbit/work")
}

// syncNow runs the mirror once, as the runner would, and checks it succeeded.
func (p *repoProject) syncNow(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	client, err := p.e.h.githubClient(ctx)
	if err != nil || client == nil {
		t.Fatalf("github client: %v", err)
	}
	st := githubsync.NewPGStore(p.e.pool)
	sess := p.e.dbSession(t, p.id)
	_, ref, err := p.e.h.syncInline(ctx, client, st, sess)
	if err != nil || ref != nil {
		t.Fatalf("sync: err=%v refusal=%+v", err, ref)
	}
}

func (p *repoProject) publish(t *testing.T) (BuilderPublishResult, *httpResult) {
	t.Helper()
	w := p.e.publish(t, p.e.owner, p.id, "")
	res := &httpResult{code: w.Code, body: w.Body.String()}
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		return BuilderPublishResult{}, res
	}
	return decodeJSON[BuilderPublishResult](t, w), res
}

type httpResult struct {
	code int
	body string
}

func (p *repoProject) createdRepos(t *testing.T) int { return p.e.gh.callsMatching(repoCreatePath) }

// ---- first publish ----

func TestPublishRepo_FirstPublishCreatesNoRepositoryAndMovesMainToTheWorkHead(t *testing.T) {
	p := newRepoProject(t)
	e := p.e
	reposBefore := p.createdRepos(t)

	// Mirrored turns never deploy: the service must be created after main moved.
	var mainWhenServiceCreated string
	e.render.onCreate = func() {
		e.gh.mu.Lock()
		defer e.gh.mu.Unlock()
		mainWhenServiceCreated = e.gh.repos[p.repo].branchHead("main")
	}

	res, hr := p.publish(t)
	if hr.code != http.StatusCreated {
		t.Fatalf("publish: %d %s", hr.code, hr.body)
	}
	if got := p.createdRepos(t); got != reposBefore {
		t.Errorf("publish created %d repositories, want 0", got-reposBefore)
	}
	main, work := p.heads(t)
	if main == "" || main != work || main != res.PublishedSHA {
		t.Errorf("main=%q work=%q published=%q: main must equal the work head and the published sha", main, work, res.PublishedSHA)
	}
	if mainWhenServiceCreated != main {
		t.Errorf("service created while main was %q, want %q (the service is created after main moved)", mainWhenServiceCreated, main)
	}
	if n := e.frontendAppCount(t); n != 1 {
		t.Fatalf("%d frontend apps, want exactly 1", n)
	}
	row, _ := e.repoRow(t, p.id)
	if res.FrontendApp == nil || res.FrontendApp.GithubRepoURL != row.htmlURL {
		t.Errorf("frontend app = %+v, want it linked to the project repository %s", res.FrontendApp, row.htmlURL)
	}
	if n := len(e.render.services()); n != 1 {
		t.Errorf("%d deploy services, want 1", n)
	}
	if got := e.dbSession(t, p.id).PublishedSHA; got != main {
		t.Errorf("published_sha = %q, want the remote sha of main %q", got, main)
	}
	if len(e.gh.archived) != 0 {
		t.Errorf("repositories archived by a successful publish: %v", e.gh.archived)
	}
}

func TestPublishRepo_WorkBranchBehindIsSyncedInlineThenPublished(t *testing.T) {
	p := newRepoProject(t)
	// Two turns the mirror has not seen: publish must sync them first.
	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 1\n"})
	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 2\n", "src/New.tsx": "export const N = 1\n"})

	res, hr := p.publish(t)
	if hr.code != http.StatusCreated {
		t.Fatalf("publish: %d %s", hr.code, hr.body)
	}
	main, work := p.heads(t)
	if main != work || main != res.PublishedSHA {
		t.Fatalf("main=%q work=%q published=%q", main, work, res.PublishedSHA)
	}
	tree := p.e.gh.treeOf(t, p.repo, main)
	if tree["src/Home.tsx"] != "export const Home = 2\n" || tree["src/New.tsx"] == "" {
		t.Errorf("published tree = %v, want the head of the session", tree)
	}
	if row, _ := p.e.repoRow(t, p.id); row.state != githubsync.StateSynced {
		t.Errorf("repository state = %q, want synced", row.state)
	}
}

func TestPublishRepo_MirroredTurnsNeverMoveMain(t *testing.T) {
	p := newRepoProject(t)
	p.syncNow(t)
	mainBefore, workBefore := p.heads(t)
	if mainBefore == "" || mainBefore != workBefore {
		t.Fatalf("after turn 0: main=%q work=%q, want both at the initial commit", mainBefore, workBefore)
	}
	patchMain := "PATCH /repos/acme-org/" + p.repo + "/git/refs/heads/main"
	patchesBefore := p.e.gh.callsMatching(patchMain)

	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 1\n"})
	p.syncNow(t)

	mainAfter, workAfter := p.heads(t)
	if mainAfter != mainBefore {
		t.Errorf("main moved from %q to %q by a mirrored turn", mainBefore, mainAfter)
	}
	if workAfter == workBefore {
		t.Errorf("the work branch did not move: %q", workAfter)
	}
	if got := p.e.gh.callsMatching(patchMain); got != patchesBefore {
		t.Errorf("%d writes to main while mirroring, want 0", got-patchesBefore)
	}
	if n := len(p.e.render.services()); n != 0 {
		t.Errorf("%d deploys started by a mirror, want 0", n)
	}
}

func TestPublishRepo_SyncThatCannotCatchUpIs409AndPublishesNothing(t *testing.T) {
	p := newRepoProject(t)
	p.syncNow(t)
	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 1\n"})
	mainBefore, workBefore := p.heads(t)

	p.e.gh.mu.Lock()
	p.e.gh.failBlobs = true // every blob answers 500: a transient failure
	p.e.gh.mu.Unlock()

	w := p.e.publish(t, p.e.owner, p.id, "")
	if w.Code != http.StatusConflict {
		t.Fatalf("publish: %d %s", w.Code, w.Body.String())
	}
	if got := conflictReason(t, w); got != PublishReasonSyncPending {
		t.Errorf("reason = %q, want %q", got, PublishReasonSyncPending)
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Errorf("GitHub text leaked: %s", w.Body.String())
	}
	mainAfter, workAfter := p.heads(t)
	if mainAfter != mainBefore || workAfter != workBefore {
		t.Errorf("branches moved: main %q->%q work %q->%q", mainBefore, mainAfter, workBefore, workAfter)
	}
	if n := p.e.frontendAppCount(t); n != 0 {
		t.Errorf("%d frontend apps created", n)
	}
	if s := p.e.dbSession(t, p.id); s.PublishedSHA != "" || s.FrontendAppID != nil {
		t.Errorf("session touched: %+v", s)
	}
}

func TestPublishRepo_MainMovedByAnotherIsRemoteMovedAndNothingIsOverwritten(t *testing.T) {
	p := newRepoProject(t)
	p.syncNow(t)
	// Someone pushes to main outside the builder.
	foreign := strings.Repeat("f", 40)
	p.e.gh.mu.Lock()
	p.e.gh.repos[p.repo].commits = append(p.e.gh.repos[p.repo].commits, bpubCommit{sha: foreign, message: "hand edit"})
	p.e.gh.repos[p.repo].head = foreign
	p.e.gh.mu.Unlock()
	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 1\n"})

	w := p.e.publish(t, p.e.owner, p.id, "")
	if w.Code != http.StatusConflict || conflictReason(t, w) != PublishReasonRemoteMoved {
		t.Fatalf("publish: %d %s, want 409 remote_moved", w.Code, w.Body.String())
	}
	if main, _ := p.heads(t); main != foreign {
		t.Errorf("main = %q, want the foreign commit untouched", main)
	}
	if n := p.e.frontendAppCount(t); n != 0 {
		t.Errorf("%d frontend apps created", n)
	}
	if n := len(p.e.render.services()); n != 0 {
		t.Errorf("%d deploy services created", n)
	}
	if len(p.e.gh.archived) != 0 {
		t.Errorf("the project repository was archived: %v", p.e.gh.archived)
	}
}

func TestPublishRepo_DeployFailureKeepsTheRepositoryAndItsHistory(t *testing.T) {
	p := newRepoProject(t)
	p.e.render.createEr = fmt.Errorf("render is down")

	res, hr := p.publish(t)
	if hr.code != http.StatusCreated {
		t.Fatalf("publish: %d %s", hr.code, hr.body)
	}
	main, work := p.heads(t)
	if main == "" || main != work || main != res.PublishedSHA {
		t.Errorf("main=%q work=%q published=%q: the code is published even if the deploy failed", main, work, res.PublishedSHA)
	}
	if len(p.e.gh.archived) != 0 {
		t.Errorf("the project repository was archived: %v", p.e.gh.archived)
	}
	if row, ok := p.e.repoRow(t, p.id); !ok || row.state != githubsync.StateSynced {
		t.Errorf("repository row = %+v ok=%v, want it kept and synced", row, ok)
	}
}

// ---- republish ----

func TestPublishRepo_RepublishFastForwardsMainAndCreatesNothingNew(t *testing.T) {
	p := newRepoProject(t)
	first, hr := p.publish(t)
	if hr.code != http.StatusCreated {
		t.Fatalf("first publish: %d %s", hr.code, hr.body)
	}
	reposBefore, servicesBefore := p.createdRepos(t), len(p.e.render.services())

	// A turn after the publish does not touch main.
	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 1\n"})
	p.syncNow(t)
	if main, _ := p.heads(t); main != first.PublishedSHA {
		t.Fatalf("main = %q after a turn, want it still at the published commit %q", main, first.PublishedSHA)
	}

	// Another turn that the mirror has not seen, then publish again.
	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 2\n"})
	second, hr := p.publish(t)
	if hr.code != http.StatusOK || !second.Republish {
		t.Fatalf("republish: %d %s", hr.code, hr.body)
	}
	main, work := p.heads(t)
	if main != work || main != second.PublishedSHA || main == first.PublishedSHA {
		t.Errorf("main=%q work=%q published=%q first=%q", main, work, second.PublishedSHA, first.PublishedSHA)
	}
	if tree := p.e.gh.treeOf(t, p.repo, main); tree["src/Home.tsx"] != "export const Home = 2\n" {
		t.Errorf("published tree = %v", tree)
	}
	if got := p.createdRepos(t); got != reposBefore {
		t.Errorf("republish created %d repositories", got-reposBefore)
	}
	if n := len(p.e.render.services()); n != servicesBefore {
		t.Errorf("republish created %d services (Render deploys on the push)", n-servicesBefore)
	}
	if n := p.e.frontendAppCount(t); n != 1 {
		t.Errorf("%d frontend apps, want 1", n)
	}
	if got := p.e.dbSession(t, p.id).PublishedSHA; got != main {
		t.Errorf("published_sha = %q, want %q", got, main)
	}
}

func TestPublishRepo_RepublishRefusesWhenMainMovedOutsideTheBuilder(t *testing.T) {
	p := newRepoProject(t)
	first, hr := p.publish(t)
	if hr.code != http.StatusCreated {
		t.Fatalf("first publish: %d %s", hr.code, hr.body)
	}
	foreign := strings.Repeat("e", 40)
	p.e.gh.mu.Lock()
	p.e.gh.repos[p.repo].commits = append(p.e.gh.repos[p.repo].commits, bpubCommit{sha: foreign, message: "hotfix"})
	p.e.gh.repos[p.repo].head = foreign
	p.e.gh.mu.Unlock()
	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 1\n"})

	w := p.e.publish(t, p.e.owner, p.id, "")
	if w.Code != http.StatusConflict || conflictReason(t, w) != PublishReasonRemoteMoved {
		t.Fatalf("republish: %d %s, want 409 remote_moved", w.Code, w.Body.String())
	}
	if main, _ := p.heads(t); main != foreign {
		t.Errorf("main = %q, want the foreign commit untouched", main)
	}
	if got := p.e.dbSession(t, p.id).PublishedSHA; got != first.PublishedSHA {
		t.Errorf("published_sha moved to %q", got)
	}
}

// ---- refusals ----

func TestPublishRepo_NoRepositoryAndNeverPublishedIs409WithSyncOn(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t) // no row; the sync is on afterwards
	calls := e.gh.apiCalls()

	w := e.publish(t, e.owner, s.ID, "")
	if w.Code != http.StatusConflict || conflictReason(t, w) != PublishReasonNoRepository {
		t.Fatalf("publish: %d %s, want 409 no_repository", w.Code, w.Body.String())
	}
	if e.gh.apiCalls() != calls {
		t.Errorf("GitHub was called by a refused publish")
	}
	e.assertNoSideEffectsExcept(t, s.ID, false)
}

func TestPublishRepo_SyncOffWithoutARowKeepsThePreviousFirstPublish(t *testing.T) {
	// The default (github_sync = off): no row, no app. Publish creates the
	// repository itself, as before the sync existed.
	e := newBPubEnv(t)
	s := e.session(t)
	if _, ok := e.repoRow(t, s.ID); ok {
		t.Fatal("unexpected repository row")
	}
	res := e.publishOK(t, s.ID)
	if res.Republish || res.FrontendApp == nil {
		t.Fatalf("result = %+v", res)
	}
	if got := e.gh.callsMatching(repoCreatePath); got != 1 {
		t.Errorf("%d repository creations, want 1 (the previous flow)", got)
	}
}

func TestPublishRepo_SyncOffWithARowRefusesInsteadOfPublishingAStaleMirror(t *testing.T) {
	p := newRepoProject(t)
	p.syncNow(t)
	p.addTurn(t, map[string]string{"src/Home.tsx": "export const Home = 1\n"})
	p.e.setSync(t, "off")
	mainBefore, workBefore := p.heads(t)

	w := p.e.publish(t, p.e.owner, p.id, "")
	if w.Code != http.StatusConflict || conflictReason(t, w) != PublishReasonSyncOff {
		t.Fatalf("publish: %d %s, want 409 sync_off", w.Code, w.Body.String())
	}
	mainAfter, workAfter := p.heads(t)
	if mainAfter != mainBefore || workAfter != workBefore {
		t.Errorf("a refused publish wrote to GitHub")
	}
	if n := p.e.frontendAppCount(t); n != 0 {
		t.Errorf("%d frontend apps created", n)
	}
}

func TestPublishRepo_RepositoryStatesThatCannotPublishAre409WithAFixedReason(t *testing.T) {
	cases := map[string]struct{ state, reason, want string }{
		"failed":   {githubsync.StateFailed, githubsync.ReasonPermission, PublishReasonSyncFailed},
		"diverged": {githubsync.StateDiverged, "", PublishReasonSyncDiverged},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := newRepoProject(t)
			if err := githubsync.NewPGStore(p.e.pool).SetState(context.Background(), p.id, c.state, c.reason); err != nil {
				t.Fatal(err)
			}
			w := p.e.publish(t, p.e.owner, p.id, "")
			if w.Code != http.StatusConflict || conflictReason(t, w) != c.want {
				t.Fatalf("publish: %d %s, want 409 %s", w.Code, w.Body.String(), c.want)
			}
			if n := p.e.frontendAppCount(t); n != 0 {
				t.Errorf("%d frontend apps created", n)
			}
		})
	}
}

func TestPublishRepo_FailedCreationWithoutARepositoryIsNoRepository(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	e.seedRepoRow(t, s.ID, "", githubsync.StateFailed, ReasonRepoNameTaken)

	w := e.publish(t, e.owner, s.ID, "")
	if w.Code != http.StatusConflict || conflictReason(t, w) != PublishReasonNoRepository {
		t.Fatalf("publish: %d %s, want 409 no_repository", w.Code, w.Body.String())
	}
}

func TestPublishRepo_ProjectLockIsTheSharedRepositoryLock(t *testing.T) {
	p := newRepoProject(t)
	lock, err := githubsync.NewPGStore(p.e.pool).TryLock(context.Background(), p.id)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	w := p.e.publish(t, p.e.owner, p.id, "")
	// The runner and another publish hold the same lock and cannot be told apart:
	// a project with a repository answers sync_pending, never "a publish is
	// running" (publish_in_progress stays for projects without a repository).
	if w.Code != http.StatusConflict || conflictReason(t, w) != PublishReasonSyncPending {
		t.Fatalf("publish while the runner holds the lock: %d %s, want 409 sync_pending", w.Code, w.Body.String())
	}
}
