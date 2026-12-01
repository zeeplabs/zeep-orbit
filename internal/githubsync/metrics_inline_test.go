package githubsync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// syncTotalOf reads builder_github_sync_total{result=...} through a registry,
// so the test needs nothing beyond the prometheus package.
func syncTotalOf(t *testing.T, result string) float64 {
	t.Helper()
	reg := prometheus.NewRegistry()
	reg.MustRegister(Collectors()...)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != "builder_github_sync_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "result" && l.GetValue() == result {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	t.Fatalf("no builder_github_sync_total{result=%q}", result)
	return 0
}

// Publish syncs the mirror inline; those passes count in the same metric as the
// runner's, with the same rules: the outcome, "error" for a pass that could not
// be accounted for, nothing for a cancelled one.
func TestObserveInlineCountsLikeTheRunner(t *testing.T) {
	synced, failed, errs := syncTotalOf(t, "synced"), syncTotalOf(t, "failed"), syncTotalOf(t, ResultError)

	ObserveInline(SyncResult{Outcome: OutcomeSynced}, nil, time.Millisecond)
	ObserveInline(SyncResult{Outcome: OutcomeFailed}, nil, time.Millisecond)
	ObserveInline(SyncResult{}, errors.New("db down"), time.Millisecond)
	ObserveInline(SyncResult{}, context.Canceled, time.Millisecond)

	if got := syncTotalOf(t, "synced") - synced; got != 1 {
		t.Errorf("synced +%v, want +1", got)
	}
	if got := syncTotalOf(t, "failed") - failed; got != 1 {
		t.Errorf("failed +%v, want +1", got)
	}
	if got := syncTotalOf(t, ResultError) - errs; got != 1 {
		t.Errorf("error +%v, want +1 (a cancelled pass is not counted)", got)
	}
}
