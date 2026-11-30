package dashboard

// builder_repo_actions_test.go — T15: create or retry a project's repository
// (GHS-11, GHS-13, GHS-20).

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

func (e *bpubEnv) repoCreate(t *testing.T, user *DashboardUser, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, e.h.CreateRepo, user, http.MethodPost, "/x", body, "id", id)
}

func (e *bpubEnv) repoSync(t *testing.T, user *DashboardUser, id string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, e.h.RetryRepoSync, user, http.MethodPost, "/x", "", "id", id)
}

func (e *bpubEnv) setSync(t *testing.T, mode string) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(),
		`INSERT INTO zeep_system.builder_settings (id, github_sync) VALUES (1, $1)
		 ON CONFLICT (id) DO UPDATE SET github_sync = $1`, mode); err != nil {
		t.Fatal(err)
	}
}

// preFeatureSession is a project made while the sync was off: it has no
// builder_repos row. The sync is switched on afterwards.
func (e *bpubEnv) preFeatureSession(t *testing.T) BuilderSessionView {
	t.Helper()
	s := e.session(t)
	if _, ok := e.repoRow(t, s.ID); ok {
		t.Fatal("a session made with the sync off must have no repository row")
	}
	e.setSync(t, "auto")
	return s
}

func reasonOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	m := decodeJSON[map[string]string](t, w)
	return m["reason"]
}

func (e *bpubEnv) seedRepoRow(t *testing.T, id, htmlURL, state, reason string) {
	t.Helper()
	if _, err := githubsync.NewPGStore(e.pool).CreateRepoWithState(context.Background(), id, "acme-org", "loja", htmlURL, state, reason); err != nil {
		t.Fatal(err)
	}
}

func TestBuilderRepoCreate_PreFeatureProjectGetsRepoAndIsDueForBackfill(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	pokes := 0
	e.h.pokeSync = func() { pokes++ }

	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body.String())
	}
	v := decodeJSON[BuilderRepoView](t, w)
	if v.Name != "loja" || v.State != githubsync.StatePending || v.HTMLURL != "https://github.com/acme-org/loja" {
		t.Errorf("view = %+v", v)
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.state != githubsync.StatePending || row.name != "loja" {
		t.Errorf("row = %+v ok=%v", row, ok)
	}
	if n := e.gh.callsMatching(repoCreatePath); n != 1 {
		t.Errorf("%d create calls, want 1", n)
	}
	if pokes != 1 {
		t.Errorf("pokes = %d, want 1", pokes)
	}
	due, err := githubsync.NewPGStore(e.pool).Due(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range due {
		found = found || d.SessionID == s.ID
	}
	if !found {
		t.Error("the new repository must be due, so the runner backfills the project")
	}
}

func TestBuilderRepoCreate_NoNameUsesTheTitleSuggestion(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	w := e.repoCreate(t, e.owner, s.ID, "")
	v := decodeJSON[BuilderRepoView](t, w)
	if w.Code != http.StatusCreated || v.Name != suggestRepoName(s.Title) {
		t.Fatalf("%d %+v (suggestion %q)", w.Code, v, suggestRepoName(s.Title))
	}
}

func TestBuilderRepoCreate_SecondCallIsRepoExistsAndWritesNothing(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	if w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja"}`); w.Code != http.StatusCreated {
		t.Fatalf("first: %d", w.Code)
	}
	calls := e.gh.apiCalls()
	w := e.repoCreate(t, e.owner, s.ID, `{"name":"outra"}`)
	if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonRepoExists {
		t.Fatalf("second: %d %s", w.Code, w.Body.String())
	}
	if e.gh.apiCalls() != calls || e.repoRowCount(t) != 1 {
		t.Errorf("calls %d->%d rows=%d, want no GitHub call and one row", calls, e.gh.apiCalls(), e.repoRowCount(t))
	}
}

func TestBuilderRepoCreate_RecreatesAfterANameTakenFailure(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	e.gh.repos["loja"] = &bpubRepo{}

	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja"}`)
	if w.Code != http.StatusConflict || reasonOf(t, w) != ReasonRepoNameTaken {
		t.Fatalf("taken: %d %s", w.Code, w.Body.String())
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.state != githubsync.StateFailed || row.reason != ReasonRepoNameTaken || row.htmlURL != "" {
		t.Fatalf("failed row = %+v ok=%v", row, ok)
	}

	w = e.repoCreate(t, e.owner, s.ID, `{"name":"loja-2"}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("recreate: %d %s", w.Code, w.Body.String())
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.state != githubsync.StatePending || row.name != "loja-2" || row.reason != "" || e.repoRowCount(t) != 1 {
		t.Errorf("row after recreate = %+v ok=%v rows=%d", row, ok, e.repoRowCount(t))
	}
}

func TestBuilderRepoCreate_GitHubFailureIs502WithAFixedReason(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	e.gh.failRepoCreate = true
	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja"}`)
	if w.Code != http.StatusBadGateway || reasonOf(t, w) != githubsync.ReasonGitHubUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret") || strings.Contains(strings.ToLower(w.Body.String()), "ghs_") {
		t.Errorf("GitHub text leaked: %s", w.Body.String())
	}
	if row, ok := e.repoRow(t, s.ID); !ok || row.state != githubsync.StateFailed || row.htmlURL != "" {
		t.Errorf("row = %+v ok=%v", row, ok)
	}
}

