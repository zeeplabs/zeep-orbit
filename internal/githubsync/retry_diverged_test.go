package githubsync

import (
	"context"
	"errors"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

type failingHead struct{ err error }

func (f failingHead) BranchHead(context.Context, string, string, string) (RemoteCommit, error) {
	return RemoteCommit{}, f.err
}

func (f failingHead) RepoExists(context.Context, string, string) (bool, error) {
	return false, f.err
}

func divergedStore(remote string) *fakeStore {
	st := freshStore()
	st.repo.State, st.repo.Reason, st.repo.RemoteSHA, st.repo.Attempts = StateDiverged, ReasonRemoteMoved, remote, 3
	return st
}

// The user reconciled the repository: orbit/work is back at the recorded
// remote sha, so the mirror continues (pending, attempts reset).
func TestRetryDivergedBackToPendingWhenTheBranchIsWhereOrbitLeftIt(t *testing.T) {
	gh := newFakeRemote()
	gh.commits["r1"] = &fakeCommit{sha: "r1", message: "x"}
	gh.branches[BranchWork] = "r1"
	st := divergedStore("r1")

	if err := RetryDiverged(context.Background(), st, gh, "s1"); err != nil {
		t.Fatalf("RetryDiverged = %v", err)
	}
	if st.repo.State != StatePending || st.repo.Reason != "" || st.repo.Attempts != 0 {
		t.Fatalf("repo = %+v, want pending with the attempts reset", st.repo)
	}
}

// Anything else is still a divergence and nothing is written: the branch moved
// on, the branch is gone, or Orbit never recorded a head to compare with.
func TestRetryDivergedStaysRefusedWhenTheBranchIsNotWhereOrbitLeftIt(t *testing.T) {
	cases := []struct {
		name   string
		remote string // recorded remote sha
		head   string // orbit/work on the remote ("" = no branch)
	}{
		{"the branch moved", "r1", "r2"},
		{"the branch is gone", "r1", ""},
		{"no recorded head", "", "r2"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gh := newFakeRemote()
			if c.head != "" {
				gh.commits[c.head] = &fakeCommit{sha: c.head, message: "someone else"}
				gh.branches[BranchWork] = c.head
			}
			st := divergedStore(c.remote)
			before := st.repo

			err := RetryDiverged(context.Background(), st, gh, "s1")
			if !errors.Is(err, ErrRetryDiverged) {
				t.Fatalf("err = %v, want ErrRetryDiverged", err)
			}
			if st.repo != before {
				t.Fatalf("the row changed: %+v -> %+v", before, st.repo)
			}
			if len(gh.pushes) != 0 {
				t.Fatalf("a refused retry must not write to GitHub: %v", gh.pushes)
			}
		})
	}
}

// A deleted repository is not a divergence the user can reconcile on GitHub: the
// caller gets the repository-not-found error and the row becomes failed with reason
// repo_not_found, which the create route can replace. Nothing else in the row changes.
func TestRetryDivergedRepositoryDeletedIsNotADivergence(t *testing.T) {
	gh := newFakeRemote()
	gh.repoMissing = true
	st := divergedStore("r1")
	before := st.repo

	err := RetryDiverged(context.Background(), st, gh, "s1")
	if !errors.Is(err, github.ErrRepoNotFound) || errors.Is(err, ErrRetryDiverged) {
		t.Fatalf("err = %v, want github.ErrRepoNotFound", err)
	}
	want := before
	want.State, want.Reason = StateFailed, ReasonRepoNotFound
	if st.repo != want {
		t.Fatalf("row = %+v, want %+v", st.repo, want)
	}
}

func TestRetryDivergedReadFailureLeavesTheRowAlone(t *testing.T) {
	st := divergedStore("r1")
	before := st.repo
	boom := errors.New("github: unexpected response status 502")

	err := RetryDiverged(context.Background(), st, failingHead{boom}, "s1")
	if !errors.Is(err, boom) || errors.Is(err, ErrRetryDiverged) {
		t.Fatalf("err = %v, want the read error", err)
	}
	if st.repo != before {
		t.Fatalf("the row changed: %+v", st.repo)
	}
}

func TestRetryDivergedOnlyAppliesToDivergedRows(t *testing.T) {
	for _, state := range []string{StatePending, StateSynced, StateFailed, StateOff} {
		st := freshStore()
		st.repo.State = state
		if err := RetryDiverged(context.Background(), st, newFakeRemote(), "s1"); !errors.Is(err, ErrRetryNotDiverged) {
			t.Errorf("state %s: err = %v, want ErrRetryNotDiverged", state, err)
		}
	}
}
