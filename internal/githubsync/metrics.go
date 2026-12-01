package githubsync

// metrics.go — Prometheus metrics of the GitHub sync (ai-builder-github-sync
// design section 7, T20). Labels are the fixed outcome codes only: a session id,
// a repository name or a reason text would make the cardinality unbounded.

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// ResultError is the sync_total result of a pass that could not be accounted
// for (the store failed, or the row is missing); a shutdown is not counted.
const ResultError = "error"

var (
	syncTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "builder_github_sync_total",
		Help: "GitHub sync passes by result (synced, pending, retry, rate_limited, failed, diverged, skipped, error)",
	}, []string{"result"})

	syncPending = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "builder_github_sync_pending",
		Help: "Repositories that are behind their session (pending, with turns not yet mirrored)",
	})

	syncDuration = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "builder_github_sync_duration_seconds",
		Help:    "Duration of one GitHub sync pass of one session",
		Buckets: []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300},
	})
)

func init() {
	// Every result exists from the start, so a dashboard shows 0 instead of a gap.
	for _, r := range []Outcome{OutcomeSynced, OutcomePending, OutcomeRetry, OutcomeRateLimit,
		OutcomeFailed, OutcomeDiverged, OutcomeSkipped} {
		syncTotal.WithLabelValues(string(r))
	}
	syncTotal.WithLabelValues(ResultError)
}

// Collectors returns the Prometheus collectors of this package, for the server
// to register next to its own.
func Collectors() []prometheus.Collector {
	return []prometheus.Collector{syncTotal, syncPending, syncDuration}
}

// observePass records one finished pass.
func observePass(result string, took time.Duration) {
	syncTotal.WithLabelValues(result).Inc()
	syncDuration.Observe(took.Seconds())
}
