package store_test

// rebuild_test.go — CreateRebuildTurn (builder-preview-rehydrate T1).

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
)

func TestCreateRebuildTurn_QueuesAPendingTurnWithoutAProposal(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	sess := e.session(t, e.userA, e.appA)
	if err := e.st.SaveInitialSnapshot(ctx, e.userA, sess.ID, "sha0", []byte("b0")); err != nil {
		t.Fatal(err)
	}
	e.finishedTurn(t, sess, "sha1")

	turn, err := e.st.CreateRebuildTurn(ctx, e.userA, sess.ID)
	if err != nil {
		t.Fatalf("CreateRebuildTurn: %v", err)
	}
	if turn.Kind != store.KindRebuildPreview || turn.Status != store.TurnPending {
		t.Errorf("turn = %+v, want a pending rebuild_preview turn", turn)
	}
	if turn.Seq != 2 {
		t.Errorf("seq = %d, want 2 (after the finished turn 1)", turn.Seq)
	}
	// A rebuild is not a revert: it carries no target and cannot be read as one.
	if _, ok := store.RevertTargetOf(turn); ok {
		t.Error("a rebuild turn must not read as a revert target")
	}
}

func TestCreateRebuildTurn_Rejections(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	sess := e.session(t, e.userA, e.appA)

	// No snapshot yet: nothing to restore the code from.
	if _, err := e.st.CreateRebuildTurn(ctx, e.userA, sess.ID); !errors.Is(err, store.ErrNothingToRebuild) {
		t.Errorf("no snapshot: want ErrNothingToRebuild, got %v", err)
	}
	if err := e.st.SaveInitialSnapshot(ctx, e.userA, sess.ID, "sha0", []byte("b0")); err != nil {
		t.Fatal(err)
	}

	if _, err := e.st.CreateRebuildTurn(ctx, e.userB, sess.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("foreign user: want ErrNotFound, got %v", err)
	}

	if _, err := e.st.CreateRebuildTurn(ctx, e.userA, sess.ID); err != nil {
		t.Fatal(err)
	}
	// A second request while one is queued is refused, not queued: one install.
	if _, err := e.st.CreateRebuildTurn(ctx, e.userA, sess.ID); !errors.Is(err, store.ErrTurnActive) {
		t.Errorf("second rebuild: want ErrTurnActive, got %v", err)
	}
	if _, err := e.st.CreateTurn(ctx, e.userA, sess.ID, store.KindChat, "hi"); !errors.Is(err, store.ErrTurnActive) {
		t.Errorf("chat turn during a rebuild: want ErrTurnActive, got %v", err)
	}

	if err := e.st.ArchiveSession(ctx, e.userA, sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateRebuildTurn(ctx, e.userA, sess.ID); !errors.Is(err, store.ErrSessionArchived) {
		t.Errorf("archived: want ErrSessionArchived, got %v", err)
	}
}

func TestCreateRebuildTurn_ConcurrentRequestsCreateOneTurn(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	sess := e.session(t, e.userA, e.appA)
	if err := e.st.SaveInitialSnapshot(ctx, e.userA, sess.ID, "sha0", []byte("b0")); err != nil {
		t.Fatal(err)
	}

	const n = 8
	var wg sync.WaitGroup
	results := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = e.st.CreateRebuildTurn(ctx, e.userA, sess.ID)
		}()
	}
	wg.Wait()

	created, active := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			created++
		case errors.Is(err, store.ErrTurnActive):
			active++
		default:
			t.Errorf("unexpected error: %v", err)
		}
	}
	if created != 1 || active != n-1 {
		t.Errorf("created=%d active=%d, want 1 and %d", created, active, n-1)
	}
}