func TestBuilderRepoCreate_ProjectPublishedByThePreviousFlowIsRefused(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	e.publishOK(t, s.ID)
	if _, ok := e.repoRow(t, s.ID); ok {
		t.Fatal("the previous flow records no builder_repos row")
	}
	e.setSync(t, "auto")
	calls := e.gh.apiCalls()
	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja"}`)
	if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonAlreadyPublished {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if e.gh.apiCalls() != calls || e.repoRowCount(t) != 0 {
		t.Errorf("a refused project must cause no GitHub call and no row (calls %d->%d, rows %d)", calls, e.gh.apiCalls(), e.repoRowCount(t))
	}
}

func TestBuilderRepoCreate_RefusalsAreFixedReasonsWithNoSideEffect(t *testing.T) {
	cases := map[string]struct {
		prepare func(t *testing.T, e *bpubEnv)
		reason  string
	}{
		"sync off": {func(t *testing.T, e *bpubEnv) { e.setSync(t, "off") }, GitHubStatusReasonSyncOff},
		"no organization": {func(t *testing.T, e *bpubEnv) {
			if err := UpdateGitHubInstallation(context.Background(), e.pool, 999, "", time.Now()); err != nil {
				t.Fatal(err)
			}
		}, RepoNameReasonNotOrganization},
		"github not connected": {func(t *testing.T, e *bpubEnv) {
			if _, err := e.pool.Exec(context.Background(), `UPDATE zeep_system.github_app_config SET installation_id = NULL`); err != nil {
				t.Fatal(err)
			}
		}, PublishReasonGitHubNotConfigured},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newBPubEnv(t)
			s := e.preFeatureSession(t)
			c.prepare(t, e)
			calls := e.gh.apiCalls()
			w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja"}`)
			if w.Code != http.StatusConflict || reasonOf(t, w) != c.reason {
				t.Fatalf("%d %s, want 409 %s", w.Code, w.Body.String(), c.reason)
			}
			if e.gh.apiCalls() != calls || e.repoRowCount(t) != 0 {
				t.Errorf("side effects: calls %d->%d rows=%d", calls, e.gh.apiCalls(), e.repoRowCount(t))
			}
		})
	}
}

func TestBuilderRepoCreate_AccessAndBody(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	calls := e.gh.apiCalls()

	if w := e.repoCreate(t, e.other, s.ID, `{"name":"loja"}`); w.Code != http.StatusNotFound {
		t.Errorf("another user: %d, want 404", w.Code)
	}
	if w := e.repoCreate(t, e.owner, "not-a-uuid", `{"name":"loja"}`); w.Code != http.StatusNotFound {
		t.Errorf("bad id: %d, want 404", w.Code)
	}
	for _, name := range []string{"bad name!", ".hidden", "x.git", strings.Repeat("a", 101)} {
		w := e.repoCreate(t, e.owner, s.ID, fmt.Sprintf(`{"name":%q}`, name))
		if w.Code != http.StatusBadRequest || reasonOf(t, w) == "" {
			t.Errorf("name %q: %d %s, want 400 with a reason", name, w.Code, w.Body.String())
		}
	}
	if w := e.repoCreate(t, e.owner, s.ID, `{"name":`); w.Code != http.StatusBadRequest {
		t.Errorf("broken JSON: %d, want 400", w.Code)
	}
	if e.gh.apiCalls() != calls || e.repoRowCount(t) != 0 {
		t.Errorf("rejected requests must not reach GitHub (calls %d->%d, rows %d)", calls, e.gh.apiCalls(), e.repoRowCount(t))
	}
}

