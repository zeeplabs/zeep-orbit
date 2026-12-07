package dashboard

// builder_repo_plan_test.go — the repository of a project is named after the
// project's final title: it waits for the approved plan when the project has no
// name of its own yet, and is created at once when the user chose one.

import (
	"context"
	"fmt"
	"net/http"
	"testing"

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
