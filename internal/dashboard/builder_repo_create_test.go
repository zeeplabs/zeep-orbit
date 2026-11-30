package dashboard

// builder_repo_create_test.go — T14: CreateSession creates the GitHub
// repository last and non-fatally (GHS-01, GHS-02, GHS-03).

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

const repoCreatePath = "POST /orgs/acme-org/repos"

func (e *bpubEnv) createWithRepo(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	return e.create(t, e.owner, body)
}

type repoRow struct {
	owner, name, htmlURL, state, reason string
}

func (e *bpubEnv) repoRow(t *testing.T, sessionID string) (repoRow, bool) {
	t.Helper()
	var r repoRow
	err := e.pool.QueryRow(context.Background(),
		`SELECT owner, name, html_url, state, reason FROM zeep_system.builder_repos WHERE session_id = $1`, sessionID).
		Scan(&r.owner, &r.name, &r.htmlURL, &r.state, &r.reason)
	if err != nil {
		return repoRow{}, false
	}
	return r, true
}

func (e *bpubEnv) repoRowCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM zeep_system.builder_repos`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestBuilderCreateRepo_EligibleCreatesPrivateRepoAndRow(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"title":"Minha Loja","github_repo_name":"loja-do-julio"}`, e.appA))
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	v := decodeJSON[BuilderSessionView](t, w)
	if v.Repo == nil {
		t.Fatalf("repo missing from the response: %s", w.Body.String())
	}
	want := BuilderRepoView{Owner: "acme-org", Name: "loja-do-julio", HTMLURL: "https://github.com/acme-org/loja-do-julio", State: githubsync.StatePending}
	if *v.Repo != want {
		t.Errorf("repo = %+v, want %+v", *v.Repo, want)
	}
	row, ok := e.repoRow(t, v.ID)
	if !ok || row.state != githubsync.StatePending || row.name != "loja-do-julio" || row.htmlURL != want.HTMLURL || row.reason != "" {
		t.Errorf("row = %+v ok=%v", row, ok)
	}
	if n := e.gh.callsMatching(repoCreatePath); n != 1 {
		t.Errorf("%d create calls, want 1", n)
	}
	if e.sessionStatus(t, v.ID) == store.SessionArchived {
		t.Error("session must stay live")
	}
}

func TestBuilderCreateRepo_NoNameUsesSuggestion(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"title":"Minha Loja"}`, e.appA))
	v := decodeJSON[BuilderSessionView](t, w)
	if w.Code != http.StatusCreated || v.Repo == nil || v.Repo.Name != "minha-loja" || v.Repo.State != githubsync.StatePending {
		t.Fatalf("%d repo=%+v", w.Code, v.Repo)
	}
}

func TestBuilderCreateRepo_InvalidNameIs400AndCreatesNothing(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"bad name!"}`, e.appA))
	if w.Code != http.StatusBadRequest || e.sessionCount(t) != 0 || e.gh.apiCalls() != 0 {
		t.Fatalf("want 400/no session/no calls, got %d sessions=%d calls=%d: %s", w.Code, e.sessionCount(t), e.gh.apiCalls(), w.Body.String())
	}
}

