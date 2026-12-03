package githubsync

import (
	"context"
	"errors"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

// errTrees is a TreeReader that always fails with err.
type errTrees struct{ err error }

func (e errTrees) ReadTree(context.Context, string, string) ([]github.TreeFile, error) {
	return nil, e.err
}

// The builder could not give the tree of a turn: that is a retry with backoff,
// like a network failure, but the stored reason says it is not GitHub's.
func TestSyncLocalTreeReadFailureIsTransientWithInternalReason(t *testing.T) {
	turns := history(fileSet{"a": "1"})
	st := freshStore()
	e := NewEngine(st, turns, errTrees{errors.New("sandbox: archive failed")}, newFakeRemote())

	res, err := e.Sync(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != OutcomeRetry || res.Reason != ReasonInternal || st.repo.Reason != ReasonInternal || st.repo.Attempts != 1 {
		t.Fatalf("res = %+v, repo = %+v; want a retry with internal_error", res, st.repo)
	}

	// After the last attempt it fails with the same honest reason.
	for i := 1; i < MaxTransientAttempts; i++ {
		res, err = e.Sync(context.Background(), "s1")
		if err != nil {
			t.Fatal(err)
		}
	}
	if res.Outcome != OutcomeFailed || st.repo.State != StateFailed || st.repo.Reason != ReasonInternal {
		t.Fatalf("res = %+v, repo = %+v; want failed + internal_error", res, st.repo)
	}
}

// A path that could leave the tree is a permanent problem: no retries.
func TestSyncUnsafeArchivePathFailsAtOnceWithInternalReason(t *testing.T) {
	turns := history(fileSet{"a": "1"})
	st := freshStore()
	e := NewEngine(st, turns, errTrees{ErrUnsafeArchivePath}, newFakeRemote())

	res, err := e.Sync(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != OutcomeFailed || st.repo.State != StateFailed || st.repo.Reason != ReasonInternal || st.repo.Attempts != 0 {
		t.Fatalf("res = %+v, repo = %+v; want failed + internal_error with no attempts", res, st.repo)
	}
}

// A tree over the limits keeps its own reason, not the local-read one.
func TestSyncTreeLimitKeepsItsReasonThroughTheReader(t *testing.T) {
	turns := history(fileSet{"a": "1"})
	st := freshStore()
	e := NewEngine(st, turns, errTrees{&TreeLimitError{Reason: "the tree is too large"}}, newFakeRemote())

	res, err := e.Sync(context.Background(), "s1")
	if err != nil || res.Outcome != OutcomeFailed || st.repo.Reason != ReasonTreeTooLarge {
		t.Fatalf("res = %+v, %v, repo = %+v", res, err, st.repo)
	}
}
