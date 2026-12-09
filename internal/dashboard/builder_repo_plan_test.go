package dashboard

// builder_repo_plan_test.go — the repository of a project is named after the
// project's final title: it waits for the approved plan when the project has no
// name of its own yet, and is created at once when the user chose one.

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/agent/planning"
	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// pausePlanOn leaves a new turn of sessID paused on testBuildPlan and returns it.
func (e *bpubEnv) pausePlanOn(t *testing.T, sessID string) *store.Turn {
	t.Helper()
	turn, err := e.st.CreateTurn(context.Background(), e.owner.ID, sessID, store.KindChat, "a CRM for my clinic")
	if err != nil {
		t.Fatalf("CreateTurn: %v", err)
	}
	e.pauseOn(t, turn.ID, planning.ToolProposeBuildPlan, "call_p", testBuildPlan)
	return turn
}

func (e *bpubEnv) approvePlan(t *testing.T, sessID string) {
	t.Helper()
	turn := e.pausePlanOn(t, sessID)
	if w := e.approve(e.owner, sessID, turn.ID, `{"tool_call_id":"call_p"}`); w.Code != http.StatusAccepted {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	// The repository is created after the answer, in the background.
	e.h.WaitBackground()
}

func (e *bpubEnv) sessionTitle(t *testing.T, sessID string) (string, bool) {
	t.Helper()
	s, err := e.st.GetSession(context.Background(), e.owner.ID, sessID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	return s.Title, s.TitleLocked
}

func TestBuilderRepoPlan_NamelessProjectWaitsForThePlan(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	w := e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA))
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	v := decodeJSON[BuilderSessionView](t, w)
	if v.Repo != nil || e.repoRowCount(t) != 0 || e.gh.callsMatching(repoCreatePath) != 0 {
		t.Fatalf("no repository before the plan: repo=%+v rows=%d creates=%d", v.Repo, e.repoRowCount(t), e.gh.callsMatching(repoCreatePath))
	}

	e.approvePlan(t, v.ID)

	row, ok := e.repoRow(t, v.ID)
	if !ok || row.name != "clinic-crm" || row.state != githubsync.StatePending {
		t.Fatalf("row after approval = %+v ok=%v, want clinic-crm pending", row, ok)
	}
	if title, _ := e.sessionTitle(t, v.ID); title != "Clinic CRM" {
		t.Errorf("title = %q, want the plan's", title)
	}
	if n := e.gh.callsMatching(repoCreatePath); n != 1 {
		t.Errorf("%d create calls, want 1", n)
	}
}

func TestBuilderRepoPlan_UserTitleIsLockedAndNamesTheRepoAtOnce(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	w := e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q,"title":"Minha Padaria"}`, e.appA))
	v := decodeJSON[BuilderSessionView](t, w)
	if w.Code != http.StatusCreated || v.Repo == nil || v.Repo.Name != "minha-padaria" {
		t.Fatalf("%d repo=%+v", w.Code, v.Repo)
	}
	if title, locked := e.sessionTitle(t, v.ID); title != "Minha Padaria" || !locked {
		t.Fatalf("title=%q locked=%v, want locked", title, locked)
	}

	callsBefore := e.gh.callsMatching(repoCreatePath)
	e.approvePlan(t, v.ID)
	if title, _ := e.sessionTitle(t, v.ID); title != "Minha Padaria" {
		t.Errorf("the plan replaced the user's title: %q", title)
	}
	if row, _ := e.repoRow(t, v.ID); row.name != "minha-padaria" {
		t.Errorf("repo = %q, want minha-padaria", row.name)
	}
	if n := e.gh.callsMatching(repoCreatePath); n != callsBefore {
		t.Errorf("approval created another repository (%d calls, had %d)", n, callsBefore)
	}
}

func TestBuilderRepoPlan_RepoNameChosenByTheUserIsUsedAtOnce(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	w := e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"padaria-do-ze"}`, e.appA))
	v := decodeJSON[BuilderSessionView](t, w)
	if w.Code != http.StatusCreated || v.Repo == nil || v.Repo.Name != "padaria-do-ze" {
		t.Fatalf("%d repo=%+v", w.Code, v.Repo)
	}
	e.approvePlan(t, v.ID)
	if row, _ := e.repoRow(t, v.ID); row.name != "padaria-do-ze" || e.repoRowCount(t) != 1 {
		t.Errorf("row=%+v rows=%d", row, e.repoRowCount(t))
	}
}

