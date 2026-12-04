package dashboard

// builder_repo_review_test.go — fixes of the pre-beta.4 review: the create route with no
// name, a diverged first push, a repository that was created but not recorded, and a
// repository deleted on the remote.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// seedRepoRowNamed is seedRepoRow with a repository name.
func (e *bpubEnv) seedRepoRowNamed(t *testing.T, id, name, htmlURL, state, reason string) {
	t.Helper()
	if _, err := githubsync.NewPGStore(e.pool).CreateRepoWithState(context.Background(), id, "acme-org", name, htmlURL, state, reason); err != nil {
		t.Fatal(err)
	}
}

// The header button sends no name. A project whose creation failed with repo_name_taken (the
// suggestion from its title was taken) must not fail with the same slug forever: the empty name
// takes the next free numbered variant.
func TestBuilderRepoCreate_NoNameAfterANameTakenFailureTakesANumberedSuggestion(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	slug := suggestRepoName(s.Title)
	e.gh.repos[slug] = &bpubRepo{}
	e.seedRepoRowNamed(t, s.ID, slug, "", githubsync.StateFailed, ReasonRepoNameTaken)

	w := e.repoCreate(t, e.owner, s.ID, "")
	v := decodeJSON[BuilderRepoView](t, w)
	if w.Code != http.StatusCreated || v.Name != slug+"-2" || v.State != githubsync.StatePending {
		t.Fatalf("%d %+v, want 201 with %s-2", w.Code, v, slug)
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.name != slug+"-2" || row.state != githubsync.StatePending || e.repoRowCount(t) != 1 {
		t.Errorf("row = %+v ok=%v rows=%d", row, ok, e.repoRowCount(t))
	}
}

func TestBuilderRepoCreate_NoNameTriesAFewVariantsThenIsNameTaken(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	slug := suggestRepoName(s.Title)
	e.gh.repos[slug] = &bpubRepo{}
	for i := 2; i <= repoNameSuffixTries+1; i++ {
		e.gh.repos[fmt.Sprintf("%s-%d", slug, i)] = &bpubRepo{}
	}
	w := e.repoCreate(t, e.owner, s.ID, "")
	if w.Code != http.StatusConflict || reasonOf(t, w) != ReasonRepoNameTaken {
		t.Fatalf("%d %s, want 409 repo_name_taken", w.Code, w.Body.String())
	}
	if n := e.gh.callsMatching(repoCreatePath); n != 0 {
		t.Errorf("%d repositories created, want 0", n)
	}
}

// A name the user typed is theirs: taken means taken, never a different name.
func TestBuilderRepoCreate_ATypedTakenNameIsNeverNumbered(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	e.gh.repos["loja"] = &bpubRepo{}
	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja"}`)
	if w.Code != http.StatusConflict || reasonOf(t, w) != ReasonRepoNameTaken || e.gh.callsMatching(repoCreatePath) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

// A creation that failed because GitHub was unreachable keeps the name the user chose in the
// dialog: the empty name retries it instead of falling back to the suggestion from the title.
func TestBuilderRepoCreate_NoNameRetriesTheNameRecordedByAFailedCreation(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	e.seedRepoRowNamed(t, s.ID, "nome-do-usuario", "", githubsync.StateFailed, githubsync.ReasonGitHubUnavailable)

	w := e.repoCreate(t, e.owner, s.ID, "")
	v := decodeJSON[BuilderRepoView](t, w)
	if w.Code != http.StatusCreated || v.Name != "nome-do-usuario" {
		t.Fatalf("%d %+v, want the recorded name", w.Code, v)
	}
}

// The very first push was found diverged: no head was ever recorded, so the resume can never
// work. The project gets a new repository; the old one is not touched on the remote.
func TestBuilderRepoCreate_DivergedFirstPushGetsANewRepositoryAndLeavesTheOldOne(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	e.setSync(t, "auto")
	e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateDiverged, githubsync.ReasonRemoteMoved)
	old := &bpubRepo{commits: []bpubCommit{{sha: e.gh.hex40("c", 1), message: "someone else"}}}
	e.gh.repos["loja"] = old
	writes := func() int {
		return e.gh.callsMatching("DELETE /repos/") + e.gh.callsMatching("PATCH /repos/") + e.gh.callsMatching("PUT /repos/")
	}
	before := writes()

	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja-novo"}`)
	v := decodeJSON[BuilderRepoView](t, w)
	if w.Code != http.StatusCreated || v.Name != "loja-novo" || v.State != githubsync.StatePending {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.name != "loja-novo" || row.state != githubsync.StatePending || e.repoRowCount(t) != 1 {
		t.Errorf("row = %+v ok=%v rows=%d", row, ok, e.repoRowCount(t))
	}
	if e.gh.repos["loja"] != old || len(old.commits) != 1 {
		t.Error("the old repository was changed on the remote")
	}
	if writes() != before {
		t.Errorf("the replacement wrote to the old repository: %d writes", writes()-before)
	}
	if len(e.gh.archived) != 0 {
		t.Errorf("a repository was archived: %v", e.gh.archived)
	}
}

// A diverged repository with a recorded head can still be reconciled: it is never replaced.
func TestBuilderRepoCreate_DivergedWithARecordedHeadIsRepoExists(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	head := e.gh.hex40("a", 1)
	e.seedDiverged(t, s.ID, head, head)
	calls := e.gh.apiCalls()

	w := e.repoCreate(t, e.owner, s.ID, `{"name":"outro"}`)
	if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonRepoExists {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.name != "loja" || row.state != githubsync.StateDiverged || e.gh.apiCalls() != calls {
		t.Errorf("row = %+v ok=%v calls %d->%d, want it untouched", row, ok, calls, e.gh.apiCalls())
	}
}

// The repository was created on the remote but a row already existed for the session (a second
// writer): the create is reported as not recorded and nothing is deleted there.
func TestBuilderRepoCreate_CreatedButNotRecordedIsReportedAndNotDeleted(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	e.seedRepoRowNamed(t, s.ID, "ja-existe", "https://github.com/acme-org/ja-existe", githubsync.StatePending, "")

	view, err := e.h.createSessionRepo(context.Background(), s.ID, s.Title, "orfao")
	if view != nil || !errors.Is(err, errRepoNotRecorded) {
		t.Fatalf("view=%+v err=%v, want nil and errRepoNotRecorded", view, err)
	}
	if e.gh.repos["orfao"] == nil {
		t.Error("the repository on the remote must be left alone")
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.name != "ja-existe" {
		t.Errorf("the existing row changed: %+v", row)
	}
}

// The diverged retry reads the remote: a deleted repository is not a divergence the user can
// reconcile, so it is a 502 with its own reason and the row becomes failed/repo_not_found, which
// the create route can replace (see TestBuilderRepoCreate_DeletedRepository...).
func TestBuilderRepoSync_DivergedRepositoryDeletedIs502RepoNotFound(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	head := e.gh.hex40("a", 1)
	e.seedDiverged(t, s.ID, head, head)
	delete(e.gh.repos, "loja")

	w := e.repoSync(t, e.owner, s.ID)
	if w.Code != http.StatusBadGateway || reasonOf(t, w) != githubsync.ReasonRepoNotFound {
		t.Fatalf("%d %s, want 502 repo_not_found", w.Code, w.Body.String())
	}
	if row, _ := e.repoRow(t, s.ID); row.state != githubsync.StateFailed || row.reason != githubsync.ReasonRepoNotFound {
		t.Fatalf("row = %+v, want failed/repo_not_found", row)
	}
}

// seedCommit records a mirrored turn for the session, as the engine does after a push.
func (e *bpubEnv) seedCommit(t *testing.T, id, local, remote string) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO zeep_system.builder_repo_commits (session_id, turn_seq, local_sha, remote_sha) VALUES ($1, 1, $2, $3)`,
		id, local, remote); err != nil {
		t.Fatal(err)
	}
}

func (e *bpubEnv) commitCount(t *testing.T, id string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM zeep_system.builder_repo_commits WHERE session_id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A repository deleted on GitHub (failed, repo_not_found, with its url): the create route asks
// GitHub again, drops Orbit's row and turn records, and records a new repository. Nothing is
// written to GitHub.
func TestBuilderRepoCreate_DeletedRepositoryGetsANewOneAndItsTurnRecordsGo(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	e.setSync(t, "auto")
	e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateFailed, githubsync.ReasonRepoNotFound)
	e.seedCommit(t, s.ID, e.gh.hex40("a", 1), e.gh.hex40("b", 1))
	delete(e.gh.repos, "loja")
	writes := func() int {
		return e.gh.callsMatching("DELETE /repos/") + e.gh.callsMatching("PATCH /repos/") + e.gh.callsMatching("PUT /repos/")
	}
	before := writes()

	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja-novo"}`)
	v := decodeJSON[BuilderRepoView](t, w)
	if w.Code != http.StatusCreated || v.Name != "loja-novo" || v.State != githubsync.StatePending {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.name != "loja-novo" || row.state != githubsync.StatePending || e.repoRowCount(t) != 1 {
		t.Errorf("row = %+v ok=%v rows=%d", row, ok, e.repoRowCount(t))
	}
	if n := e.commitCount(t, s.ID); n != 0 {
		t.Errorf("%d turn records of the old repository kept, want 0", n)
	}
	if writes() != before {
		t.Errorf("the replacement wrote to GitHub outside the new repository: %d writes", writes()-before)
	}
}

// The 404 was not a deleted repository (the App lost access, or it came back): GitHub answers
// now, so the project keeps its row and its records and gets repo_exists.
func TestBuilderRepoCreate_RepositoryThatAnswersAgainIsNotReplaced(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	e.setSync(t, "auto")
	e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateFailed, githubsync.ReasonRepoNotFound)
	e.seedCommit(t, s.ID, e.gh.hex40("a", 1), e.gh.hex40("b", 1))
	e.gh.repos["loja"] = &bpubRepo{}

	w := e.repoCreate(t, e.owner, s.ID, `{"name":"outro"}`)
	if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonRepoExists {
		t.Fatalf("%d %s, want 409 repo_exists", w.Code, w.Body.String())
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.name != "loja" || row.state != githubsync.StateFailed || e.commitCount(t, s.ID) != 1 {
		t.Errorf("row = %+v ok=%v commits=%d, want it untouched", row, ok, e.commitCount(t, s.ID))
	}
}

// Failed for another reason: still a repository that exists, never replaced.
func TestBuilderRepoCreate_FailedForAnotherReasonIsRepoExists(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	e.setSync(t, "auto")
	e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateFailed, githubsync.ReasonPermission)
	w := e.repoCreate(t, e.owner, s.ID, `{"name":"outro"}`)
	if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonRepoExists {
		t.Fatalf("%d %s, want 409 repo_exists", w.Code, w.Body.String())
	}
}

// The whole way out for a diverged project whose repository was deleted: the resume answers 502
// repo_not_found and records it, then the create route gives the project a new repository.
func TestBuilderRepoSync_DivergedRepositoryDeletedThenANewRepositoryCanBeCreated(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	head := e.gh.hex40("a", 1)
	e.seedDiverged(t, s.ID, head, head)
	e.seedCommit(t, s.ID, e.gh.hex40("c", 1), head)
	delete(e.gh.repos, "loja")

	if w := e.repoSync(t, e.owner, s.ID); w.Code != http.StatusBadGateway {
		t.Fatalf("sync: %d %s", w.Code, w.Body.String())
	}
	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja-novo"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.name != "loja-novo" || row.state != githubsync.StatePending || e.commitCount(t, s.ID) != 0 {
		t.Errorf("row = %+v ok=%v commits=%d", row, ok, e.commitCount(t, s.ID))
	}
}

// Publish of a project whose repository was deleted on the remote: the missing ref is not
// "changed outside the builder" (remote_moved) but a remote failure (502), as documented.
func TestPublishRepo_RepositoryDeletedIs502NotRemoteMoved(t *testing.T) {
	p := newRepoProject(t)
	p.syncNow(t)
	p.e.gh.mu.Lock()
	delete(p.e.gh.repos, p.repo)
	p.e.gh.mu.Unlock()

	w := p.e.publish(t, p.e.owner, p.id, "")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("publish: %d %s, want 502", w.Code, w.Body.String())
	}
	if n := p.e.frontendAppCount(t); n != 0 {
		t.Errorf("%d frontend apps created", n)
	}
}

