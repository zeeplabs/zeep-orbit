package dashboard

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// seedDiverged makes the project's repository diverged at remote head `recorded`
// and gives the fake GitHub an orbit/work branch at `onGitHub` ("" = no branch).
func (e *bpubEnv) seedDiverged(t *testing.T, sessionID, recorded, onGitHub string) {
	t.Helper()
	e.setSync(t, "auto")
	e.seedRepoRow(t, sessionID, "https://github.com/acme-org/loja", githubsync.StateDiverged, githubsync.ReasonRemoteMoved)
	if _, err := e.pool.Exec(context.Background(),
		`UPDATE zeep_system.builder_repos SET remote_sha = $2, attempts = 3 WHERE session_id = $1`, sessionID, recorded); err != nil {
		t.Fatal(err)
	}
	repo := &bpubRepo{}
	if onGitHub != "" {
		repo.commits = []bpubCommit{{sha: onGitHub, message: "Orbit AI Builder: turn 1"}}
		repo.branches = map[string]string{"orbit/work": onGitHub}
	}
	e.gh.repos["loja"] = repo
}

// The user put orbit/work back where Orbit left it: the retry route moves the
// repository from diverged to pending, writes nothing to GitHub and wakes the
// runner.
func TestBuilderRepoSync_DivergedReconciledGoesBackToPending(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	head := e.gh.hex40("a", 1)
	e.seedDiverged(t, s.ID, head, head)
	pokes := 0
	e.h.pokeSync = func() { pokes++ }

	w := e.repoSync(t, e.owner, s.ID)
	if w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	row, _ := e.repoRow(t, s.ID)
	if row.state != githubsync.StatePending || row.reason != "" {
		t.Fatalf("row = %+v, want pending", row)
	}
	if n, _ := e.repoAttemptsAndUpdated(t, s.ID); n != 0 {
		t.Errorf("attempts = %d, want reset", n)
	}
	if pokes != 1 {
		t.Errorf("pokes = %d, want 1", pokes)
	}
	// The route read GitHub (ref and commit), it never wrote to a repository.
	if got := e.gh.callsMatching("POST /repos/") + e.gh.callsMatching("PATCH /repos/") + e.gh.callsMatching("PUT /repos/"); got != 0 {
		t.Errorf("the retry wrote to GitHub: %d writes", got)
	}
}

// Anything else is still a divergence: nothing changes and the runner is not
// woken.
func TestBuilderRepoSync_DivergedStillRefusedWhenTheBranchMoved(t *testing.T) {
	for name, onGitHub := range map[string]string{"another head": "b", "no branch": ""} {
		t.Run(name, func(t *testing.T) {
			e := newBPubEnv(t)
			s := e.session(t)
			recorded := e.gh.hex40("a", 1)
			if onGitHub != "" {
				onGitHub = e.gh.hex40(onGitHub, 2)
			}
			e.seedDiverged(t, s.ID, recorded, onGitHub)
			pokes := 0
			e.h.pokeSync = func() { pokes++ }

			w := e.repoSync(t, e.owner, s.ID)
			if w.Code != http.StatusConflict || reasonOf(t, w) != RepoActionReasonDiverged {
				t.Fatalf("%d %s", w.Code, w.Body.String())
			}
			row, _ := e.repoRow(t, s.ID)
			if row.state != githubsync.StateDiverged || row.reason != githubsync.ReasonRemoteMoved {
				t.Fatalf("row = %+v, want diverged", row)
			}
			if n, _ := e.repoAttemptsAndUpdated(t, s.ID); n != 3 {
				t.Errorf("attempts = %d, want untouched (3)", n)
			}
			if pokes != 0 {
				t.Errorf("pokes = %d, want 0", pokes)
			}
		})
	}
}

// GitHub unreadable: 502 with a fixed reason, the row stays diverged, and the
// response carries nothing from GitHub.
func TestBuilderRepoSync_DivergedGitHubReadFailureIs502(t *testing.T) {
	e := newBPubEnv(t)
	s := e.session(t)
	head := e.gh.hex40("a", 1)
	e.seedDiverged(t, s.ID, head, head)
	e.gh.failRepoGet = true

	w := e.repoSync(t, e.owner, s.ID)
	if w.Code != http.StatusBadGateway || reasonOf(t, w) != githubsync.ReasonGitHubUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Errorf("the response leaks the GitHub text: %s", w.Body.String())
	}
	row, _ := e.repoRow(t, s.ID)
	if row.state != githubsync.StateDiverged {
		t.Fatalf("row = %+v, want diverged", row)
	}
}