func TestBuilderRepoCreate_BusyProjectIs409(t *testing.T) {
	e := newBPubEnv(t)
	s := e.preFeatureSession(t)
	lock, err := githubsync.NewPGStore(e.pool).TryLock(context.Background(), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	w := e.repoCreate(t, e.owner, s.ID, `{"name":"loja"}`)
	if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonBusy {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if e.repoRowCount(t) != 0 {
		t.Error("a busy project must not get a row")
	}
}

func (e *bpubEnv) repoAttemptsAndUpdated(t *testing.T, id string) (int, time.Time) {
	t.Helper()
	var n int
	var at time.Time
	if err := e.pool.QueryRow(context.Background(),
		`SELECT attempts, updated_at FROM zeep_system.builder_repos WHERE session_id = $1`, id).Scan(&n, &at); err != nil {
		t.Fatal(err)
	}
	return n, at
}

func TestBuilderRepoSync_FailedGoesBackToPendingWithAttemptsReset(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	e.setSync(t, "auto")
	e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateFailed, githubsync.ReasonRateLimited)
	if _, err := e.pool.Exec(context.Background(), `UPDATE zeep_system.builder_repos SET attempts = 5 WHERE session_id = $1`, s.ID); err != nil {
		t.Fatal(err)
	}
	pokes := 0
	e.h.pokeSync = func() { pokes++ }

	w := e.repoSync(t, e.owner, s.ID)
	if w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if v := decodeJSON[BuilderRepoView](t, w); v.State != githubsync.StatePending || v.Reason != "" {
		t.Errorf("view = %+v", v)
	}
	if n, _ := e.repoAttemptsAndUpdated(t, s.ID); n != 0 {
		t.Errorf("attempts = %d, want 0", n)
	}
	if pokes != 1 {
		t.Errorf("pokes = %d, want 1", pokes)
	}
}

func TestBuilderRepoSync_DivergedIsRefusedAndWritesNothing(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	e.setSync(t, "auto")
	e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateDiverged, githubsync.ReasonRemoteMoved)
	pokes := 0
	e.h.pokeSync = func() { pokes++ }
	nBefore, at := e.repoAttemptsAndUpdated(t, s.ID)

	w := e.repoSync(t, e.owner, s.ID)
	if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonDiverged {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	n, at2 := e.repoAttemptsAndUpdated(t, s.ID)
	row, _ := e.repoRow(t, s.ID)
	if n != nBefore || !at2.Equal(at) || row.state != githubsync.StateDiverged || row.reason != githubsync.ReasonRemoteMoved {
		t.Errorf("the row changed: attempts %d->%d, updated_at %v->%v, row %+v", nBefore, n, at, at2, row)
	}
	if pokes != 0 {
		t.Errorf("a diverged retry must not poke the runner, got %d", pokes)
	}
}

func TestBuilderRepoSync_PendingAndSyncedAreOnlyPoked(t *testing.T) {
	for _, state := range []string{githubsync.StatePending, githubsync.StateSynced} {
		t.Run(state, func(t *testing.T) {
			e := newBPubEnv(t)
			s := e.session(t)
			e.setSync(t, "auto")
			e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", state, "")
			pokes := 0
			e.h.pokeSync = func() { pokes++ }
			_, at := e.repoAttemptsAndUpdated(t, s.ID)
			w := e.repoSync(t, e.owner, s.ID)
			if w.Code != http.StatusAccepted || decodeJSON[BuilderRepoView](t, w).State != state {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			if _, at2 := e.repoAttemptsAndUpdated(t, s.ID); !at2.Equal(at) {
				t.Error("a poke must not write the row")
			}
			if pokes != 1 {
				t.Errorf("pokes = %d, want 1", pokes)
			}
		})
	}
}

func TestBuilderRepoSync_Refusals(t *testing.T) {
	t.Run("no repository", func(t *testing.T) {
		e := newBPubEnv(t)
		s := e.preFeatureSession(t)
		w := e.repoSync(t, e.owner, s.ID)
		if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonNoRepository {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	})
	t.Run("repository never created", func(t *testing.T) {
		e := newBPubEnv(t)
		s := e.session(t)
		e.setSync(t, "auto")
		e.seedRepoRow(t, s.ID, "", githubsync.StateFailed, ReasonRepoNameTaken)
		w := e.repoSync(t, e.owner, s.ID)
		if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonRepoNotCreated {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		if row, _ := e.repoRow(t, s.ID); row.state != githubsync.StateFailed {
			t.Errorf("row = %+v", row)
		}
	})
	t.Run("sync off", func(t *testing.T) {
		e := newBPubEnv(t)
		s := e.session(t)
		e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateFailed, githubsync.ReasonRateLimited)
		e.setSync(t, "off")
		w := e.repoSync(t, e.owner, s.ID)
		if w.Code != http.StatusConflict || reasonOf(t, w) != GitHubStatusReasonSyncOff {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		if row, _ := e.repoRow(t, s.ID); row.state != githubsync.StateFailed {
			t.Errorf("a refused retry must not move the row: %+v", row)
		}
	})
	t.Run("another user", func(t *testing.T) {
		e := newBPubEnv(t)
		s := e.session(t)
		e.setSync(t, "auto")
		e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateFailed, githubsync.ReasonRateLimited)
		if w := e.repoSync(t, e.other, s.ID); w.Code != http.StatusNotFound {
			t.Errorf("%d, want 404", w.Code)
		}
		if row, _ := e.repoRow(t, s.ID); row.state != githubsync.StateFailed {
			t.Errorf("row = %+v", row)
		}
	})
	t.Run("busy project", func(t *testing.T) {
		e := newBPubEnv(t)
		s := e.session(t)
		e.setSync(t, "auto")
		e.seedRepoRow(t, s.ID, "https://github.com/acme-org/loja", githubsync.StateFailed, githubsync.ReasonRateLimited)
		lock, err := githubsync.NewPGStore(e.pool).TryLock(context.Background(), s.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
		w := e.repoSync(t, e.owner, s.ID)
		if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonBusy {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	})
}
