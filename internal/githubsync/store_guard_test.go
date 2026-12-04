package githubsync_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// A pass that started before another replica parked the repository off must not
// write its outcome over the off state.
func TestPassOutcomeNeverOverwritesAParkedRepository(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.session(t, "h1", true)
	if err := e.st.SetState(ctx, id, githubsync.StateOff, ""); err != nil {
		t.Fatal(err)
	}
	next := time.Now().Add(time.Minute)

	if err := e.st.SetStateIfActive(ctx, id, githubsync.StateSynced, ""); !errors.Is(err, githubsync.ErrStateChanged) {
		t.Errorf("SetStateIfActive on an off row = %v, want ErrStateChanged", err)
	}
	if _, err := e.st.BumpAttempt(ctx, id, githubsync.ReasonGitHubUnavailable, next); !errors.Is(err, githubsync.ErrStateChanged) {
		t.Errorf("BumpAttempt on an off row = %v, want ErrStateChanged", err)
	}
	if err := e.st.Defer(ctx, id, githubsync.ReasonRateLimited, next); !errors.Is(err, githubsync.ErrStateChanged) {
		t.Errorf("Defer on an off row = %v, want ErrStateChanged", err)
	}
	r, _ := e.st.GetRepo(ctx, id)
	if r.State != githubsync.StateOff || r.Attempts != 0 || r.Reason != "" {
		t.Fatalf("the off row changed: %+v", r)
	}

	// A row that is gone is still ErrNotFound, not "changed".
	if err := e.st.SetStateIfActive(ctx, "00000000-0000-0000-0000-000000000000", githubsync.StateSynced, ""); !errors.Is(err, githubsync.ErrNotFound) {
		t.Errorf("missing row = %v, want ErrNotFound", err)
	}
}