func TestBuilderCreateRepo_NotEligibleLeavesNoRow(t *testing.T) {
	cases := map[string]func(t *testing.T) *bpubEnv{
		"github missing": func(t *testing.T) *bpubEnv { return newBPubEnv(t, bpubGitHubSync(), bpubNoGitHub()) },
		"no organization": func(t *testing.T) *bpubEnv {
			e := newBPubEnv(t, bpubGitHubSync())
			if err := UpdateGitHubInstallation(context.Background(), e.pool, 999, "", time.Now()); err != nil {
				t.Fatal(err)
			}
			return e
		},
		"sync off": func(t *testing.T) *bpubEnv {
			e := newBPubEnv(t)
			if _, err := e.pool.Exec(context.Background(), `UPDATE zeep_system.builder_settings SET github_sync = 'off' WHERE id = 1`); err != nil {
				t.Fatal(err)
			}
			return e
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			e := mk(t)
			w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"loja"}`, e.appA))
			if w.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), `"repo":null`) {
				t.Errorf("repo must be null: %s", w.Body.String())
			}
			if e.repoRowCount(t) != 0 || e.gh.callsMatching(repoCreatePath) != 0 || e.gh.apiCalls() != 0 {
				t.Errorf("rows=%d createCalls=%d apiCalls=%d, want 0", e.repoRowCount(t), e.gh.callsMatching(repoCreatePath), e.gh.apiCalls())
			}
		})
	}
}

func TestBuilderCreateRepo_NameTakenCreatesNothingOnGitHub(t *testing.T) {
	t.Run("seen by the availability check", func(t *testing.T) {
		e := newBPubEnv(t, bpubGitHubSync())
		e.gh.repos["loja"] = &bpubRepo{}
		w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"loja"}`, e.appA))
		v := decodeJSON[BuilderSessionView](t, w)
		if w.Code != http.StatusCreated || v.Repo == nil || v.Repo.State != githubsync.StateFailed || v.Repo.Reason != "repo_name_taken" || v.Repo.HTMLURL != "" {
			t.Fatalf("%d repo=%+v", w.Code, v.Repo)
		}
		if n := e.gh.callsMatching(repoCreatePath); n != 0 {
			t.Errorf("%d create calls, want 0", n)
		}
		row, _ := e.repoRow(t, v.ID)
		if row.state != githubsync.StateFailed || row.reason != "repo_name_taken" {
			t.Errorf("row = %+v", row)
		}
	})
	t.Run("422 on create after the check", func(t *testing.T) {
		e := newBPubEnv(t, bpubGitHubSync())
		e.gh.taken["loja"] = true // GET says 404, POST says 422
		w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"loja"}`, e.appA))
		v := decodeJSON[BuilderSessionView](t, w)
		if w.Code != http.StatusCreated || v.Repo == nil || v.Repo.State != githubsync.StateFailed || v.Repo.Reason != "repo_name_taken" {
			t.Fatalf("%d repo=%+v", w.Code, v.Repo)
		}
		if len(e.gh.repos) != 0 {
			t.Error("nothing may be created on GitHub")
		}
	})
}

func TestBuilderCreateRepo_GitHubFailureKeepsSessionUsableWithFixedReason(t *testing.T) {
	for name, set := range map[string]func(*bpubGitHub){
		"create fails":       func(g *bpubGitHub) { g.failRepoCreate = true },
		"availability fails": func(g *bpubGitHub) { g.failRepoGet = true },
	} {
		t.Run(name, func(t *testing.T) {
			e := newBPubEnv(t, bpubGitHubSync())
			set(e.gh)
			w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"loja"}`, e.appA))
			if w.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
			v := decodeJSON[BuilderSessionView](t, w)
			if v.Repo == nil || v.Repo.State != githubsync.StateFailed || v.Repo.Reason != githubsync.ReasonGitHubUnavailable {
				t.Fatalf("repo = %+v", v.Repo)
			}
			row, _ := e.repoRow(t, v.ID)
			for _, s := range []string{w.Body.String(), row.reason, row.htmlURL} {
				if strings.Contains(s, "secret") {
					t.Errorf("raw GitHub text leaked: %q", s)
				}
			}
			if e.sessionStatus(t, v.ID) == store.SessionArchived {
				t.Error("session must stay usable")
			}
			if g := e.get(t, e.owner, v.ID); g.Code != http.StatusOK {
				t.Errorf("get session: %d", g.Code)
			}
		})
	}
}

func TestBuilderCreateRepo_InitFailureCleanupUnchangedAndNoRepo(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	e.fake.initErr, e.fake.initErrOn = fmt.Errorf("boom"), 1
	w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"loja"}`, e.appA))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %d: %s", w.Code, w.Body.String())
	}
	var status string
	if err := e.pool.QueryRow(context.Background(), `SELECT status FROM zeep_system.builder_sessions`).Scan(&status); err != nil || status != store.SessionArchived {
		t.Errorf("status=%q err=%v, want archived", status, err)
	}
	if e.repoRowCount(t) != 0 || e.gh.apiCalls() != 0 {
		t.Errorf("rows=%d githubCalls=%d, want 0 (no repo before the create can fail)", e.repoRowCount(t), e.gh.apiCalls())
	}
}

// A repository the organization creates with another default branch is switched
// to main; a refusal from GitHub is logged and never fails the creation.
func TestBuilderCreateRepo_DefaultBranchNotMainIsSwitched(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{{"switched", false}, {"refused", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBPubEnv(t, bpubGitHubSync())
			e.gh.newRepoBranch = "master"
			e.gh.failSetDefault = tc.fail
			w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"loja"}`, e.appA))
			if w.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", w.Code, w.Body.String())
			}
			v := decodeJSON[BuilderSessionView](t, w)
			if v.Repo == nil || v.Repo.State != githubsync.StatePending {
				t.Fatalf("repo = %+v, want a pending repository either way", v.Repo)
			}
			e.gh.mu.Lock()
			sets := append([]string(nil), e.gh.defaultBranchSets...)
			e.gh.mu.Unlock()
			if tc.fail && len(sets) != 0 {
				t.Errorf("refused call recorded: %v", sets)
			}
			if !tc.fail && (len(sets) != 1 || sets[0] != "main") {
				t.Errorf("default branch sets = %v, want [main]", sets)
			}
		})
	}
}

// A repository that already defaults to main is left alone.
func TestBuilderCreateRepo_DefaultBranchMainIsNotTouched(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	w := e.createWithRepo(t, fmt.Sprintf(`{"backend_app_id":%q,"github_repo_name":"loja"}`, e.appA))
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	e.gh.mu.Lock()
	defer e.gh.mu.Unlock()
	if len(e.gh.defaultBranchSets) != 0 {
		t.Errorf("default branch sets = %v, want none", e.gh.defaultBranchSets)
	}
}
