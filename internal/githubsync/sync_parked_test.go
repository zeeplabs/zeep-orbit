package githubsync

import (
	"context"
	"errors"
	"testing"
)

// parkingStore parks the repository off right after the first commit is
// recorded, like another replica doing it while this pass runs.
type parkingStore struct{ *fakeStore }

func (s *parkingStore) RecordCommit(ctx context.Context, id string, seq int, local, remote string) error {
	err := s.fakeStore.RecordCommit(ctx, id, seq, local, remote)
	s.repo.State = StateOff
	return err
}

// The pass finished its work, but the row was parked off meanwhile: Sync leaves
// off alone and reports the pass as skipped, for a success and for a failure.
func TestSyncDoesNotOverwriteAnOffRepositoryParkedMidPass(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		turns := history(fileSet{"a": "1"})
		st := &parkingStore{freshStore()}
		e := NewEngine(st, turns, turns, newFakeRemote())

		res, err := e.Sync(context.Background(), "s1")
		if err != nil || res.Outcome != OutcomeSkipped {
			t.Fatalf("Sync = %+v, %v; want skipped", res, err)
		}
		if st.repo.State != StateOff {
			t.Fatalf("state = %q, want off", st.repo.State)
		}
	})

	t.Run("failure", func(t *testing.T) {
		turns := history(fileSet{"a": "1"}, fileSet{"a": "2"})
		st := &parkingStore{freshStore()}
		gh := newFakeRemote()
		e := NewEngine(&failingTurnStore{st}, turns, turns, gh)

		res, err := e.Sync(context.Background(), "s1")
		if err != nil || res.Outcome != OutcomeSkipped {
			t.Fatalf("Sync = %+v, %v; want skipped", res, err)
		}
		if st.repo.State != StateOff || st.repo.Attempts != 0 {
			t.Fatalf("repo = %+v, want off with no attempts", st.repo)
		}
	})
}

// failingTurnStore fails the second recorded commit, so the pass ends in an
// error after the row was parked.
type failingTurnStore struct{ *parkingStore }

func (s *failingTurnStore) RecordCommit(ctx context.Context, id string, seq int, local, remote string) error {
	if seq == 1 {
		return errors.New("db down")
	}
	return s.parkingStore.RecordCommit(ctx, id, seq, local, remote)
}