func TestBuilderRepoPlan_RenamedBeforeApprovalNamesTheRepo(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	if w := callBody(e.h.RenameSession, e.owner, "/x", `{"title":"Padaria do Ze"}`, "id", v.ID); w.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", w.Code, w.Body.String())
	}
	e.approvePlan(t, v.ID)
	if row, ok := e.repoRow(t, v.ID); !ok || row.name != "padaria-do-ze" {
		t.Fatalf("row=%+v ok=%v, want padaria-do-ze", row, ok)
	}
	if title, _ := e.sessionTitle(t, v.ID); title != "Padaria do Ze" {
		t.Errorf("title = %q, want the user's", title)
	}
}

func TestBuilderRepoPlan_PlanningOffCreatesAtOnce(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	setPlanningMode(t, e.bhEnv, BuilderPlanningOff)
	w := e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA))
	v := decodeJSON[BuilderSessionView](t, w)
	if w.Code != http.StatusCreated || v.Repo == nil || v.Repo.State != githubsync.StatePending {
		t.Fatalf("%d repo=%+v", w.Code, v.Repo)
	}
}

func TestBuilderRepoPlan_ApprovalWithGitHubSyncOffCreatesNothing(t *testing.T) {
	e := newBPubEnv(t)
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	e.approvePlan(t, v.ID)
	if e.repoRowCount(t) != 0 || e.gh.callsMatching(repoCreatePath) != 0 {
		t.Errorf("rows=%d creates=%d, want none", e.repoRowCount(t), e.gh.callsMatching(repoCreatePath))
	}
}

func TestBuilderRepoPlan_ApprovalKeepsAnExistingFailedRow(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	if _, err := githubsync.NewPGStore(e.pool).CreateRepoWithState(context.Background(), v.ID, "acme-org", "old-name", "",
		githubsync.StateFailed, ReasonRepoNameTaken); err != nil {
		t.Fatal(err)
	}
	e.approvePlan(t, v.ID)
	if row, _ := e.repoRow(t, v.ID); row.name != "old-name" || row.state != githubsync.StateFailed {
		t.Errorf("row = %+v, want the failed row untouched", row)
	}
	if n := e.gh.callsMatching(repoCreatePath); n != 0 {
		t.Errorf("%d create calls, want 0", n)
	}
}

func TestBuilderRepoPlan_PlanTitleTakenGetsANumberedName(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	e.gh.repos["clinic-crm"] = &bpubRepo{}
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	e.approvePlan(t, v.ID)
	if row, ok := e.repoRow(t, v.ID); !ok || row.name != "clinic-crm-2" {
		t.Fatalf("row=%+v ok=%v, want clinic-crm-2", row, ok)
	}
}