// The remote head of a diverged repository is exposed so the user knows which commit to put
// orbit/work back on; it is empty for every other state and when nothing was recorded.
func TestBuilderSessionView_RemoteSHAOnlyWhileDiverged(t *testing.T) {
	e := newBHEnv(t)
	s := e.createOK(t, e.owner, e.appA)
	e.seedRepo(t, s.ID, "pending", "", nil)
	remote := func() string {
		t.Helper()
		d := decodeJSON[BuilderSessionDetail](t, e.get(t, e.owner, s.ID))
		if d.Repo == nil {
			t.Fatal("no repo block")
		}
		return d.Repo.RemoteSHA
	}
	setRow := func(state, remoteSHA string) {
		t.Helper()
		if _, err := e.pool.Exec(context.Background(),
			`UPDATE zeep_system.builder_repos SET state = $2, remote_sha = $3 WHERE session_id = $1`, s.ID, state, remoteSHA); err != nil {
			t.Fatal(err)
		}
	}

	setRow("pending", "abc")
	if got := remote(); got != "" {
		t.Errorf("pending: remote_sha = %q, want empty", got)
	}
	setRow("diverged", "abc")
	if got := remote(); got != "abc" {
		t.Errorf("diverged: remote_sha = %q, want abc", got)
	}
	setRow("diverged", "")
	if got := remote(); got != "" {
		t.Errorf("diverged with no recorded head: remote_sha = %q, want empty", got)
	}
}