// The repository is created after the approval was answered: a GitHub call that does not
// return must not hold the approval, and the build is woken before it.
func TestBuilderRepoPlan_ApprovalAnswersBeforeGitHubAndWakesTheBuild(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	e.gh.repoGate, e.gh.repoGateHit = make(chan struct{}), make(chan struct{}, 1)
	var createsAtPoke = -1
	e.h.poke = func() { createsAtPoke = e.gh.callsMatching(repoCreatePath) }

	turn := e.pausePlanOn(t, v.ID)
	done := make(chan int, 1)
	go func() { done <- e.approve(e.owner, v.ID, turn.ID, `{"tool_call_id":"call_p"}`).Code }()
	select {
	case code := <-done:
		if code != http.StatusAccepted {
			t.Fatalf("approve: %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the approval waited for GitHub")
	}
	if createsAtPoke != 0 {
		t.Errorf("the build was woken after %d repository creations, want 0", createsAtPoke)
	}
	select {
	case <-e.gh.repoGateHit:
	case <-time.After(10 * time.Second):
		t.Fatal("the repository creation never started")
	}
	close(e.gh.repoGate)
	e.h.WaitBackground()
	if row, ok := e.repoRow(t, v.ID); !ok || row.name != "clinic-crm" {
		t.Fatalf("row=%+v ok=%v", row, ok)
	}
}

// The create route holds the project lock while it creates a repository; the creation after
// an approval must not start a second one beside it.
func TestBuilderRepoPlan_ApprovalSkipsWhileTheProjectIsLocked(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	lock, err := githubsync.NewPGStore(e.pool).TryLock(context.Background(), v.ID)
	if err != nil {
		t.Fatal(err)
	}
	e.approvePlan(t, v.ID)
	if e.repoRowCount(t) != 0 || e.gh.callsMatching(repoCreatePath) != 0 {
		t.Errorf("rows=%d creates=%d while the lock was held, want none", e.repoRowCount(t), e.gh.callsMatching(repoCreatePath))
	}
	lock.Release()
}

// A row recorded while the creation waited for the lock is respected.
func TestBuilderRepoPlan_ApprovalAfterTheCreateRouteDoesNotCreateAgain(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	if w := callBody(e.h.CreateRepo, e.owner, "/x/repo", `{"name":"chosen-name"}`, "id", v.ID); w.Code != http.StatusCreated {
		t.Fatalf("create route: %d %s", w.Code, w.Body.String())
	}
	e.approvePlan(t, v.ID)
	if n := e.gh.callsMatching(repoCreatePath); n != 1 {
		t.Errorf("%d repository creations, want 1", n)
	}
	if row, _ := e.repoRow(t, v.ID); row.name != "chosen-name" {
		t.Errorf("repo = %q, want chosen-name", row.name)
	}
}

// The repository is named after the title, so the title is pinned once it exists.
func TestBuilderRepoPlan_TitleIsLockedOnceTheRepositoryIsNamedAfterIt(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	if _, locked := e.sessionTitle(t, v.ID); locked {
		t.Fatal("a nameless project waiting for its plan must not be locked yet")
	}
	e.approvePlan(t, v.ID)
	if title, locked := e.sessionTitle(t, v.ID); title != "Clinic CRM" || !locked {
		t.Errorf("title=%q locked=%v, want the plan's title, locked", title, locked)
	}
}

// Suggested mode has no briefing phase: the repository is created with the project, so the
// title is pinned at once and a plan approved later cannot retitle it away from the repository.
func TestBuilderRepoPlan_SuggestedModeKeepsTitleAndRepositoryTogether(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	setPlanningMode(t, e.bhEnv, BuilderPlanningSuggested)
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	if v.Repo == nil || v.Repo.HTMLURL == "" {
		t.Fatalf("repo = %+v, want one created at once", v.Repo)
	}
	before, locked := e.sessionTitle(t, v.ID)
	if !locked {
		t.Fatal("the title must be pinned when the repository is named after it")
	}
	e.approvePlan(t, v.ID)
	if after, _ := e.sessionTitle(t, v.ID); after != before {
		t.Errorf("the plan retitled the project %q -> %q, away from its repository %q", before, after, v.Repo.Name)
	}
	if n := e.gh.callsMatching(repoCreatePath); n != 1 {
		t.Errorf("%d repository creations, want 1", n)
	}
}

// A repository named by the user does not pin the title: only the repository is theirs.
func TestBuilderRepoPlan_ExplicitRepoNameDoesNotLockTheTitle(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"padaria-do-ze"}`, e.appA)))
	if _, locked := e.sessionTitle(t, v.ID); locked {
		t.Error("an explicit repository name must not lock the title")
	}
}

// An administrator turning planning off while a project is still being briefed: the next
// message leaves the briefing phase with no plan to approve, and the repository is created then.
func TestBuilderRepoPlan_LeavingBriefingByPlanningOffCreatesTheRepository(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	if e.repoRowCount(t) != 0 {
		t.Fatal("no repository before the first message")
	}
	setPlanningMode(t, e.bhEnv, BuilderPlanningOff)
	if w := e.sendMessage(e.owner, v.ID, `{"content":"a stock app"}`); w.Code != http.StatusAccepted {
		t.Fatalf("message: %d %s", w.Code, w.Body.String())
	}
	e.h.WaitBackground()
	title, _ := e.sessionTitle(t, v.ID)
	if row, ok := e.repoRow(t, v.ID); !ok || row.name != suggestRepoName(title) {
		t.Fatalf("row=%+v ok=%v, want %q", row, ok, suggestRepoName(title))
	}
}

// A message in a project that is already past briefing never creates a repository on its own.
func TestBuilderRepoPlan_MessagesOutsideBriefingCreateNothing(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	setPlanningMode(t, e.bhEnv, BuilderPlanningOff)
	e.gh.repos["taken-by-others"] = &bpubRepo{}
	v := decodeJSON[BuilderSessionView](t, e.create(t, e.owner, fmt.Sprintf(`{"backend_app_id":%q}`, e.appA)))
	before := e.gh.callsMatching(repoCreatePath)
	if w := e.sendMessage(e.owner, v.ID, `{"content":"more"}`); w.Code != http.StatusAccepted {
		t.Fatalf("message: %d %s", w.Code, w.Body.String())
	}
	e.h.WaitBackground()
	if n := e.gh.callsMatching(repoCreatePath); n != before {
		t.Errorf("%d repository creations after a message, want %d", n, before)
	}
}
